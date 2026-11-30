package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	CookieName      = "srvor_webui_session"
	SessionTTL      = 7 * 24 * time.Hour
	maxLoginAttempt = 20
	rateWindow      = 5 * time.Minute
)

// Authenticator provides HttpOnly cookie session and X-Access-Key verification.
type Authenticator struct {
	accessKey    []byte
	keyProvider  func() string
	secret       []byte
	cookieSecure bool

	mu       sync.Mutex
	attempts map[string]*attemptBucket
}

type attemptBucket struct {
	count   int
	resetAt time.Time
}

// New creates an Authenticator with constant-time key verification and login rate limiting.
func New(accessKey, sessionSecret string, cookieSecure bool) *Authenticator {
	return &Authenticator{
		accessKey:    []byte(accessKey),
		secret:       []byte(sessionSecret),
		cookieSecure: cookieSecure,
		attempts:     make(map[string]*attemptBucket),
	}
}

// SetKeyProvider binds a dynamic access-key lookup callback for hot key rotation without rotating sessionSecret.
func (a *Authenticator) SetKeyProvider(fn func() string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.keyProvider = fn
}

func (a *Authenticator) currentKey() []byte {
	a.mu.Lock()
	fn := a.keyProvider
	a.mu.Unlock()
	if fn != nil {
		if dynamic := fn(); dynamic != "" {
			return []byte(dynamic)
		}
	}
	return a.accessKey
}

// VerifyKey compares candidate key against configured access key in constant time.
func (a *Authenticator) VerifyKey(candidate string) bool {
	active := a.currentKey()
	if len(candidate) == 0 || len(active) == 0 {
		return false
	}
	candHash := sha256.Sum256([]byte(candidate))
	keyHash := sha256.Sum256(active)
	return subtle.ConstantTimeCompare(candHash[:], keyHash[:]) == 1 &&
		subtle.ConstantTimeCompare([]byte(candidate), active) == 1
}

// IssueToken returns a signed session token valid until exp.
func (a *Authenticator) IssueToken(now time.Time) string {
	exp := now.Add(SessionTTL).Unix()
	payload := strconv.FormatInt(exp, 10)
	return payload + "." + a.sign(payload)
}

// VerifyToken checks signature and expiry of a session cookie value.
func (a *Authenticator) VerifyToken(token string, now time.Time) bool {
	payload, sig, ok := strings.Cut(token, ".")
	if !ok || payload == "" || sig == "" {
		return false
	}
	expected := a.sign(payload)
	if subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) != 1 {
		return false
	}
	exp, err := strconv.ParseInt(payload, 10, 64)
	if err != nil {
		return false
	}
	return now.Unix() < exp
}

func (a *Authenticator) sign(payload string) string {
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// IsAuthenticated checks either X-Access-Key header or signed HttpOnly cookie.
func (a *Authenticator) IsAuthenticated(r *http.Request) bool {
	if key := strings.TrimSpace(r.Header.Get("X-Access-Key")); key != "" {
		return a.VerifyKey(key)
	}
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(authz, "Bearer ") {
		return a.VerifyKey(strings.TrimSpace(strings.TrimPrefix(authz, "Bearer ")))
	}
	cookie, err := r.Cookie(CookieName)
	if err != nil {
		return false
	}
	return a.VerifyToken(cookie.Value, time.Now())
}

// RequireAuth middleware rejects unauthenticated API requests with HTTP 401.
func (a *Authenticator) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.IsAuthenticated(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": "未授权访问，请先登录或提供有效的 X-Access-Key",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *Authenticator) allowAttempt(ip string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.attempts) > 1024 {
		for k, b := range a.attempts {
			if now.After(b.resetAt) {
				delete(a.attempts, k)
			}
		}
	}
	b, ok := a.attempts[ip]
	if !ok || now.After(b.resetAt) {
		a.attempts[ip] = &attemptBucket{count: 1, resetAt: now.Add(rateWindow)}
		return true
	}
	b.count++
	return b.count <= maxLoginAttempt
}

func (a *Authenticator) resetAttempts(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.attempts, ip)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}
