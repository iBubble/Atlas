package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/keys"
	"srvor-webui/internal/promptexpand"
)

func TestImageGatewayAutoPromptExpand(t *testing.T) {
	var seenBody map[string]any
	imgUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenBody = nil
		_ = json.NewDecoder(r.Body).Decode(&seenBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"UE5H"}]}`))
	}))
	defer imgUp.Close()

	llmCalls := 0
	llmUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "qwen3.8-27b"}}})
			return
		}
		llmCalls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]string{
					"content": "A photorealistic candid cinematic photograph of a young Chinese male software engineer coding intensely at night.",
				},
			}},
		})
	}))
	defer llmUp.Close()

	store, err := keys.NewStore(t.TempDir(), "WebUIPass2026!")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	gw, err := NewModelGateway(ModelRouteConfig{
		Target:       keys.TargetImage,
		DisplayName:  "MiniMax-H3-Image",
		Prefix:       "/v1/image",
		UpstreamBase: imgUp.URL,
		RespTimeout:  10 * time.Second,
		MaxBodyBytes: 8 << 20,
	}, store)
	if err != nil {
		t.Fatalf("NewModelGateway: %v", err)
	}
	gw.SetPromptExpander(promptexpand.New(llmUp.URL))
	apiKey := store.Get(keys.TargetImage)

	// 1. Chinese short prompt -> auto expanded + random seed injected + X-Prompt-Expanded: true
	req1 := httptest.NewRequest(http.MethodPost, "/v1/image/images/generations", strings.NewReader(`{"prompt":"画一个程序员李锋编码","size":"1024x1024"}`))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Authorization", "Bearer "+apiKey)
	rec1 := httptest.NewRecorder()
	gw.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("case 1 status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	if rec1.Header().Get("X-Prompt-Expanded") != "true" {
		t.Fatalf("expected X-Prompt-Expanded=true, got %q", rec1.Header().Get("X-Prompt-Expanded"))
	}
	if !strings.HasPrefix(seenBody["prompt"].(string), "A photorealistic") {
		t.Fatalf("expected expanded prompt upstream, got %v", seenBody["prompt"])
	}
	if seed, ok := seenBody["seed"].(float64); !ok || seed <= 0 {
		t.Fatalf("expected injected positive random seed, got %#v", seenBody["seed"])
	}
	if _, exists := seenBody["prompt_expand"]; exists {
		t.Fatal("prompt_expand must be stripped before forwarding")
	}

	// 2. Explicit prompt_expand=false -> strip field and pass through original prompt
	beforeCalls := llmCalls
	req2 := httptest.NewRequest(http.MethodPost, "/v1/image/images/generations", strings.NewReader(`{"prompt":"短中文测试","prompt_expand":false,"size":"1024x1024"}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-API-Key", apiKey)
	rec2 := httptest.NewRecorder()
	gw.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || llmCalls != beforeCalls || seenBody["prompt"] != "短中文测试" {
		t.Fatalf("expected passthrough when prompt_expand=false: code=%d calls=%d body=%#v", rec2.Code, llmCalls, seenBody)
	}
	if _, exists := seenBody["prompt_expand"]; exists {
		t.Fatal("prompt_expand=false must still be stripped upstream")
	}
	if rec2.Header().Get("X-Prompt-Expanded") != "" {
		t.Fatalf("expected no X-Prompt-Expanded header, got %q", rec2.Header().Get("X-Prompt-Expanded"))
	}

	// 3. Long English prompt (>=25 words) -> pass through untouched
	longEn := "A photorealistic candid cinematic photograph of a young Chinese male software engineer focused intensely at a dual monitor workstation typing on a mechanical keyboard illuminated by warm desk lamp lighting"
	req3 := httptest.NewRequest(http.MethodPost, "/v1/image/images/generations", strings.NewReader(`{"prompt":"`+longEn+`","size":"1024x1024"}`))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("X-API-Key", apiKey)
	rec3 := httptest.NewRecorder()
	gw.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK || llmCalls != beforeCalls || seenBody["prompt"] != longEn {
		t.Fatalf("expected long English passthrough: code=%d calls=%d body=%#v", rec3.Code, llmCalls, seenBody)
	}
}
