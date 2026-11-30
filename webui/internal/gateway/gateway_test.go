package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/keys"
)

func TestModelGatewayAuthProxyAndHotKeyRotation(t *testing.T) {
	var seenPath, seenAuth, seenAPIKey, seenCookie string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		seenAuth = r.Header.Get("Authorization")
		seenAPIKey = r.Header.Get("X-API-Key")
		seenCookie = r.Header.Get("Cookie")
		if r.URL.Path == "/v1/chat/completions" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: {\"ok\":true}\n\ndata: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.8-27b"}]}`))
	}))
	defer upstream.Close()

	store, err := keys.NewStore(t.TempDir(), "WebUIPass2026!")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	gw, err := NewModelGateway(ModelRouteConfig{
		Target:       keys.TargetLLM,
		DisplayName:  "Qwen3.8-27B",
		Prefix:       "/v1/llm",
		UpstreamBase: upstream.URL,
		RespTimeout:  10 * time.Second,
		MaxBodyBytes: 8 << 20,
	}, store)
	if err != nil {
		t.Fatalf("NewModelGateway: %v", err)
	}

	// 1. Missing or wrong key -> OpenAI-style 401
	rec401 := httptest.NewRecorder()
	gw.ServeHTTP(rec401, httptest.NewRequest(http.MethodGet, "/v1/llm/models", nil))
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without key, got %d", rec401.Code)
	}
	var errPayload map[string]map[string]any
	if err := json.Unmarshal(rec401.Body.Bytes(), &errPayload); err != nil || errPayload["error"]["code"] != "invalid_api_key" {
		t.Fatalf("expected OpenAI-style 401 payload, got %s", rec401.Body.String())
	}

	// 2. Valid Bearer key passes, strips sensitive headers, forwards to /v1/models
	initialKey := store.Get(keys.TargetLLM)
	reqOK := httptest.NewRequest(http.MethodGet, "/v1/llm/models", nil)
	reqOK.Header.Set("Authorization", "Bearer "+initialKey)
	reqOK.Header.Set("X-API-Key", initialKey)
	reqOK.Header.Set("Cookie", "srvor_webui_session=secret")
	recOK := httptest.NewRecorder()
	gw.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK || seenPath != "/v1/models" {
		t.Fatalf("expected 200 to /v1/models, got code=%d path=%q body=%s", recOK.Code, seenPath, recOK.Body.String())
	}
	if seenAuth != "" || seenAPIKey != "" || seenCookie != "" {
		t.Fatalf("sensitive headers leaked to upstream: auth=%q apiKey=%q cookie=%q", seenAuth, seenAPIKey, seenCookie)
	}

	// 3. Path traversal blocked with 400
	reqTrav := httptest.NewRequest(http.MethodGet, "/v1/llm/../secret", nil)
	reqTrav.Header.Set("X-API-Key", initialKey)
	recTrav := httptest.NewRecorder()
	gw.ServeHTTP(recTrav, reqTrav)
	if recTrav.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on path traversal, got %d", recTrav.Code)
	}

	// 4. Hot rotate key: old key immediately 401, new key immediately 200 (including SSE stream)
	newKey, err := store.Set(keys.TargetLLM, "sk-rotated-llm-2026")
	if err != nil {
		t.Fatalf("Set rotated key: %v", err)
	}
	reqOld := httptest.NewRequest(http.MethodGet, "/v1/llm/models", nil)
	reqOld.Header.Set("Authorization", "Bearer "+initialKey)
	recOld := httptest.NewRecorder()
	gw.ServeHTTP(recOld, reqOld)
	if recOld.Code != http.StatusUnauthorized {
		t.Fatalf("expected old key 401 after rotation, got %d", recOld.Code)
	}

	reqNew := httptest.NewRequest(http.MethodPost, "/v1/llm/chat/completions", strings.NewReader(`{"stream":true}`))
	reqNew.Header.Set("X-API-Key", newKey)
	recNew := httptest.NewRecorder()
	gw.ServeHTTP(recNew, reqNew)
	if recNew.Code != http.StatusOK || !strings.Contains(recNew.Body.String(), "[DONE]") {
		t.Fatalf("expected new key SSE 200, got code=%d body=%q", recNew.Code, recNew.Body.String())
	}
}

func TestModelGatewayDuplicateV1PrefixCompat(t *testing.T) {
	cases := []struct {
		fullPath string
		want     string
	}{
		{"/v1/llm/models", "/models"},
		{"/v1/llm/v1/chat/completions", "/chat/completions"},
		{"/v1/llm/v1/models", "/models"},
		{"/v1/llm/v1/v1/chat/completions", "/chat/completions"},
		{"/v1/llm/v1", ""},
		{"/v1/llm/v1/", ""},
		{"/v1/llm/v1beta/models", "/v1beta/models"},
	}
	for _, tc := range cases {
		if got := stripPrefixClean(tc.fullPath, "/v1/llm"); got != tc.want {
			t.Fatalf("stripPrefixClean(%q) = %q, want %q", tc.fullPath, got, tc.want)
		}
	}

	var seenPaths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		switch r.URL.Path {
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"ok\":true}\n\ndata: [DONE]\n\n"))
		case "/v1/models", "/v1/v1beta/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.8-27b"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
		}
	}))
	defer upstream.Close()

	store, err := keys.NewStore(t.TempDir(), "WebUIPass2026!")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	gw, err := NewModelGateway(ModelRouteConfig{
		Target:       keys.TargetLLM,
		DisplayName:  "Qwen3.8-27B",
		Prefix:       "/v1/llm",
		UpstreamBase: upstream.URL,
		RespTimeout:  10 * time.Second,
		MaxBodyBytes: 8 << 20,
	}, store)
	if err != nil {
		t.Fatalf("NewModelGateway: %v", err)
	}
	apiKey := store.Get(keys.TargetLLM)

	// 1. 重复 /v1/chat/completions 带有效 Key -> 透传到 /v1/chat/completions 返回 200
	reqChat := httptest.NewRequest(http.MethodPost, "/v1/llm/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	reqChat.Header.Set("Authorization", "Bearer "+apiKey)
	recChat := httptest.NewRecorder()
	gw.ServeHTTP(recChat, reqChat)
	if recChat.Code != http.StatusOK || !strings.Contains(recChat.Body.String(), "[DONE]") {
		t.Fatalf("expected 200 SSE on /v1/llm/v1/chat/completions, got %d %q", recChat.Code, recChat.Body.String())
	}

	// 2. 重复 /v1/models 与多级 /v1/v1/chat/completions 以及 /v1beta/models
	for _, p := range []string{"/v1/llm/v1/models", "/v1/llm/v1/v1/chat/completions", "/v1/llm/v1beta/models"} {
		method := http.MethodGet
		if strings.Contains(p, "chat/completions") {
			method = http.MethodPost
		}
		req := httptest.NewRequest(method, p, nil)
		req.Header.Set("X-API-Key", apiKey)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s expected 200, got %d %q", method, p, rec.Code, rec.Body.String())
		}
	}
	wantPaths := []string{"/v1/chat/completions", "/v1/models", "/v1/chat/completions", "/v1/v1beta/models"}
	if len(seenPaths) != len(wantPaths) {
		t.Fatalf("upstream call count=%d, want %d (%v)", len(seenPaths), len(wantPaths), seenPaths)
	}
	for i := range wantPaths {
		if seenPaths[i] != wantPaths[i] {
			t.Fatalf("upstream path[%d]=%q, want %q", i, seenPaths[i], wantPaths[i])
		}
	}

	// 3. 仅有 /v1 或 /v1/ -> 返回 OpenAI 风格 404，不转发上游
	beforeCount := len(seenPaths)
	for _, p := range []string{"/v1/llm/v1", "/v1/llm/v1/"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("Authorization", "Bearer "+apiKey)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"not_found"`) {
			t.Fatalf("%s expected OpenAI 404, got %d %q", p, rec.Code, rec.Body.String())
		}
	}
	if len(seenPaths) != beforeCount {
		t.Fatalf("unexpected upstream calls for bare /v1 paths: %v", seenPaths[beforeCount:])
	}

	// 4. 无 Key 访问重复 /v1 路径仍严格 401
	recNoKey := httptest.NewRecorder()
	gw.ServeHTTP(recNoKey, httptest.NewRequest(http.MethodPost, "/v1/llm/v1/chat/completions", nil))
	if recNoKey.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without key, got %d", recNoKey.Code)
	}

	// 5. 路径穿越仍严格 400
	reqTrav := httptest.NewRequest(http.MethodGet, "/v1/llm/v1/../secret", nil)
	reqTrav.Header.Set("X-API-Key", apiKey)
	recTrav := httptest.NewRecorder()
	gw.ServeHTTP(recTrav, reqTrav)
	if recTrav.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on path traversal, got %d", recTrav.Code)
	}
}
