package auth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLoginMeAndMiddleware(t *testing.T) {
	a := New("admin", "admin1q2w3e", "test-secret", false)

	// 1. 未登录拦截
	protected := a.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/projects", nil)
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("期望未登录返回 401, 实际 %d", rec.Code)
	}

	// 2. 错误密码拒绝
	badBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "wrong"})
	req = httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(badBody))
	rec = httptest.NewRecorder()
	a.HandleLogin(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("期望错误密码返回 401, 实际 %d", rec.Code)
	}

	// 3. 正确登录并签发 Cookie
	okBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "admin1q2w3e"})
	req = httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(okBody))
	rec = httptest.NewRecorder()
	a.HandleLogin(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("期望登录成功 200, 实际 %d", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].HttpOnly {
		t.Fatalf("未设置 HttpOnly Cookie")
	}

	// 4. 携 Cookie 访问 /api/auth/me 与受保护接口
	req = httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	a.HandleMe(rec, req)
	var me struct {
		Authenticated bool   `json:"authenticated"`
		Username      string `json:"username"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &me)
	if !me.Authenticated || me.Username != "admin" {
		t.Fatalf("/api/auth/me 返回异常: %+v", me)
	}

	// 5. 过期令牌拒绝
	expired := a.IssueToken("admin", time.Now().Add(-8*24*time.Hour))
	if _, ok := a.VerifyToken(expired, time.Now()); ok {
		t.Fatalf("过期令牌不应通过验证")
	}
}
