package auth

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAuthKeyAndCookieFlow(t *testing.T) {
	a := New("SuperSecretKey2026!", "session-secret", false)

	if !a.VerifyKey("SuperSecretKey2026!") {
		t.Fatal("expected valid key to pass")
	}
	if a.VerifyKey("wrong-key") {
		t.Fatal("expected invalid key to fail")
	}

	now := time.Now()
	tok := a.IssueToken(now)
	if !a.VerifyToken(tok, now.Add(time.Hour)) {
		t.Fatal("expected fresh token to verify")
	}
	if a.VerifyToken(tok, now.Add(SessionTTL+time.Second)) {
		t.Fatal("expected expired token to fail")
	}
	if a.VerifyToken(tok+"tamper", now) {
		t.Fatal("expected tampered token to fail")
	}

	// Unauthenticated request rejected with 401
	protected := a.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// X-Access-Key passes
	reqKey := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	reqKey.Header.Set("X-Access-Key", "SuperSecretKey2026!")
	recKey := httptest.NewRecorder()
	protected.ServeHTTP(recKey, reqKey)
	if recKey.Code != http.StatusOK {
		t.Fatalf("expected 200 with X-Access-Key, got %d", recKey.Code)
	}

	// Login sets HttpOnly cookie and passes protected endpoint
	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"access_key":"SuperSecretKey2026!"}`))
	loginRec := httptest.NewRecorder()
	a.HandleLogin(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on login, got %d", loginRec.Code)
	}
	cookies := loginRec.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].HttpOnly {
		t.Fatal("expected HttpOnly session cookie")
	}

	reqCookie := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	reqCookie.AddCookie(cookies[0])
	recCookie := httptest.NewRecorder()
	protected.ServeHTTP(recCookie, reqCookie)
	if recCookie.Code != http.StatusOK {
		t.Fatalf("expected 200 with cookie, got %d", recCookie.Code)
	}
}
