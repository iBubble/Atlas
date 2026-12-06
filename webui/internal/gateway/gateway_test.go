package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/keys"
	"srvor-webui/internal/loras"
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

func TestGatewayLorasEndpointModelsAndQuickResolve(t *testing.T) {
	lorasDir := t.TempDir()
	t2iDir := filepath.Join(lorasDir, "z-image", "zit-detail-slider")
	imgDir := filepath.Join(lorasDir, "minimax-h3-image", "h3img-super-detail")
	for _, d := range []string{t2iDir, imgDir} {
		_ = os.MkdirAll(d, 0o755)
		_ = os.WriteFile(filepath.Join(d, "adapter_config.json"), []byte(`{"r":16}`), 0o644)
		_ = os.WriteFile(filepath.Join(d, "adapter_model.safetensors"), []byte("W"), 0o644)
	}
	cat := map[string]any{
		"version": 1,
		"loras": []map[string]any{
			{
				"id": "zit-detail-slider", "target": "t2i", "name": "Detail Slider",
				"effect": "精细纹理", "kind": "peft", "host_path": t2iDir,
				"local_path": "/cache/z/zit-detail-slider", "recommended_scale": 0.8, "enabled": true,
			},
			{
				"id": "h3img-super-detail", "target": "image", "name": "Super-Detail 4MP",
				"effect": "微纹理锐化", "kind": "peft", "host_path": imgDir,
				"local_path": "/cache/img/h3img-super-detail", "recommended_scale": 0.85, "enabled": true,
			},
		},
	}
	rawCat, _ := json.Marshal(cat)
	_ = os.WriteFile(filepath.Join(lorasDir, "catalog.json"), rawCat, 0o644)
	reg := loras.NewRegistry(lorasDir, "", "")

	var seenBodies []map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"Z-Image-Turbo"}]}`))
			return
		}
		if r.URL.Path == "/v1/images/generations" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			seenBodies = append(seenBodies, body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"b64_json":"UE5H"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	store, _ := keys.NewStore(t.TempDir(), "WebUIPass2026!")
	t2iGW, _ := NewModelGateway(ModelRouteConfig{
		Target: keys.TargetT2I, DisplayName: "Z-Image-Turbo", Prefix: "/v1/t2i",
		UpstreamBase: upstream.URL, RespTimeout: 5 * time.Second, MaxBodyBytes: 8 << 20,
	}, store)
	t2iGW.SetLoraRegistry(reg)

	imgGW, _ := NewModelGateway(ModelRouteConfig{
		Target: keys.TargetImage, DisplayName: "MiniMax-H3-Image", Prefix: "/v1/image",
		UpstreamBase: upstream.URL, RespTimeout: 5 * time.Second, MaxBodyBytes: 8 << 20,
	}, store)
	imgGW.SetLoraRegistry(reg)

	i2iGW, _ := NewModelGateway(ModelRouteConfig{
		Target: keys.TargetI2I, DisplayName: "Qwen-Image-Edit-2511", Prefix: "/v1/i2i",
		UpstreamBase: upstream.URL, RespTimeout: 5 * time.Second, MaxBodyBytes: 8 << 20,
	}, store)
	i2iGW.SetLoraRegistry(reg)

	// 1. GET /v1/t2i/loras 未鉴权 401，鉴权 200；空 i2i 返回 data: []
	rec401 := httptest.NewRecorder()
	t2iGW.ServeHTTP(rec401, httptest.NewRequest(http.MethodGet, "/v1/t2i/loras", nil))
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /v1/t2i/loras, got %d", rec401.Code)
	}
	t2iKey := store.Get(keys.TargetT2I)
	reqLoras := httptest.NewRequest(http.MethodGet, "/v1/t2i/loras", nil)
	reqLoras.Header.Set("Authorization", "Bearer "+t2iKey)
	recLoras := httptest.NewRecorder()
	t2iGW.ServeHTTP(recLoras, reqLoras)
	if recLoras.Code != http.StatusOK || !strings.Contains(recLoras.Body.String(), "zit-detail-slider") {
		t.Fatalf("expected 200 with zit-detail-slider, got %d %s", recLoras.Code, recLoras.Body.String())
	}

	reqEmpty := httptest.NewRequest(http.MethodGet, "/v1/i2i/loras", nil)
	reqEmpty.Header.Set("X-API-Key", store.Get(keys.TargetI2I))
	recEmpty := httptest.NewRecorder()
	i2iGW.ServeHTTP(recEmpty, reqEmpty)
	if recEmpty.Code != http.StatusOK || !strings.Contains(recEmpty.Body.String(), `"data":[]`) {
		t.Fatalf("expected empty data:[], got %d %s", recEmpty.Code, recEmpty.Body.String())
	}

	// 2. GET /v1/t2i/models 注入 available_loras 并保持 object/data 与 Content-Length
	reqModels := httptest.NewRequest(http.MethodGet, "/v1/t2i/models", nil)
	reqModels.Header.Set("X-API-Key", t2iKey)
	recModels := httptest.NewRecorder()
	t2iGW.ServeHTTP(recModels, reqModels)
	if recModels.Code != http.StatusOK {
		t.Fatalf("GET /v1/t2i/models failed: %d %s", recModels.Code, recModels.Body.String())
	}
	var mObj map[string]any
	if err := json.Unmarshal(recModels.Body.Bytes(), &mObj); err != nil {
		t.Fatalf("decode models json: %v", err)
	}
	avail, _ := mObj["available_loras"].([]any)
	if mObj["object"] != "list" || len(avail) != 1 {
		t.Fatalf("expected object=list and 1 available_loras, got %#v", mObj)
	}

	// 3. POST /v1/t2i/images/generations 快捷 id / lora_name 补全 + 已带 local_path 不覆盖
	for _, bodyStr := range []string{
		`{"prompt":"西湖","lora":{"id":"zit-detail-slider"}}`,
		`{"prompt":"西湖","lora":{"lora_name":"Detail Slider","scale":1.1}}`,
		`{"prompt":"西湖","lora":{"name":"custom","local_path":"/custom/p"}}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/t2i/images/generations", strings.NewReader(bodyStr))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", t2iKey)
		rec := httptest.NewRecorder()
		t2iGW.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST t2i failed: %d %s", rec.Code, rec.Body.String())
		}
	}
	l0 := seenBodies[0]["lora"].(map[string]any)
	l1 := seenBodies[1]["lora"].(map[string]any)
	l2 := seenBodies[2]["lora"].(map[string]any)
	if l0["local_path"] != "/cache/z/zit-detail-slider" || l0["scale"] != 0.8 || seenBodies[0]["num_inference_steps"] != float64(9) {
		t.Fatalf("unexpected case 0: %#v", seenBodies[0])
	}
	if l1["name"] != "zit-detail-slider" || l1["local_path"] != "/cache/z/zit-detail-slider" || l1["scale"] != 1.1 {
		t.Fatalf("unexpected case 1: %#v", seenBodies[1])
	}
	if l2["name"] != "custom" || l2["local_path"] != "/custom/p" {
		t.Fatalf("unexpected case 2: %#v", seenBodies[2])
	}

	// 4. TargetImage 同样补全快捷 id
	reqImg := httptest.NewRequest(http.MethodPost, "/v1/image/images/generations", strings.NewReader(`{"prompt":"test","lora":{"id":"h3img-super-detail"}}`))
	reqImg.Header.Set("Content-Type", "application/json")
	reqImg.Header.Set("Authorization", "Bearer "+store.Get(keys.TargetImage))
	recImg := httptest.NewRecorder()
	imgGW.ServeHTTP(recImg, reqImg)
	if recImg.Code != http.StatusOK {
		t.Fatalf("POST image failed: %d %s", recImg.Code, recImg.Body.String())
	}
	l3 := seenBodies[3]["lora"].(map[string]any)
	if l3["local_path"] != "/cache/img/h3img-super-detail" || l3["scale"] != 0.85 {
		t.Fatalf("unexpected image quick resolve: %#v", l3)
	}
}
