package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSubmitAndAwaitVideoAsyncLifecycle(t *testing.T) {
	origInterval := videoAsyncPollInterval
	videoAsyncPollInterval = 10 * time.Millisecond
	defer func() { videoAsyncPollInterval = origInterval }()

	var polls atomic.Int32
	var deleted atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "video_gen_ok_1", "status": "queued", "progress": 0,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/video_gen_ok_1":
			n := polls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id": "video_gen_ok_1", "status": "in_progress", "progress": 50,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":               "video_gen_ok_1",
				"status":           "completed",
				"progress":         100,
				"inference_time_s": 2180.5,
				"peak_memory_mb":   31245.25,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/video_gen_ok_1/content":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("ASYNC_MP4_OK"))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/videos/video_gen_ok_1":
			deleted.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "video_gen_ok_1", "deleted": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := submitAndAwaitVideo(context.Background(), newUpstreamHTTPClient(0), srv.URL, "multipart/form-data; boundary=x", []byte("body"))
	if err != nil {
		t.Fatalf("异步视频生成意外失败: %v", err)
	}
	if string(res.VideoBytes) != "ASYNC_MP4_OK" || res.RequestID != "video_gen_ok_1" {
		t.Fatalf("返回结果不符合预期: %+v", res)
	}
	if res.InferenceTimeS != "2180.500" || res.PeakMemoryMB != "31245.250" {
		t.Fatalf("性能指标解析异常: inf=%q mem=%q", res.InferenceTimeS, res.PeakMemoryMB)
	}
	if !deleted.Load() {
		t.Fatal("下载完成后应清理上游临时视频记录")
	}
}

func TestSubmitAndAwaitVideoFailedNoRetryAndCleanup(t *testing.T) {
	origInterval := videoAsyncPollInterval
	videoAsyncPollInterval = 10 * time.Millisecond
	defer func() { videoAsyncPollInterval = origInterval }()

	var polls atomic.Int32
	var deleted atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "video_gen_fail", "status": "queued"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/video_gen_fail":
			polls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "video_gen_fail",
				"status": "failed",
				"error":  map[string]any{"code": 500, "message": "out of memory"},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/videos/video_gen_fail":
			deleted.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "video_gen_fail", "deleted": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_, err := submitAndAwaitVideo(context.Background(), newUpstreamHTTPClient(0), srv.URL, "multipart/form-data; boundary=x", []byte("body"))
	if err == nil || !strings.Contains(err.Error(), "out of memory") {
		t.Fatalf("期望返回 out of memory 错误，实际: %v", err)
	}
	if polls.Load() != 1 {
		t.Fatalf("失败状态应立即终止且不重试，实际轮询次数=%d", polls.Load())
	}
	if !deleted.Load() {
		t.Fatal("上游任务失败后应触发 DELETE 清理")
	}
}

func TestSubmitAndAwaitVideoTransientRecover(t *testing.T) {
	origInterval := videoAsyncPollInterval
	videoAsyncPollInterval = 10 * time.Millisecond
	defer func() { videoAsyncPollInterval = origInterval }()

	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "video_gen_retry", "status": "queued"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/video_gen_retry":
			n := polls.Add(1)
			if n <= 2 {
				http.Error(w, "temporary unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "video_gen_retry", "status": "completed"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/video_gen_retry/content":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("RECOVERED_MP4"))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/videos/video_gen_retry":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := submitAndAwaitVideo(context.Background(), newUpstreamHTTPClient(0), srv.URL, "multipart/form-data; boundary=x", []byte("body"))
	if err != nil {
		t.Fatalf("瞬态 503 抖动恢复失败: %v", err)
	}
	if string(res.VideoBytes) != "RECOVERED_MP4" || polls.Load() != 3 {
		t.Fatalf("期望 3 次轮询后恢复并下载成功，实际 bytes=%q polls=%d", string(res.VideoBytes), polls.Load())
	}
}

func TestSubmitAndAwaitVideoCancelTriggersDelete(t *testing.T) {
	origInterval := videoAsyncPollInterval
	videoAsyncPollInterval = 15 * time.Millisecond
	defer func() { videoAsyncPollInterval = origInterval }()

	deletedCh := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "video_gen_cancel", "status": "queued"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/video_gen_cancel":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "video_gen_cancel", "status": "in_progress"})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/videos/video_gen_cancel":
			select {
			case deletedCh <- struct{}{}:
			default:
			}
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	_, err := submitAndAwaitVideo(ctx, newUpstreamHTTPClient(0), srv.URL, "multipart/form-data; boundary=x", []byte("body"))
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("期望返回上下文取消错误，实际: %v", err)
	}
	select {
	case <-deletedCh:
	case <-time.After(time.Second):
		t.Fatal("取消轮询时应向下游发送 DELETE 清理指令")
	}
}

func TestSubmitAndAwaitVideoFallbackSync(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/videos/sync" {
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("X-Inference-Time-S", "42.5")
			_, _ = w.Write([]byte("SYNC_FALLBACK_MP4"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	res, err := submitAndAwaitVideo(context.Background(), newUpstreamHTTPClient(0), srv.URL, "multipart/form-data; boundary=x", []byte("body"))
	if err != nil {
		t.Fatalf("404 回退同步接口失败: %v", err)
	}
	if string(res.VideoBytes) != "SYNC_FALLBACK_MP4" || res.InferenceTimeS != "42.5" {
		t.Fatalf("同步回退返回值异常: %+v", res)
	}
}
