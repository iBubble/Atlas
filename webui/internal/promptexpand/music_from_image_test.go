package promptexpand

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestComposeMusicFromImagesMultimodalAndValidation(t *testing.T) {
	var seenThinking any
	var seenImageURLs []string
	var seenSysPrompt string
	var seenUserText string

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.8-27b"}]}`))
		case "/v1/chat/completions":
			seenImageURLs = nil
			seenUserText = ""
			var req struct {
				Messages []struct {
					Role    string `json:"role"`
					Content any    `json:"content"`
				} `json:"messages"`
				ChatTemplateKwargs map[string]any `json:"chat_template_kwargs"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if req.ChatTemplateKwargs != nil {
				seenThinking = req.ChatTemplateKwargs["enable_thinking"]
			}
			for _, m := range req.Messages {
				if m.Role == "system" {
					seenSysPrompt, _ = m.Content.(string)
				}
				if m.Role == "user" {
					if parts, ok := m.Content.([]any); ok {
						for _, p := range parts {
							pm, _ := p.(map[string]any)
							switch pm["type"] {
							case "image_url":
								iu, _ := pm["image_url"].(map[string]any)
								if u, _ := iu["url"].(string); u != "" {
									seenImageURLs = append(seenImageURLs, u)
								}
							case "text":
								seenUserText, _ = pm["text"].(string)
							}
						}
					}
				}
			}
			reply := "<think>analyze colors</think>\n```json\n" +
				`{"scene_summary":"金色暮光洒在海浪与孤独的灯塔上，海风卷起思念。","title":"《灯塔来信》","style":"cinematic folk ballad, warm acoustic guitar, cello, expressive female vocal, ocean breeze mood, 80 bpm","lyrics":"[intro]\n\n[verse]\n灯塔在黄昏尽头亮起微光\n\n[chorus]\n浪花把信带回远方"}` +
				"\n```"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": reply}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockLLM.Close()

	exp := New(mockLLM.URL)

	// 1. Validation: 0 images and >4 images
	if _, err := exp.ComposeMusicFromImages(t.Context(), MusicFromImageRequest{}); err == nil {
		t.Fatalf("expected error on 0 images")
	}
	tooMany := make([]MusicImageInput, 5)
	if _, err := exp.ComposeMusicFromImages(t.Context(), MusicFromImageRequest{Images: tooMany}); err == nil {
		t.Fatalf("expected error on 5 images")
	}

	// 2. Two multimodal images + zh lyrics + female vocal
	res, err := exp.ComposeMusicFromImages(t.Context(), MusicFromImageRequest{
		Images: []MusicImageInput{
			{Name: "a.jpg", ContentType: "image/jpeg", Data: []byte("IMG1")},
			{Name: "b.png", ContentType: "image/png", Data: []byte("IMG2")},
		},
		Hint:      "写给海边的思念",
		Lang:      "zh",
		VocalPref: "female",
	})
	if err != nil {
		t.Fatalf("ComposeMusicFromImages failed: %v", err)
	}
	if seenThinking != false {
		t.Fatalf("expected enable_thinking=false, got %v", seenThinking)
	}
	if len(seenImageURLs) != 2 || !strings.HasPrefix(seenImageURLs[0], "data:image/jpeg;base64,") || !strings.HasPrefix(seenImageURLs[1], "data:image/png;base64,") {
		t.Fatalf("unexpected image_url parts: %+v", seenImageURLs)
	}
	if !strings.Contains(seenUserText, "写给海边的思念") || !strings.Contains(seenSysPrompt, "female vocal") {
		t.Fatalf("expected hint and female vocal rule, user=%q sys=%q", seenUserText, seenSysPrompt)
	}
	if res.Title != "灯塔来信" || !strings.Contains(res.SceneSummary, "灯塔") || !strings.Contains(res.Style, "acoustic guitar") || !strings.Contains(res.Lyrics, "[chorus]") {
		t.Fatalf("unexpected parsed result: %+v", res)
	}

	// 3. Instrumental mode prompt guidance
	if _, err := exp.ComposeMusicFromImages(t.Context(), MusicFromImageRequest{
		Images:    []MusicImageInput{{Name: "c.jpg", Data: []byte("IMG3")}},
		VocalPref: "instrumental",
	}); err != nil {
		t.Fatalf("instrumental mode failed: %v", err)
	}
	if !strings.Contains(seenSysPrompt, "instrumental, no vocals") {
		t.Fatalf("expected instrumental instruction in system prompt, got %q", seenSysPrompt)
	}
}
