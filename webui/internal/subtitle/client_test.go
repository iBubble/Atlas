package subtitle

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
