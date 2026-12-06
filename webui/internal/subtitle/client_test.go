package subtitle

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNormalizeLangs(t *testing.T) {
	cases := []struct {
		zh, en bool
		raw    string
		want   []string
	}{
		{true, false, "", []string{"zh"}},
		{false, true, "", []string{"en"}},
		{true, true, "", []string{"zh", "en"}},
		{false, false, "en,zh,zh-cn", []string{"zh", "en"}},
		{false, false, "jp,fr", []string{}},
	}
	for _, tc := range cases {
		got := NormalizeLangs(tc.zh, tc.en, tc.raw)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("NormalizeLangs(%v,%v,%q)=%v want %v", tc.zh, tc.en, tc.raw, got, tc.want)
		}
	}
}

func TestClientBurnOutcomes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/subtitles/burn" {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseMultipartForm(4 << 20)
		prompt := r.FormValue("prompt")
		if strings.Contains(prompt, "silent") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":     "no_speech",
				"message":    "未检测到有效人声对白",
				"elapsed_ms": 210,
			})
			return
		}
		if strings.Contains(prompt, "fail500") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"detail": "ffmpeg error"})
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("X-Subtitle-Status", "burned")
		w.Header().Set("X-Subtitle-Langs", r.FormValue("langs"))
		w.Header().Set("X-Subtitle-Count", "2")
		w.Header().Set("X-Subtitle-Elapsed-Ms", "950")
		w.Header().Set("X-Subtitle-Preview-B64", base64.StdEncoding.EncodeToString([]byte("[0.1s-2.0s] 你好 / Hello")))
		_, _ = w.Write([]byte("BURNED_MP4"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, 5*time.Second)

	res, err := c.Burn(context.Background(), []byte("RAW"), []string{"zh", "en"}, "talk")
	if err != nil {
		t.Fatalf("Burn burned failed: %v", err)
	}
	if res.Status != "burned" || string(res.VideoBytes) != "BURNED_MP4" || res.CueCount != 2 || !strings.Contains(res.PreviewText, "你好 / Hello") {
		t.Fatalf("unexpected BurnResult: %+v", res)
	}

	resNo, err := c.Burn(context.Background(), []byte("RAW"), []string{"zh"}, "silent scene")
	if err != nil {
		t.Fatalf("Burn no_speech failed: %v", err)
	}
	if resNo.Status != "no_speech" || len(resNo.VideoBytes) != 0 {
		t.Fatalf("expected no_speech, got %+v", resNo)
	}

	if _, err := c.Burn(context.Background(), []byte("RAW"), []string{"zh"}, "fail500"); err == nil || !strings.Contains(err.Error(), "ffmpeg error") {
		t.Fatalf("expected error containing ffmpeg error, got %v", err)
	}
}

func TestClientUnderstandMedia(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/media/understand" {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseMultipartForm(4 << 20)
		if r.FormValue("lang") == "bad" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"detail": "不支持的语言"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":          "ok",
			"media_type":      "audio",
			"transcript_text": "[00:00 - 00:02] 测试语音",
		})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, 5*time.Second)
	code, raw, err := c.UnderstandMedia(context.Background(), "multipart/form-data; boundary=abc", 0, strings.NewReader("--abc\r\nContent-Disposition: form-data; name=\"lang\"\r\n\r\nauto\r\n--abc--\r\n"))
	if err != nil || code != http.StatusOK || !strings.Contains(string(raw), "测试语音") {
		t.Fatalf("UnderstandMedia failed: code=%d err=%v body=%s", code, err, string(raw))
	}
	code2, raw2, err2 := c.UnderstandMedia(context.Background(), "multipart/form-data; boundary=abc", 0, strings.NewReader("--abc\r\nContent-Disposition: form-data; name=\"lang\"\r\n\r\nbad\r\n--abc--\r\n"))
	if err2 != nil || code2 != http.StatusBadRequest || ExtractErrorDetail(raw2) != "不支持的语言" {
		t.Fatalf("UnderstandMedia error pass-through failed: code=%d err=%v raw=%s", code2, err2, string(raw2))
	}
}

func TestClientExtractVideoThumb(t *testing.T) {
	fakeJPG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/media/thumbnail" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("filename") == "ok.mp4" && r.URL.Query().Get("max_side") == "480" {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(fakeJPG)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, 5*time.Second)
	got, err := c.ExtractVideoThumb(context.Background(), "ok.mp4", 480)
	if err != nil || len(got) != len(fakeJPG) {
		t.Fatalf("ExtractVideoThumb failed: err=%v len=%d", err, len(got))
	}
	if _, err := c.ExtractVideoThumb(context.Background(), "missing.mp4", 480); err == nil {
		t.Fatalf("expected error on 404 thumbnail")
	}
}

func TestClientComposeMTVLipSyncAndVideoLipSync(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/mtv/compose":
			_ = r.ParseMultipartForm(4 << 20)
			lip := r.FormValue("lip_sync")
			_, _, vErr := r.FormFile("vocals")
			if lip != "true" || vErr != nil {
				http.Error(w, fmt.Sprintf("missing lip_sync=%q vErr=%v", lip, vErr), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("X-MTV-Duration", "12.0")
			w.Header().Set("X-MTV-Clip-Count", "1")
			w.Header().Set("X-MTV-Timeline-Segments", "1")
			w.Header().Set("X-MTV-Cue-Count", "2")
			w.Header().Set("X-MTV-LipSync-Frames", "48")
			w.Header().Set("X-MTV-Elapsed-Ms", "321")
			_, _ = w.Write([]byte("MTV_LIP_MP4"))
		case "/v1/videos/lip-sync":
			_ = r.ParseMultipartForm(4 << 20)
			if _, _, err := r.FormFile("vocals"); err != nil {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"no_face_or_speech","synced_frames":0,"total_frames":24,"message":"无人脸"}`))
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("X-LipSync-Status", "synced")
			w.Header().Set("X-LipSync-Frames", "36")
			w.Header().Set("X-LipSync-Total-Frames", "48")
			w.Header().Set("X-LipSync-Elapsed-Ms", "450")
			_, _ = w.Write([]byte("VID_LIP_MP4"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, 5*time.Second)
	comp, err := c.ComposeMTV(context.Background(), []byte("AUDIO"), "a.flac", [][]byte{[]byte("CLIP")}, MTVComposeOptions{
		LipSync: true, VocalsBytes: []byte("VOC"), VocalsName: "vocals.wav",
	})
	if err != nil || comp.LipSyncFrames != 48 || string(comp.VideoBytes) != "MTV_LIP_MP4" {
		t.Fatalf("ComposeMTV lip-sync failed: err=%v res=%+v", err, comp)
	}

	resSynced, err := c.LipSyncVideo(context.Background(), []byte("RAW"), []byte("VOC"), "v.wav")
	if err != nil || resSynced.Status != "synced" || resSynced.SyncedFrames != 36 || string(resSynced.VideoBytes) != "VID_LIP_MP4" {
		t.Fatalf("LipSyncVideo synced failed: err=%v res=%+v", err, resSynced)
	}

	resNoFace, err := c.LipSyncVideo(context.Background(), []byte("RAW"), nil, "")
	if err != nil || resNoFace.Status != "no_face_or_speech" || len(resNoFace.VideoBytes) != 0 {
		t.Fatalf("LipSyncVideo no_face_or_speech failed: err=%v res=%+v", err, resNoFace)
	}
}
