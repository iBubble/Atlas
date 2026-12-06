package status

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCheckerOnlineAndOfflineGracefulDegradation(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.8-27b"}]}`))
	}))
	defer up.Close()

	upMusic := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"YuE2-3B"},{"id":"SheetSage2"}]}`))
	}))
	defer upMusic.Close()

	checker := NewChecker([]Endpoint{
		{ID: "llm", Name: "Qwen3.8-27B", Port: 29101, BaseURL: up.URL},
		{ID: "z_image", Name: "Z-Image-Turbo", Port: 29103, BaseURL: "http://127.0.0.1:1"},
		{ID: "qwen_edit", Name: "Qwen-Image-Edit-2511", Port: 29105, BaseURL: "http://127.0.0.1:1"},
		{ID: "image", Name: "MiniMax-H3-Image", Port: 29106, BaseURL: "http://127.0.0.1:1", OnDemand: true},
		{ID: "video", Name: "MiniMax-H3", Port: 29102, BaseURL: "http://127.0.0.1:1"},
		{ID: "music", Name: "YuE2-3B", Description: "常驻全曲音乐创作与翻唱（NPU 7）", Port: 29109, BaseURL: upMusic.URL},
	}, 500*time.Millisecond, DefaultsInfo{TurboFL2VPath: "/tmp/fl2v.safetensors"})

	res := checker.CheckAll(context.Background())
	if !res.Services["llm"].Online || len(res.Services["llm"].Models) != 1 || res.Services["llm"].Models[0] != "qwen3.8-27b" {
		t.Fatalf("unexpected llm status: %+v", res.Services["llm"])
	}
	if !res.Services["music"].Online || len(res.Services["music"].Models) != 2 || res.Services["music"].Models[0] != "YuE2-3B" || res.Services["music"].Models[1] != "SheetSage2" {
		t.Fatalf("unexpected music status: %+v", res.Services["music"])
	}
	if res.Services["image"].Online || res.Services["image"].State != "standby" {
		t.Fatalf("expected standby for on-demand 4K image, got %+v", res.Services["image"])
	}
	if res.Services["video"].Online || res.Services["video"].State != "deploying" {
		t.Fatalf("expected graceful offline status for video, got %+v", res.Services["video"])
	}
}
