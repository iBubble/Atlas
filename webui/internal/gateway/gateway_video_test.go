package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
