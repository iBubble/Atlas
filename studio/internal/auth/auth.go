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
	// CookieName 为 HttpOnly 会话 Cookie 名称。
	CookieName = "srvor_studio_session"
	// SessionTTL 为会话默认有效期（7 天）。
	SessionTTL      = 7 * 24 * time.Hour
	maxLoginAttempt = 20
	rateWindow      = 5 * time.Minute
)

// Authenticator 提供基于 HMAC-SHA256 签名 HttpOnly Cookie 的登录鉴权能力。
type Authenticator struct {
	username     string
	password     []byte
	secret       []byte
	cookieSecure bool

	mu       sync.Mutex
	attempts map[string]*attemptBucket
}

type attemptBucket struct {
	count   int
	resetAt time.Time
}

// New 创建 Authenticator 实例并启用防爆破登录限流。
func New(username, password, sessionSecret string, cookieSecure bool) *Authenticator {
	return &Authenticator{
		username:     strings.TrimSpace(username),
		password:     []byte(password),
		secret:       []byte(sessionSecret),
		cookieSecure: cookieSecure,
		attempts:     make(map[string]*attemptBucket),
	}
}

// VerifyCredentials 使用恒定时间比较校验用户名与密码。
func (a *Authenticator) VerifyCredentials(username, password string) bool {
	if len(username) == 0 || len(password) == 0 || len(a.password) == 0 {
		return false
	}
	userOK := subtle.ConstantTimeCompare([]byte(strings.TrimSpace(username)), []byte(a.username)) == 1
	candHash := sha256.Sum256([]byte(password))
	wantHash := sha256.Sum256(a.password)
	passOK := subtle.ConstantTimeCompare(candHash[:], wantHash[:]) == 1 &&
		subtle.ConstantTimeCompare([]byte(password), a.password) == 1
	return userOK && passOK
}

// IssueToken 生成包含用户名与过期时间戳的 HMAC-SHA256 签名令牌。
func (a *Authenticator) IssueToken(username string, now time.Time) string {
	exp := now.Add(SessionTTL).Unix()
	payload := strings.TrimSpace(username) + "|" + strconv.FormatInt(exp, 10)
	return payload + "." + a.sign(payload)
}

// VerifyToken 校验会话令牌签名与过期时间，返回已认证用户名。
func (a *Authenticator) VerifyToken(token string, now time.Time) (string, bool) {
	payload, sig, ok := strings.Cut(token, ".")
	if !ok || payload == "" || sig == "" {
		return "", false
	}
	expected := a.sign(payload)
	if subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) != 1 {
		return "", false
	}
	user, expStr, ok := strings.Cut(payload, "|")
	if !ok || user == "" {
		return "", false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || now.Unix() >= exp {
		return "", false
	}
	return user, true
}

func (a *Authenticator) sign(payload string) string {
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// CurrentUser 检查请求 Cookie 是否有效，返回用户名及认证状态。
func (a *Authenticator) CurrentUser(r *http.Request) (string, bool) {
	cookie, err := r.Cookie(CookieName)
	if err != nil {
		return "", false
	}
	return a.VerifyToken(cookie.Value, time.Now())
}

// RequireAuth 中间件对未认证请求统一返回 HTTP 401。
func (a *Authenticator) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.CurrentUser(r); !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": "未授权访问，请先登录",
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
