package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"srvor-webui/internal/keys"
)

func newTestVideoGateway(t *testing.T, upstreamURL string, maxBody int64) (*ModelGateway, string) {
	t.Helper()
	store, err := keys.NewStore(t.TempDir(), "WebUIPass2026!")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	gw, err := NewModelGateway(ModelRouteConfig{
		Target: keys.TargetVideo, DisplayName: "MiniMax-H3", Prefix: "/v1/video",
		UpstreamBase: upstreamURL, RespTimeout: 10 * time.Second, MaxBodyBytes: maxBody,
	}, store)
	if err != nil {
		t.Fatalf("NewModelGateway: %v", err)
	}
	return gw, store.Get(keys.TargetVideo)
}

func assertErrorCode(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) string {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("expected HTTP %d, got %d body=%s", wantStatus, rec.Code, rec.Body.String())
	}
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode error JSON failed: %v body=%s", err, rec.Body.String())
	}
	if payload.Error.Code != wantCode {
		t.Fatalf("expected error code %q, got %q (msg=%q)", wantCode, payload.Error.Code, payload.Error.Message)
	}
	return payload.Error.Message
}

func TestVideoGatewayRejectsChatCompletions(t *testing.T) {
	var upstreamCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	gw, apiKey := newTestVideoGateway(t, upstream.URL, 512<<20)

	// 无 Key 仍必须严格返回 401
	rec401 := httptest.NewRecorder()
	gw.ServeHTTP(rec401, httptest.NewRequest(http.MethodPost, "/v1/video/chat/completions", strings.NewReader(`{}`)))
	assertErrorCode(t, rec401, http.StatusUnauthorized, "invalid_api_key")

	for _, p := range []string{"/v1/video/chat/completions", "/v1/video/v1/chat/completions", "/v1/video/completions"} {
		req := httptest.NewRequest(http.MethodPost, p, strings.NewReader(`{"model":"MiniMax-H3"}`))
		req.Header.Set("Authorization", "Bearer "+apiKey)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		msg := assertErrorCode(t, rec, http.StatusBadRequest, "unsupported_endpoint")
		if !strings.Contains(msg, "/v1/video/videos") {
			t.Fatalf("%s expected hint containing /v1/video/videos, got %q", p, msg)
		}
	}
	if upstreamCalls != 0 {
		t.Fatalf("expected 0 upstream calls for rejected chat endpoints, got %d", upstreamCalls)
	}
}

func TestVideoGatewayAsyncAndSyncRoutesProxy(t *testing.T) {
	var seen []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()
	gw, apiKey := newTestVideoGateway(t, upstream.URL, 512<<20)

	cases := []struct {
		method string
		path   string
		want   string
	}{
		{http.MethodPost, "/v1/video/videos", "POST /v1/videos"},
		{http.MethodGet, "/v1/video/videos/vid_1", "GET /v1/videos/vid_1"},
		{http.MethodGet, "/v1/video/videos/vid_1/content", "GET /v1/videos/vid_1/content"},
		{http.MethodPost, "/v1/video/videos/sync", "POST /v1/videos/sync"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader("body"))
		req.Header.Set("X-API-Key", apiKey)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s expected 200, got %d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	for i, tc := range cases {
		if seen[i] != tc.want {
			t.Fatalf("upstream[%d]=%q, want %q", i, seen[i], tc.want)
		}
	}
}

func TestGatewayMaxBodyBytesReturns413(t *testing.T) {
	var upstreamCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	gw, apiKey := newTestVideoGateway(t, upstream.URL, 64)

	// 1. Content-Length 明确超限 -> 前置返回 413，未触达上游
	req1 := httptest.NewRequest(http.MethodPost, "/v1/video/videos", strings.NewReader(strings.Repeat("x", 128)))
	req1.Header.Set("Authorization", "Bearer "+apiKey)
	rec1 := httptest.NewRecorder()
	gw.ServeHTTP(rec1, req1)
	assertErrorCode(t, rec1, http.StatusRequestEntityTooLarge, "request_too_large")
	if upstreamCalls != 0 {
		t.Fatalf("expected 0 upstream calls on Content-Length overflow, got %d", upstreamCalls)
	}

	// 2. 流式未知长度读取超限 -> MaxBytesReader 触发 ErrorHandler 返回 413
	req2 := httptest.NewRequest(http.MethodPost, "/v1/video/videos", strings.NewReader(strings.Repeat("y", 256)))
	req2.ContentLength = -1
	req2.Header.Set("Authorization", "Bearer "+apiKey)
	rec2 := httptest.NewRecorder()
	gw.ServeHTTP(rec2, req2)
	assertErrorCode(t, rec2, http.StatusRequestEntityTooLarge, "request_too_large")

	// 3. 上游不可用时仍返回 502 upstream_unavailable
	upstream.Close()
	req3 := httptest.NewRequest(http.MethodGet, "/v1/video/models", nil)
	req3.Header.Set("Authorization", "Bearer "+apiKey)
	rec3 := httptest.NewRecorder()
	gw.ServeHTTP(rec3, req3)
	assertErrorCode(t, rec3, http.StatusBadGateway, "upstream_unavailable")
}


func TestVideoGatewayNPU7MusicMutexDeferredAndSyncWait(t *testing.T) {
	var musicActive atomic.Bool
	musicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/status" {
			w.Header().Set("Content-Type", "application/json")
			if musicActive.Load() {
				_, _ = w.Write([]byte(`{"ok":true,"npu7_active":true,"busy":true}`))
			} else {
				_, _ = w.Write([]byte(`{"ok":true,"npu7_active":false,"busy":false}`))
			}
			return
		}
		http.NotFound(w, r)
	}))
	defer musicSrv.Close()

	var upstreamSubmits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos":
			upstreamSubmits.Add(1)
			_, _ = io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"up_vid_99","status":"in_progress","progress":10}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/up_vid_99":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"up_vid_99","status":"completed","progress":100}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/up_vid_99/content":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("MP4-BYTES-OK"))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos/sync":
			upstreamSubmits.Add(1)
			_, _ = io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("SYNC-MP4"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	gw, apiKey := newTestVideoGateway(t, upstream.URL, 8<<20)
	gw.EnableNPU7MusicMutex(musicSrv.URL, t.TempDir())
	gw.videoCoord.pollInterval = 25 * time.Millisecond
	defer gw.videoCoord.Close()

	// 1. 音乐空闲时零干预直接透传
	reqDirect := httptest.NewRequest(http.MethodPost, "/v1/video/videos", strings.NewReader("payload-direct"))
	reqDirect.Header.Set("Authorization", "Bearer "+apiKey)
	recDirect := httptest.NewRecorder()
	gw.ServeHTTP(recDirect, reqDirect)
	if recDirect.Code != http.StatusOK || !strings.Contains(recDirect.Body.String(), "up_vid_99") {
		t.Fatalf("expected direct passthrough when music idle, got %d %s", recDirect.Code, recDirect.Body.String())
	}

	// 2. 音乐占用 NPU 7 时，异步视频提交立即入本地延迟队列返回 200 queued，不触发上游提交
	musicActive.Store(true)
	reqDef := httptest.NewRequest(http.MethodPost, "/v1/video/videos", strings.NewReader("payload-deferred"))
	reqDef.Header.Set("Authorization", "Bearer "+apiKey)
	reqDef.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
	recDef := httptest.NewRecorder()
	gw.ServeHTTP(recDef, reqDef)
	if recDef.Code != http.StatusOK {
		t.Fatalf("expected deferred 200, got %d %s", recDef.Code, recDef.Body.String())
	}
	var defResp map[string]any
	_ = json.Unmarshal(recDef.Body.Bytes(), &defResp)
	localID, _ := defResp["id"].(string)
	if !strings.HasPrefix(localID, "video_q_") || defResp["status"] != "queued" || upstreamSubmits.Load() != 1 {
		t.Fatalf("unexpected deferred submit state: resp=%+v submits=%d", defResp, upstreamSubmits.Load())
	}
	if gw.QueuedCount() != 1 {
		t.Fatalf("expected QueuedCount=1, got %d", gw.QueuedCount())
	}

	// 排队期间查询 /content 返回 409
	reqContentWait := httptest.NewRequest(http.MethodGet, "/v1/video/videos/"+localID+"/content", nil)
	reqContentWait.Header.Set("Authorization", "Bearer "+apiKey)
	recContentWait := httptest.NewRecorder()
	gw.ServeHTTP(recContentWait, reqContentWait)
	if recContentWait.Code != http.StatusConflict {
		t.Fatalf("expected 409 while queued, got %d", recContentWait.Code)
	}

	// 3. 音乐释放后自动转发至上游，并透明重映射 ID 与下载成片
	musicActive.Store(false)
	deadline := time.Now().Add(2 * time.Second)
	var polledStatus string
	for time.Now().Before(deadline) {
		reqGet := httptest.NewRequest(http.MethodGet, "/v1/video/videos/"+localID, nil)
		reqGet.Header.Set("Authorization", "Bearer "+apiKey)
		recGet := httptest.NewRecorder()
		gw.ServeHTTP(recGet, reqGet)
		var st map[string]any
		_ = json.Unmarshal(recGet.Body.Bytes(), &st)
		polledStatus, _ = st["status"].(string)
		if polledStatus == "completed" {
			if st["id"] != localID {
				t.Fatalf("expected remapped id=%s, got %v", localID, st["id"])
			}
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if polledStatus != "completed" || upstreamSubmits.Load() != 2 || gw.QueuedCount() != 0 {
		t.Fatalf("expected forwarded completion, status=%s submits=%d queued=%d", polledStatus, upstreamSubmits.Load(), gw.QueuedCount())
	}

	reqContentOK := httptest.NewRequest(http.MethodGet, "/v1/video/videos/"+localID+"/content", nil)
	reqContentOK.Header.Set("Authorization", "Bearer "+apiKey)
	recContentOK := httptest.NewRecorder()
	gw.ServeHTTP(recContentOK, reqContentOK)
	if recContentOK.Code != http.StatusOK || recContentOK.Body.String() != "MP4-BYTES-OK" {
		t.Fatalf("expected proxied MP4 content, got %d %q", recContentOK.Code, recContentOK.Body.String())
	}

	// 4. 同步视频在音乐忙碌时等待，客户端取消立即返回 499
	musicActive.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	reqSync := httptest.NewRequest(http.MethodPost, "/v1/video/videos/sync", strings.NewReader("sync-body")).WithContext(ctx)
	reqSync.Header.Set("Authorization", "Bearer "+apiKey)
	recSync := httptest.NewRecorder()
	gw.ServeHTTP(recSync, reqSync)
	if recSync.Code != 499 {
		t.Fatalf("expected 499 when sync client disconnects while waiting, got %d", recSync.Code)
	}

	// 5. 音乐服务离线 fail-open 放行
	musicSrv.Close()
	reqFailOpen := httptest.NewRequest(http.MethodPost, "/v1/video/videos/sync", strings.NewReader("sync-ok"))
	reqFailOpen.Header.Set("Authorization", "Bearer "+apiKey)
	recFailOpen := httptest.NewRecorder()
	gw.ServeHTTP(recFailOpen, reqFailOpen)
	if recFailOpen.Code != http.StatusOK || recFailOpen.Body.String() != "SYNC-MP4" {
		t.Fatalf("expected fail-open sync passthrough, got %d %q", recFailOpen.Code, recFailOpen.Body.String())
	}
}
