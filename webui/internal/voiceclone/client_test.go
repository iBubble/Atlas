package voiceclone

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientVoiceOperations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/voices":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"voices": []VoiceProfile{{ID: "vp_1", Name: "男中音", PitchLabel: "男声 · 中低音区"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/progress":
			_ = json.NewEncoder(w).Encode(ProgressInfo{
				Active:      true,
				Stage:       "diffusing",
				StageLabel:  "Seed-VC 正在渲染目标音色（第 1/2 段）",
				Detail:      "BigVGAN 重建中",
				Progress:    58,
				ETASeconds:  42,
				Chunk:       1,
				TotalChunks: 2,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/voices/learn":
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				t.Fatalf("parse multipart: %v", err)
			}
			if got := r.FormValue("name"); got != "测试声音" {
				t.Fatalf("unexpected voice name: %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"voice": VoiceProfile{ID: "vp_2", Name: "测试声音", F0MedianHz: 132.5, EmbeddingDim: 192},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/voices/vp_2/sample":
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write([]byte("RIFFmockwav"))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/voices/convert":
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				t.Fatalf("parse convert multipart: %v", err)
			}
			w.Header().Set("X-VoiceClone-Voice-Name", "测试声音")
			w.Header().Set("X-VoiceClone-Pitch-Shift", "-2")
			w.Header().Set("X-VoiceClone-Duration", "12.4")
			w.Header().Set("X-VoiceClone-Elapsed-Ms", "3210")
			if r.FormValue("separate_bgm") == "false" {
				if got := r.FormValue("diffusion_steps"); got != "12" {
					t.Fatalf("expected steps 12, got %q", got)
				}
				_, _ = io.WriteString(w, "fLaCdry")
			} else {
				if got := r.FormValue("diffusion_steps"); got != "16" {
					t.Fatalf("expected clamped default steps 16, got %q", got)
				}
				_, _ = io.WriteString(w, "fLaCmock")
			}
		case r.Method == http.MethodPost && r.URL.Path == "/v1/voices/tts-clone":
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				t.Fatalf("parse tts-clone multipart: %v", err)
			}
			if got := r.FormValue("text"); got != "你好皮休科技" {
				t.Fatalf("unexpected tts text: %q", got)
			}
			w.Header().Set("X-VoiceClone-Voice-Name", "测试声音")
			w.Header().Set("X-VoiceClone-TTS-Voice", "zh-CN-YunxiNeural")
			w.Header().Set("X-VoiceClone-Duration", "4.2")
			_, _ = io.WriteString(w, "fLaCtts")
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/voices/vp_2":
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			http.Error(w, `{"detail":"not found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, 5*time.Second)
	ctx := context.Background()

	list, err := c.ListVoices(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "vp_1" {
		t.Fatalf("ListVoices mismatch: %+v, err=%v", list, err)
	}
	prog, err := c.GetProgress(ctx)
	if err != nil || !prog.Active || prog.ETASeconds != 42 || prog.Progress != 58 {
		t.Fatalf("GetProgress mismatch: %+v, err=%v", prog, err)
	}
	vp, err := c.LearnVoice(ctx, []byte("audiodata"), "demo.m4a", "测试声音")
	if err != nil || vp.ID != "vp_2" || vp.EmbeddingDim != 192 {
		t.Fatalf("LearnVoice mismatch: %+v, err=%v", vp, err)
	}
	sample, err := c.FetchSample(ctx, "vp_2")
	if err != nil || string(sample) != "RIFFmockwav" {
		t.Fatalf("FetchSample mismatch: %q, err=%v", sample, err)
	}
	res, err := c.ConvertSong(ctx, []byte("songbytes"), "song.flac", "vp_2", "flac", true, 99)
	if err != nil || res.PitchShift != -2 || res.DurationS != 12.4 || string(res.AudioBytes) != "fLaCmock" {
		t.Fatalf("ConvertSong mismatch: %+v, err=%v", res, err)
	}
	dryRes, err := c.ConvertSongWithOpts(ctx, []byte("songbytes"), "voice.wav", "vp_2", "flac", false, 12, false)
	if err != nil || string(dryRes.AudioBytes) != "fLaCdry" {
		t.Fatalf("ConvertSongWithOpts mismatch: %+v, err=%v", dryRes, err)
	}
	ttsRes, err := c.TTSClone(ctx, "你好皮休科技", "vp_2", "auto", "+0%", "flac", true, 12)
	if err != nil || ttsRes.TTSVoice != "zh-CN-YunxiNeural" || string(ttsRes.AudioBytes) != "fLaCtts" {
		t.Fatalf("TTSClone mismatch: %+v, err=%v", ttsRes, err)
	}
	if err := c.DeleteVoice(ctx, "vp_2"); err != nil {
		t.Fatalf("DeleteVoice failed: %v", err)
	}
}

func TestClientGuards(t *testing.T) {
	var nilClient *Client
	if _, err := nilClient.ListVoices(context.Background()); err == nil || !strings.Contains(err.Error(), "未配置") {
		t.Fatalf("expected unconfigured error, got %v", err)
	}
	c := NewClient("http://127.0.0.1:1", time.Second)
	if _, err := c.ConvertSong(context.Background(), nil, "a.flac", "", "flac", true, 16); err == nil {
		t.Fatal("expected error for missing song/voice_id")
	}
}
