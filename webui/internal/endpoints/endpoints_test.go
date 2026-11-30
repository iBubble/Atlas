package endpoints

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/auth"
	"srvor-webui/internal/config"
	"srvor-webui/internal/keys"
	"srvor-webui/internal/status"
)

func TestEndpointsAndKeyHotUpdate(t *testing.T) {
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.8-27b"}]}`))
	}))
	defer mockLLM.Close()

	cfg := &config.Config{
		ListenAddr:      "0.0.0.0:29104",
		AccessKey:       "UnitTest-Key-987654",
		SessionSecret:   "unit-test-secret",
		LLMBaseURL:      mockLLM.URL,
		ZImageBaseURL:   "http://127.0.0.1:29103",
		QwenEditBaseURL: "http://127.0.0.1:29105",
		ImageBaseURL:    "http://127.0.0.1:29106",
		VideoBaseURL:    "http://127.0.0.1:29102",
		DataDir:         t.TempDir(),
		TurboFL2VPath:   "/weights/fl2v.safetensors",
		TurboRef2VPath:  "/weights/ref2v.safetensors",
	}
	keyStore, err := keys.NewStore(cfg.DataDir, cfg.AccessKey)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	checker := status.NewChecker([]status.Endpoint{
		{ID: "llm", Name: "Qwen3.8-27B", Port: 29101, BaseURL: mockLLM.URL},
		{ID: "z_image", Name: "Z-Image-Turbo", Port: 29103, BaseURL: "http://127.0.0.1:1"},
		{ID: "qwen_edit", Name: "Qwen-Image-Edit-2511", Port: 29105, BaseURL: "http://127.0.0.1:1"},
		{ID: "image", Name: "MiniMax-H3-Image", Port: 29106, BaseURL: "http://127.0.0.1:1", OnDemand: true},
		{ID: "video", Name: "MiniMax-H3", Port: 29102, BaseURL: "http://127.0.0.1:1"},
	}, 300*time.Millisecond, status.DefaultsInfo{
		TurboFL2VPath:  cfg.TurboFL2VPath,
		TurboRef2VPath: cfg.TurboRef2VPath,
	})

	authenticator := auth.New(cfg.AccessKey, cfg.SessionSecret, false)
	authenticator.SetKeyProvider(func() string { return keyStore.Get(keys.TargetWebUI) })
	handler := NewHandler(cfg, checker, keyStore)
	getEP := authenticator.RequireAuth(http.HandlerFunc(handler.HandleEndpoints))
	putKey := authenticator.RequireAuth(http.HandlerFunc(handler.HandleUpdateKey))

	// Unauthenticated GET & PUT must return 401
	rec401 := httptest.NewRecorder()
	getEP.ServeHTTP(rec401, httptest.NewRequest(http.MethodGet, "/api/endpoints", nil))
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("expected GET 401 without auth, got %d", rec401.Code)
	}
	put401 := httptest.NewRecorder()
	putKey.ServeHTTP(put401, httptest.NewRequest(http.MethodPut, "/api/endpoints/keys", bytes.NewBufferString(`{"target":"llm","regenerate":true}`)))
	if put401.Code != http.StatusUnauthorized {
		t.Fatalf("expected PUT 401 without auth, got %d", put401.Code)
	}

	// Authenticated GET returns 200 + Cache-Control: no-store + 3 gateway models & proxy
	req200 := httptest.NewRequest(http.MethodGet, "/api/endpoints", nil)
	req200.Header.Set("Authorization", "Bearer "+cfg.AccessKey)
	rec200 := httptest.NewRecorder()
	getEP.ServeHTTP(rec200, req200)
	if rec200.Code != http.StatusOK || !strings.Contains(rec200.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("unexpected GET response: code=%d cc=%q", rec200.Code, rec200.Header().Get("Cache-Control"))
	}
	var got Response
	if err := json.Unmarshal(rec200.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(got.Models) != 5 || got.Proxy.APIKey != cfg.AccessKey {
		t.Fatalf("unexpected endpoints payload: count=%d %+v", len(got.Models), got)
	}

	// PUT custom llm key
	putReq := httptest.NewRequest(http.MethodPut, "/api/endpoints/keys", bytes.NewBufferString(`{"target":"llm","api_key":"sk-custom-llm-2026"}`))
	putReq.Header.Set("X-Access-Key", cfg.AccessKey)
	putRec := httptest.NewRecorder()
	putKey.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK || !strings.Contains(putRec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected PUT 200 no-store, got %d %s", putRec.Code, putRec.Body.String())
	}
	if !keyStore.Verify(keys.TargetLLM, "sk-custom-llm-2026") {
		t.Fatal("updated llm key did not take effect")
	}

	// PUT invalid key -> 400
	badReq := httptest.NewRequest(http.MethodPut, "/api/endpoints/keys", bytes.NewBufferString(`{"target":"llm","api_key":"bad key"}`))
	badReq.Header.Set("X-Access-Key", cfg.AccessKey)
	badRec := httptest.NewRecorder()
	putKey.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid key, got %d", badRec.Code)
	}

	// PUT webui key rotates auth while existing session cookie stays valid
	tok := authenticator.IssueToken(time.Now())
	rotReq := httptest.NewRequest(http.MethodPut, "/api/endpoints/keys", bytes.NewBufferString(`{"target":"webui","api_key":"NewWebUIKey#2026"}`))
	rotReq.Header.Set("X-Access-Key", cfg.AccessKey)
	rotRec := httptest.NewRecorder()
	putKey.ServeHTTP(rotRec, rotReq)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("expected 200 rotating webui key, got %d", rotRec.Code)
	}
	if authenticator.VerifyKey(cfg.AccessKey) || !authenticator.VerifyKey("NewWebUIKey#2026") {
		t.Fatal("webui hot key rotation did not take effect immediately")
	}
	if !authenticator.VerifyToken(tok, time.Now().Add(time.Minute)) {
		t.Fatal("existing session cookie should stay valid after webui key rotation")
	}
}
