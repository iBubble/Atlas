package proxy

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/subtitle"
)

func TestChatProxyHandleParseMedia(t *testing.T) {
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/media/understand" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.FormValue("max_frames") != "6" {
			t.Fatalf("expected max_frames=6, got %q", r.FormValue("max_frames"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":          "ok",
			"media_type":      "video",
			"has_speech":      true,
			"transcript_text": "[00:00 - 00:03] 演示视频",
		})
	}))
	defer sidecar.Close()

	cp := NewChatProxy("http://127.0.0.1:1", 200<<20)
	cp.SetSubtitleClient(subtitle.NewClient(sidecar.URL, 5*time.Second))

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("max_frames", "6")
	part, _ := mw.CreateFormFile("file", "demo.mp4")
	_, _ = part.Write([]byte("FAKE_MP4"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/chat/parse-media", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	cp.HandleParseMedia(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "演示视频") {
		t.Fatalf("HandleParseMedia expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Verify upload size guard enforces maxBytes limit (1MB proxy limit vs >3MB content)
	smallProxy := NewChatProxy("http://127.0.0.1:1", 1<<20)
	smallProxy.SetSubtitleClient(subtitle.NewClient(sidecar.URL, 5*time.Second))
	reqBig := httptest.NewRequest(http.MethodPost, "/api/chat/parse-media", bytes.NewReader(make([]byte, 4<<20)))
	reqBig.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	recBig := httptest.NewRecorder()
	smallProxy.HandleParseMedia(recBig, reqBig)
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized upload, got %d", recBig.Code)
	}
}
