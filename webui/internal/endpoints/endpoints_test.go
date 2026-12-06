package endpoints

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/auth"
	"srvor-webui/internal/config"
	"srvor-webui/internal/keys"
	"srvor-webui/internal/loras"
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
		MusicBaseURL:    "http://127.0.0.1:29109",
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
		{ID: "music", Name: "YuE2-3B", Port: 29109, BaseURL: "http://127.0.0.1:1"},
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
	if len(got.Models) != 6 || got.Proxy.APIKey != cfg.AccessKey {
		t.Fatalf("unexpected endpoints payload: count=%d %+v", len(got.Models), got)
	}
	if got.Models[5].ID != keys.TargetMusic || got.Models[5].GatewayBasePath != "/v1/music" || !strings.HasPrefix(got.Models[5].APIKey, "sk-srvor-mus-") {
		t.Fatalf("unexpected music endpoint entry: %+v", got.Models[5])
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

func TestEndpointsWithAvailableLoras(t *testing.T) {
	lorasDir := t.TempDir()
	peftDir := filepath.Join(lorasDir, "z-image", "zit-detail-slider")
	if err := os.MkdirAll(peftDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(peftDir, "adapter_config.json"), []byte(`{"r":16}`), 0o644)
	_ = os.WriteFile(filepath.Join(peftDir, "adapter_model.safetensors"), []byte("W"), 0o644)
	fl2v := filepath.Join(lorasDir, "fl2v.safetensors")
	_ = os.WriteFile(fl2v, []byte("FL2V"), 0o644)
	cat := map[string]any{
		"version": 1,
		"loras": []map[string]any{{
			"id": "zit-detail-slider", "target": "t2i", "name": "Detail Slider",
			"effect": "精细增减纹理", "kind": "peft", "host_path": peftDir, "enabled": true,
		}},
	}
	rawCat, _ := json.Marshal(cat)
	_ = os.WriteFile(filepath.Join(lorasDir, "catalog.json"), rawCat, 0o644)

	cfg := &config.Config{
		ListenAddr:    "0.0.0.0:29104",
		AccessKey:     "UnitTest-Key-987654",
		SessionSecret: "unit-test-secret",
		DataDir:       t.TempDir(),
		LorasDir:      lorasDir,
		TurboFL2VPath: fl2v,
	}
	keyStore, err := keys.NewStore(cfg.DataDir, cfg.AccessKey)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(cfg, nil, keyStore)
	handler.SetLoraRegistry(loras.NewRegistry(cfg.LorasDir, cfg.TurboFL2VPath, ""))

	req := httptest.NewRequest(http.MethodGet, "/api/endpoints", nil)
	rec := httptest.NewRecorder()
	handler.HandleEndpoints(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", rec.Code, rec.Body.String())
	}

	var resp Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	hasProxyLoras := false
	for _, rt := range resp.Proxy.Routes {
		if rt.Method == http.MethodGet && rt.Path == "/api/loras" {
			hasProxyLoras = true
		}
	}
	if !hasProxyLoras {
		t.Fatalf("expected Proxy.Routes to contain GET /api/loras, got %+v", resp.Proxy.Routes)
	}
	byID := make(map[string]ModelEndpoint)
	for _, m := range resp.Models {
		byID[m.ID] = m
	}
	if len(byID["t2i"].AvailableLoras) != 1 || byID["t2i"].AvailableLoras[0].ID != "zit-detail-slider" {
		t.Fatalf("expected t2i available_loras, got %+v", byID["t2i"].AvailableLoras)
	}
	if len(byID["video"].AvailableLoras) != 1 || byID["video"].AvailableLoras[0].ID != "turbo4" {
		t.Fatalf("expected video available_loras turbo4, got %+v", byID["video"].AvailableLoras)
	}
	for _, target := range []string{"t2i", "i2i", "image", "video"} {
		foundRoute := false
		wantPath := "/v1/" + target + "/loras"
		for _, rt := range byID[target].Routes {
			if rt.Method == http.MethodGet && rt.Path == wantPath {
				foundRoute = true
			}
		}
		if !foundRoute {
			t.Fatalf("model %s missing route %s", target, wantPath)
		}
	}
}
