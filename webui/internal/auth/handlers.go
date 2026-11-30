package auth

import (
	"encoding/json"
	"net/http"
	"time"
)

type loginRequest struct {
	AccessKey string `json:"access_key"`
}

// HandleLogin validates the submitted access key and sets an HttpOnly session cookie.
func (a *Authenticator) HandleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	ip := clientIP(r)
	now := time.Now()
	if !a.allowAttempt(ip, now) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "尝试次数过多，请 5 分钟后再试"})
		return
	}

	var req loginRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误"})
		return
	}
	if !a.VerifyKey(req.AccessKey) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "访问口令错误"})
		return
	}

	a.resetAttempts(ip)
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    a.IssueToken(now),
		Path:     "/",
		HttpOnly: true,
		Secure:   a.cookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(SessionTTL.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"message":       "登录成功",
	})
}

// HandleLogout clears the session cookie.
func (a *Authenticator) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   a.cookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
}

// HandleSession reports whether the current request is authenticated.
func (a *Authenticator) HandleSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 GET 方法"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": a.IsAuthenticated(r),
	})
}
