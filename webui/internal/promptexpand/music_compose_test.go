package promptexpand

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestComposeMusicAndHandleHTTP(t *testing.T) {
	var seenUserContent string
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.8-27b"}]}`))
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			var req struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			for _, m := range req.Messages {
				if m.Role == "user" {
					seenUserContent = m.Content
				}
			}
			reply := "<think>plan</think>\n```json\n" +
				`{"style":"melancholic mandopop ballad, sparse piano and cello, emotional female vocal, 76 bpm","lyrics":"[intro]\n\n[verse]\n拖着行李站在凌晨的站台\n\n[chorus]\n不再回头看这座冰冷的城市\n\n[outro]"}` +
				"\n```"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"content": reply}},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockLLM.Close()

	exp := New(mockLLM.URL)

	// 1. Auto fallback: theme omitted -> uses style text as theme
	req := httptest.NewRequest(http.MethodPost, "/api/music/compose-prompt", bytes.NewBufferString(`{"style":"一段描述一个女人心灰意冷离开这座城市","target":"both","lang":"zh"}`))
	rec := httptest.NewRecorder()
	exp.HandleMusicCompose(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out MusicComposeResult
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !strings.Contains(seenUserContent, "一段描述一个女人心灰意冷离开这座城市") {
		t.Fatalf("expected fallback theme in user prompt, got %q", seenUserContent)
	}
	if !strings.Contains(out.Style, "mandopop ballad") || !strings.Contains(out.Lyrics, "[chorus]") {
		t.Fatalf("unexpected compose result: %+v", out)
	}

	// 2. Empty theme & style -> 400
	badReq := httptest.NewRequest(http.MethodPost, "/api/music/compose-prompt", bytes.NewBufferString(`{"theme":"","target":"both"}`))
	badRec := httptest.NewRecorder()
	exp.HandleMusicCompose(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty input, got %d", badRec.Code)
	}
}

func TestSplitLyricSectionsAndFullSongStoryboard(t *testing.T) {
	lyrics := "[intro]\n(Soft night piano)\n\n[verse]\n霓虹在窗外慢慢熄灭\n收拾好行囊最后告别\n\n[chorus]\n走出这座拥挤的城市\n把回忆留给清晨的风"
	secs := SplitLyricSections(lyrics)
	if len(secs) != 3 {
		t.Fatalf("expected 3 lyric sections, got %d: %+v", len(secs), secs)
	}
	if secs[0].Section != "[intro]" || secs[2].Section != "[chorus]" {
		t.Fatalf("unexpected section tags: %+v", secs)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen"}]}`))
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "application/json")
			// Simulate returning a full-song array matching 12 segments
			segs := make([]MTVSegmentPlan, 0, 12)
			for i := 0; i < 12; i++ {
				segs = append(segs, MTVSegmentPlan{
					Section:      "[verse]",
					LyricExcerpt: "测试歌词片段",
					Duration:     15,
					Prompt:       "Cinematic rainy city street shot, warm sodium streetlights, slow dolly motion",
				})
			}
			b, _ := json.Marshal(map[string]any{"segments": segs})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": string(b)}}},
			})
		}
	}))
	defer srv.Close()

	exp := New(srv.URL)
	plan, _, err := exp.GenerateLyricMTVStoryboard(t.Context(), MTVStoryboardRequest{
		Style:         "cinematic ballad, piano, 72 bpm",
		Lyrics:        lyrics,
		VideoMode:     "t2va",
		SongDurationS: 172.5,
		ClipDuration:  15,
		CoverFullSong: true,
	})
	if err != nil {
		t.Fatalf("GenerateLyricMTVStoryboard failed: %v", err)
	}
	if len(plan) != 12 {
		t.Fatalf("expected 12 segments for 172.5s @ 15s/clip, got %d", len(plan))
	}
	var sum float64
	for _, s := range plan {
		if s.Duration < 4 || s.Duration > 15 || strings.TrimSpace(s.Prompt) == "" {
			t.Fatalf("invalid segment: %+v", s)
		}
		sum += s.Duration
	}
	if sum < 172.5 {
		t.Fatalf("expected full-song coverage >= 172.5s, got %.1fs", sum)
	}
}

func TestMTVStoryboardLipSyncPrompt(t *testing.T) {
	var seenSys string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen"}]}`))
		case "/v1/chat/completions":
			var reqBody struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			if len(reqBody.Messages) > 0 {
				seenSys = reqBody.Messages[0].Content
			}
			b, _ := json.Marshal(map[string]any{
				"segments": []MTVSegmentPlan{
					{Section: "[verse]", LyricExcerpt: "微风吹过脸庞", Duration: 12, Prompt: "Chest-up medium close-up of lead vocalist facing camera singing clearly under warm key light"},
				},
			})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": string(b)}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	exp := New(srv.URL)
	plan, _, err := exp.GenerateLyricMTVStoryboard(t.Context(), MTVStoryboardRequest{
		Style:        "pop vocal",
		Lyrics:       "[verse]\n微风吹过脸庞",
		VideoMode:    "t2va",
		ClipCount:    1,
		ClipDuration: 12,
		LipSync:      true,
	})
	if err != nil || len(plan) != 1 {
		t.Fatalf("GenerateLyricMTVStoryboard lip_sync failed: err=%v len=%d", err, len(plan))
	}
	if !strings.Contains(seenSys, "LIP-SYNC DIRECTIVE") || strings.Contains(seenSys, "avoiding close-up lip-sync") {
		t.Fatalf("expected lip-sync directive in system prompt, got: %s", seenSys)
	}

	secs := SplitLyricSections("[intro]\n(Piano solo)\n[verse]\n星光洒满街道")
	fb := buildLyricMTVFallback("pop", "", secs, 2, 10, 20, true)
	if strings.Contains(fb[0].Prompt, "moving lips") {
		t.Fatalf("expected intro instrumental fallback without singing close-up, got: %s", fb[0].Prompt)
	}
	if !strings.Contains(fb[1].Prompt, "moving lips") {
		t.Fatalf("expected vocal verse fallback with moving lips directive, got: %s", fb[1].Prompt)
	}
}
