package main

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
	"srvor-webui/internal/endpoints"
	"srvor-webui/internal/gallery"
	"srvor-webui/internal/keys"
	"srvor-webui/internal/loras"
	"srvor-webui/internal/npu5"
	"srvor-webui/internal/proxy"
	"srvor-webui/internal/status"
	"srvor-webui/internal/tasks"
	"srvor-webui/internal/telemetry"
)

func TestBuildMuxEndpointsAndGatewayHotRotation(t *testing.T) {
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.8-27b"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer mockLLM.Close()

	mockZImg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"Z-Image-Turbo"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer mockZImg.Close()

	mockMusic := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"YuE2-3B"},{"id":"SheetSage2"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer mockMusic.Close()

	cfg := &config.Config{
		ListenAddr:       "0.0.0.0:29104",
		AccessKey:        "MuxRouteTestKey!2026",
		SessionSecret:    "mux-route-secret",
		LLMBaseURL:       mockLLM.URL,
		ZImageBaseURL:    mockZImg.URL,
		QwenEditBaseURL:  "http://127.0.0.1:1",
		VideoBaseURL:     "http://127.0.0.1:1",
		ImageBaseURL:     "http://127.0.0.1:1",
		MusicBaseURL:     mockMusic.URL,
		SwitchdBaseURL:   "http://127.0.0.1:1",
		OutputsDir:       t.TempDir(),
		DataDir:          t.TempDir(),
		StatusTimeout:    300 * time.Millisecond,
		ImageTaskTimeout: 5 * time.Second,
		VideoTaskTimeout: 5 * time.Second,
		MusicTaskTimeout: 5 * time.Second,
		MaxUploadBytes:   8 << 20,
	}

	store, err := gallery.NewStore(cfg.OutputsDir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	keyStore, err := keys.NewStore(cfg.DataDir, cfg.AccessKey)
	if err != nil {
		t.Fatalf("keys.NewStore: %v", err)
	}
	authenticator := auth.New(cfg.AccessKey, cfg.SessionSecret, false)
	authenticator.SetKeyProvider(func() string { return keyStore.Get(keys.TargetWebUI) })
	taskMgr := tasks.NewManager(map[string]int{"voiceclone": 1})
	taskMgr.BindConcurrencyGroup("npu5", 1, "z_image", "qwen_edit", "image")
	taskMgr.BindConcurrencyGroup("npu67", 1, "video", "recast", "mtv", "music")
	npu5Ctrl := npu5.NewController(cfg.SwitchdBaseURL, "", taskMgr)
	checker := status.NewChecker([]status.Endpoint{
		{ID: "llm", Name: "Qwen3.8-27B", Port: 29101, BaseURL: cfg.LLMBaseURL},
		{ID: "z_image", Name: "Z-Image-Turbo", Port: 29103, BaseURL: cfg.ZImageBaseURL},
		{ID: "qwen_edit", Name: "Qwen-Image-Edit-2511", Port: 29105, BaseURL: cfg.QwenEditBaseURL},
		{ID: "image", Name: "MiniMax-H3-Image", Port: 29106, BaseURL: cfg.ImageBaseURL, OnDemand: true},
		{ID: "video", Name: "MiniMax-H3", Port: 29102, BaseURL: cfg.VideoBaseURL},
		{ID: "music", Name: "YuE2-3B", Port: 29109, BaseURL: cfg.MusicBaseURL},
	}, cfg.StatusTimeout, status.DefaultsInfo{})
	checker.SetNPU5Controller(npu5Ctrl)
	gateways, err := buildGateways(cfg, keyStore)
	if err != nil {
		t.Fatalf("buildGateways: %v", err)
	}
	epHandler := endpoints.NewHandler(cfg, checker, keyStore)
	lorasDir := t.TempDir()
	peftDir := filepath.Join(lorasDir, "z-image", "zit-detail-slider")
	_ = os.MkdirAll(peftDir, 0o755)
	_ = os.WriteFile(filepath.Join(peftDir, "adapter_config.json"), []byte(`{"r":16}`), 0o644)
	_ = os.WriteFile(filepath.Join(peftDir, "adapter_model.safetensors"), []byte("W"), 0o644)
	catBytes, _ := json.Marshal(map[string]any{
		"version": 1,
		"loras": []map[string]any{{
			"id": "zit-detail-slider", "target": "t2i", "name": "Detail Slider",
			"effect": "精细纹理", "kind": "peft", "host_path": peftDir, "enabled": true,
		}},
	})
	_ = os.WriteFile(filepath.Join(lorasDir, "catalog.json"), catBytes, 0o644)
	loraReg := loras.NewRegistry(lorasDir, "", "")
	t2iP := proxy.NewT2IProxy(cfg.ZImageBaseURL, cfg.MaxUploadBytes, cfg.ImageTaskTimeout, taskMgr, store)
	i2iP := proxy.NewI2IProxy(cfg.QwenEditBaseURL, cfg.MaxUploadBytes, cfg.ImageTaskTimeout, taskMgr, store)
	imgP := proxy.NewImageProxy(cfg.ImageBaseURL, cfg.MaxUploadBytes, cfg.ImageTaskTimeout, taskMgr, store)
	vidP := proxy.NewVideoProxy(cfg.VideoBaseURL, "", "", cfg.MaxUploadBytes, cfg.VideoTaskTimeout, taskMgr, store)
	attachLoraRegistry(loraReg, gateways, t2iP, i2iP, imgP, vidP, epHandler)

	chatP := proxy.NewChatProxy(cfg.LLMBaseURL, cfg.MaxUploadBytes)
	telCollector := telemetry.NewCollector(
		npu5Ctrl,
		taskMgr,
		chatP,
		map[string]telemetry.InflightCounter{"llm": gateways.llm, "video": gateways.video},
		[]telemetry.Endpoint{{ID: "llm", BaseURL: cfg.LLMBaseURL}},
	)
	mux := buildMux(
		authenticator, checker, epHandler, npu5Ctrl, gateways,
		chatP,
		proxy.NewPromptExpander(cfg.LLMBaseURL),
		t2iP, i2iP, imgP, vidP,
		proxy.NewRecastProxy(cfg.VideoBaseURL, cfg.QwenEditBaseURL, "", cfg.MaxUploadBytes, cfg.VideoTaskTimeout, taskMgr, store),
		proxy.NewMusicProxy(cfg.MusicBaseURL, cfg.MaxUploadBytes, cfg.MusicTaskTimeout, taskMgr, store),
		proxy.NewVoiceCloneProxy(nil, cfg.MaxUploadBytes, cfg.MusicTaskTimeout, taskMgr, store),
		proxy.NewMTVProxy(cfg.VideoBaseURL, cfg.ZImageBaseURL, "", "", cfg.MaxUploadBytes, cfg.VideoTaskTimeout, taskMgr, store),
		taskMgr, store, loraReg, telCollector,
	)

	// Unauthenticated requests strictly return 401
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/status"},
		{http.MethodGet, "/api/telemetry"},
		{http.MethodGet, "/api/endpoints"},
		{http.MethodGet, "/api/loras"},
		{http.MethodPut, "/api/endpoints/keys"},
		{http.MethodGet, "/api/npu5/status"},
		{http.MethodPost, "/api/npu5/switch"},
		{http.MethodPost, "/api/t2i/tasks"},
		{http.MethodPost, "/api/i2i/tasks"},
		{http.MethodPost, "/api/recast/tasks"},
		{http.MethodPost, "/api/music/compose-prompt"},
		{http.MethodPost, "/api/music/compose-from-image"},
		{http.MethodPost, "/api/music/plan"},
		{http.MethodPost, "/api/music/transcribe"},
		{http.MethodPost, "/api/music/tasks"},
		{http.MethodPost, "/api/music/mtv/storyboard"},
		{http.MethodPost, "/api/music/mtv/tasks"},
		{http.MethodPost, "/api/prompt/expand"},
		{http.MethodPost, "/api/chat/parse-media"},
		{http.MethodGet, "/v1/llm/models"},
		{http.MethodGet, "/v1/t2i/models"},
		{http.MethodGet, "/v1/t2i/loras"},
		{http.MethodGet, "/v1/i2i/models"},
		{http.MethodGet, "/v1/music/models"},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s expected 401, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// Authenticated GET /api/endpoints returns 200 + 6 models
	reqEP := httptest.NewRequest(http.MethodGet, "/api/endpoints", nil)
	reqEP.Header.Set("X-Access-Key", cfg.AccessKey)
	recEP := httptest.NewRecorder()
	mux.ServeHTTP(recEP, reqEP)
	if recEP.Code != http.StatusOK || !strings.Contains(recEP.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("GET /api/endpoints failed: code=%d cc=%q", recEP.Code, recEP.Header().Get("Cache-Control"))
	}
	var epResp endpoints.Response
	if err := json.Unmarshal(recEP.Body.Bytes(), &epResp); err != nil || len(epResp.Models) != 6 {
		t.Fatalf("invalid endpoints json (want 6 models): err=%v count=%d", err, len(epResp.Models))
	}

	// Initial Music key works on /v1/music/models
	musKey := keyStore.Get(keys.TargetMusic)
	reqMus := httptest.NewRequest(http.MethodGet, "/v1/music/models", nil)
	reqMus.Header.Set("Authorization", "Bearer "+musKey)
	recMus := httptest.NewRecorder()
	mux.ServeHTTP(recMus, reqMus)
	if recMus.Code != http.StatusOK || !strings.Contains(recMus.Body.String(), "YuE2-3B") {
		t.Fatalf("expected 200 on /v1/music/models, got %d %s", recMus.Code, recMus.Body.String())
	}

	// Initial T2I key works on /v1/t2i/models and /v1/t2i/loras
	t2iKey := keyStore.Get(keys.TargetT2I)
	reqT2I := httptest.NewRequest(http.MethodGet, "/v1/t2i/models", nil)
	reqT2I.Header.Set("Authorization", "Bearer "+t2iKey)
	recT2I := httptest.NewRecorder()
	mux.ServeHTTP(recT2I, reqT2I)
	if recT2I.Code != http.StatusOK || !strings.Contains(recT2I.Body.String(), "Z-Image-Turbo") || !strings.Contains(recT2I.Body.String(), "zit-detail-slider") {
		t.Fatalf("expected 200 with available_loras on /v1/t2i/models, got %d %s", recT2I.Code, recT2I.Body.String())
	}

	reqT2ILoras := httptest.NewRequest(http.MethodGet, "/v1/t2i/loras", nil)
	reqT2ILoras.Header.Set("X-API-Key", t2iKey)
	recT2ILoras := httptest.NewRecorder()
	mux.ServeHTTP(recT2ILoras, reqT2ILoras)
	if recT2ILoras.Code != http.StatusOK || !strings.Contains(recT2ILoras.Body.String(), "zit-detail-slider") {
		t.Fatalf("expected 200 on /v1/t2i/loras, got %d %s", recT2ILoras.Code, recT2ILoras.Body.String())
	}

	// Authenticated GET /api/loras returns 200 + no-store
	reqLorasAPI := httptest.NewRequest(http.MethodGet, "/api/loras", nil)
	reqLorasAPI.Header.Set("X-Access-Key", cfg.AccessKey)
	recLorasAPI := httptest.NewRecorder()
	mux.ServeHTTP(recLorasAPI, reqLorasAPI)
	if recLorasAPI.Code != http.StatusOK || !strings.Contains(recLorasAPI.Header().Get("Cache-Control"), "no-store") || !strings.Contains(recLorasAPI.Body.String(), "zit-detail-slider") {
		t.Fatalf("GET /api/loras failed: code=%d cc=%q body=%s", recLorasAPI.Code, recLorasAPI.Header().Get("Cache-Control"), recLorasAPI.Body.String())
	}

	// Authenticated GET /api/telemetry returns 200 + no-store + hardware & concurrency + active_tasks & by_service
	reqTel := httptest.NewRequest(http.MethodGet, "/api/telemetry", nil)
	reqTel.Header.Set("X-Access-Key", cfg.AccessKey)
	recTel := httptest.NewRecorder()
	mux.ServeHTTP(recTel, reqTel)
	telBody := recTel.Body.String()
	if recTel.Code != http.StatusOK || !strings.Contains(recTel.Header().Get("Cache-Control"), "no-store") || !strings.Contains(telBody, `"hardware"`) || !strings.Contains(telBody, `"concurrency"`) || !strings.Contains(telBody, `"active_tasks"`) || !strings.Contains(telBody, `"by_service"`) {
		t.Fatalf("GET /api/telemetry failed: code=%d cc=%q body=%s", recTel.Code, recTel.Header().Get("Cache-Control"), telBody)
	}

	// Hot rotate LLM key via PUT /api/endpoints/keys
	oldLLMKey := keyStore.Get(keys.TargetLLM)
	putReq := httptest.NewRequest(http.MethodPut, "/api/endpoints/keys", bytes.NewBufferString(`{"target":"llm","api_key":"sk-live-rotated-2026"}`))
	putReq.Header.Set("X-Access-Key", cfg.AccessKey)
	putRec := httptest.NewRecorder()
	mux.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/endpoints/keys failed: %d %s", putRec.Code, putRec.Body.String())
	}
	recOld := httptest.NewRecorder()
	reqOld := httptest.NewRequest(http.MethodGet, "/v1/llm/models", nil)
	reqOld.Header.Set("Authorization", "Bearer "+oldLLMKey)
	mux.ServeHTTP(recOld, reqOld)
	if recOld.Code != http.StatusUnauthorized {
		t.Fatalf("expected old llm key 401 immediately, got %d", recOld.Code)
	}

	// Independent menu routes render dedicated pages
	for _, pg := range []struct {
		path   string
		id     string
		script string
	}{
		{"/chat", "chat", "/chat.js"},
		{"/t2i", "t2i", "/t2i.js"},
		{"/i2i", "i2i", "/i2i.js"},
		{"/image", "image", "/image.js"},
		{"/video", "video", "/video.js"},
		{"/recast", "recast", "/recast.js"},
		{"/music", "music", "/music.js"},
		{"/gallery", "gallery", "/gallery.js"},
		{"/api-docs", "api", "/api-docs.js"},
	} {
		recPage := httptest.NewRecorder()
		mux.ServeHTTP(recPage, httptest.NewRequest(http.MethodGet, pg.path, nil))
		pageBody := recPage.Body.String()
		if recPage.Code != http.StatusOK || !strings.Contains(pageBody, `data-page="`+pg.id+`"`) || !strings.Contains(pageBody, pg.script) {
			t.Fatalf("GET %s expected 200 independent page %q with %s, got %d", pg.path, pg.id, pg.script, recPage.Code)
		}
	}

	// Static assets include all 7 navigation tabs and t2i.js / i2i.js
	recIdx := httptest.NewRecorder()
	mux.ServeHTTP(recIdx, httptest.NewRequest(http.MethodGet, "/", nil))
	body := recIdx.Body.String()
	for _, tabText := range []string{"多模态对话", "文生图", "图生图", "4K 文生图与改图", "音视频生成", "白模换角", "音乐创作", "作品画廊", "API 接口"} {
		if !strings.Contains(body, tabText) {
			t.Fatalf("index.html missing menu item %q", tabText)
		}
	}
	for _, js := range []string{"/core.js", "/chat.js", "/pdf-reader.js", "/t2i.js", "/i2i.js", "/image.js", "/video.js", "/recast.js", "/music.js", "/gallery.js", "/api-docs.js"} {
		recJS := httptest.NewRecorder()
		mux.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, js, nil))
		if recJS.Code != http.StatusOK {
			t.Fatalf("expected %s HTTP 200, got %d", js, recJS.Code)
		}
		if js == "/chat.js" {
			jsBody := recJS.Body.String()
			for _, want := range []string{"application/pdf", "/pdf-reader.js"} {
				if !strings.Contains(jsBody, want) {
					t.Fatalf("/chat.js missing %q", want)
				}
			}
		}
		if js == "/video.js" {
			jsBody := recJS.Body.String()
			if !strings.Contains(jsBody, `<input id="vid-auto-expand" type="checkbox" />`) || strings.Contains(jsBody, `id="vid-auto-expand" type="checkbox" checked`) {
				t.Fatalf("/video.js expected vid-auto-expand unchecked by default")
			}
			for _, subID := range []string{`id="vid-subtitle-enabled"`, `id="vid-subtitle-zh"`, `id="vid-subtitle-en"`} {
				if !strings.Contains(jsBody, subID) {
					t.Fatalf("/video.js missing subtitle control %s", subID)
				}
			}
		}
		if js == "/api-docs.js" {
			jsBody := recJS.Body.String()
			for _, want := range []string{"多模态对话", "图像模型", "音视频与统一代理", `data-act="tab"`} {
				if !strings.Contains(jsBody, want) {
					t.Fatalf("/api-docs.js missing %q", want)
				}
			}
		}
	}
}
