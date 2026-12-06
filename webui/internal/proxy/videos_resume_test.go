package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/tasks"
)

func TestVideoProxyResumeFromFile(t *testing.T) {
	origPoll := videoAsyncPollInterval
	videoAsyncPollInterval = 15 * time.Millisecond
	defer func() { videoAsyncPollInterval = origPoll }()

	var polls atomic.Int32
	var deleted atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/vid_resume_123":
			n := polls.Add(1)
			st := "in_progress"
			if n >= 2 {
				st = "completed"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":               "vid_resume_123",
				"status":           st,
				"inference_time_s": 88.5,
				"peak_memory_mb":   24500.0,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/vid_resume_123/content":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("FAKE_MP4_RESUMED_DATA"))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/videos/vid_resume_123":
			deleted.Store(true)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()

	outDir := t.TempDir()
	store, err := gallery.NewStore(outDir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	tm := tasks.NewManager(map[string]int{"video": 1})
	tm.BindConcurrencyGroup("npu67", 1, "video", "recast", "mtv")
	vp := NewVideoProxy(up.URL, "", "", 10<<20, 10*time.Second, tm, store)

	resumePath := filepath.Join(t.TempDir(), "resume_video_jobs.json")
	payload, _ := json.Marshal([]ResumableVideoJob{{
		TaskType:      "ref2va",
		Prompt:        "营养元素卡通动画",
		UpstreamJobID: "vid_resume_123",
		Params:        map[string]any{"task": "ref2va", "duration": 15},
	}})
	if err := os.WriteFile(resumePath, payload, 0o600); err != nil {
		t.Fatalf("write resume file: %v", err)
	}

	if got := vp.ResumeFromFile(resumePath); got != 1 {
		t.Fatalf("expected 1 resumed job, got %d", got)
	}
	if _, err := os.Stat(resumePath); !os.IsNotExist(err) {
		t.Fatalf("expected resume file deleted immediately, err=%v", err)
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		list := tm.List("video")
		if len(list) == 1 && list[0].Status == tasks.StatusSucceeded {
			if !deleted.Load() {
				t.Fatalf("expected upstream DELETE after resume completion")
			}
			items, _ := store.List("videos")
			if len(items) != 1 || !strings.Contains(items[0].Prompt, "营养元素") {
				t.Fatalf("expected saved video in gallery, got %+v", items)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("resumed task did not succeed in time: %+v", tm.List("video"))
}
