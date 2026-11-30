package proxy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/tasks"
)

func TestPromptExpanderHTTPAndSystemPrompt(t *testing.T) {
	var captured map[string]any
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]string{{"id": "qwen3.8-27b-custom"}},
			})
		case "/v1/chat/completions":
			_ = json.NewDecoder(r.Body).Decode(&captured)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]string{
						"content": "<think>ignored</think>\"A photorealistic medium shot of an East Asian software engineer coding intensely at a dual-monitor workstation.\"",
					},
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer llmSrv.Close()

	exp := NewPromptExpander(llmSrv.URL)
	req := httptest.NewRequest(http.MethodPost, "/api/prompt/expand", strings.NewReader(`{"prompt":"画一个程序员写代码","mode":"image_edit","ref_count":2}`))
	rec := httptest.NewRecorder()
	exp.HandleExpand(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		ExpandedPrompt string `json:"expanded_prompt"`
		ElapsedMS      int64  `json:"elapsed_ms"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !strings.HasPrefix(out.ExpandedPrompt, "A photorealistic") || strings.Contains(out.ExpandedPrompt, "<think>") {
		t.Fatalf("unexpected cleaned prompt: %q", out.ExpandedPrompt)
	}
	if captured["model"] != "qwen3.8-27b-custom" {
		t.Fatalf("expected detected model, got %v", captured["model"])
	}
	ctk, _ := captured["chat_template_kwargs"].(map[string]any)
	if ctk == nil || ctk["enable_thinking"] != false {
		t.Fatalf("expected enable_thinking=false, got %#v", captured["chat_template_kwargs"])
	}
	msgs, _ := captured["messages"].([]any)
	sysMsg, _ := msgs[0].(map[string]any)["content"].(string)
	if !strings.Contains(sysMsg, "<Picture 1>") || !strings.Contains(sysMsg, "<Picture 2>") {
		t.Fatalf("expected Picture reference tokens in edit system prompt: %q", sysMsg)
	}
}

func TestImageAutoExpandRandomSeedAndFallback(t *testing.T) {
	var sentPrompt string
	var sentSeed float64
	imgUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		sentPrompt, _ = body["prompt"].(string)
		sentSeed, _ = body["seed"].(float64)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output_format": "png",
			"data":          []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("PNG"))}},
		})
	}))
	defer imgUp.Close()

	llmUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "qwen3.8-27b"}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "Expanded rich English visual description of Li Feng coding."}}},
		})
	}))
	defer llmUp.Close()

	store, _ := gallery.NewStore(t.TempDir())
	tm := tasks.NewManager(map[string]int{"image": 1})
	ip := NewImageProxy(imgUp.URL, 16<<20, 10*time.Second, tm, store)
	ip.SetPromptExpander(NewPromptExpander(llmUp.URL))

	// 1. Auto expand succeeds + auto random seed generated
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("prompt", "画一个程序员李锋编码")
	_ = mw.WriteField("size", "1024x1024")
	_ = mw.WriteField("auto_expand", "true")
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/images/tasks", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	ip.HandleSubmit(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("submit failed: %d %s", rec.Code, rec.Body.String())
	}
	var tk tasks.Task
	_ = json.Unmarshal(rec.Body.Bytes(), &tk)

	seedStr, _ := tk.Params["seed"].(string)
	seedInt, err := strconv.Atoi(seedStr)
	if err != nil || seedInt <= 0 {
		t.Fatalf("expected auto positive random seed, got %q", seedStr)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := tm.Get(tk.ID)
		if cur.Status == tasks.StatusSucceeded {
			if sentPrompt != "Expanded rich English visual description of Li Feng coding." {
				t.Fatalf("expected expanded prompt sent to engine, got %q", sentPrompt)
			}
			if int(sentSeed) != seedInt {
				t.Fatalf("expected seed %d sent to engine, got %v", seedInt, sentSeed)
			}
			if cur.Params["expanded_prompt"] != sentPrompt || cur.Params["original_prompt"] != "画一个程序员李锋编码" {
				t.Fatalf("expected original & expanded prompts in params: %#v", cur.Params)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 2. Fallback gracefully when LLM is unavailable
	ip.SetPromptExpander(NewPromptExpander("http://127.0.0.1:1"))
	var buf2 bytes.Buffer
	mw2 := multipart.NewWriter(&buf2)
	_ = mw2.WriteField("prompt", "fallback original prompt")
	_ = mw2.WriteField("auto_expand", "true")
	_ = mw2.Close()
	req2 := httptest.NewRequest(http.MethodPost, "/api/images/tasks", &buf2)
	req2.Header.Set("Content-Type", mw2.FormDataContentType())
	rec2 := httptest.NewRecorder()
	ip.HandleSubmit(rec2, req2)
	var tk2 tasks.Task
	_ = json.Unmarshal(rec2.Body.Bytes(), &tk2)
	deadline2 := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline2) {
		cur, _ := tm.Get(tk2.ID)
		if cur.Status == tasks.StatusSucceeded {
			if sentPrompt != "fallback original prompt" || cur.Params["expand_status"] != "fallback" {
				t.Fatalf("expected graceful fallback, sent=%q params=%#v", sentPrompt, cur.Params)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("fallback task did not finish in time")
}

func TestPromptExpanderZImageZhAndT2IExec(t *testing.T) {
	var capturedSys []string
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "qwen3.8-27b"}}})
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		msgs, _ := req["messages"].([]any)
		if len(msgs) > 0 {
			sys, _ := msgs[0].(map[string]any)["content"].(string)
			capturedSys = append(capturedSys, sys)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{
				"content": "优化后提示词：冬日清晨的阳光轻柔地洒在厚实洁白的雪地上，一只毛发蓬松金黄的橘猫惬意地蜷卧在雪面暖阳里。",
			}}},
		})
	}))
	defer llmSrv.Close()

	exp := NewPromptExpander(llmSrv.URL)
	req := httptest.NewRequest(http.MethodPost, "/api/prompt/expand", strings.NewReader(`{"prompt":"一只在雪地里晒太阳的橘猫","mode":"z_image_zh","ref_count":0}`))
	rec := httptest.NewRecorder()
	exp.HandleExpand(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		ExpandedPrompt string `json:"expanded_prompt"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !strings.HasPrefix(out.ExpandedPrompt, "冬日清晨") || strings.Contains(out.ExpandedPrompt, "优化后提示词") {
		t.Fatalf("unexpected cleaned zh prompt: %q", out.ExpandedPrompt)
	}

	var sentPrompt string
	zUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		sentPrompt, _ = body["prompt"].(string)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output_format": "png",
			"data":          []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("ZIMG"))}},
		})
	}))
	defer zUp.Close()

	store, _ := gallery.NewStore(t.TempDir())
	tm := tasks.NewManager(map[string]int{"z_image": 1})
	t2iP := NewT2IProxy(zUp.URL, 16<<20, 10*time.Second, tm, store)
	t2iP.SetPromptExpander(exp)

	reqT := httptest.NewRequest(http.MethodPost, "/api/t2i/tasks", strings.NewReader(`{"prompt":"一只在雪地里晒太阳的橘猫","auto_expand":true}`))
	reqT.Header.Set("Content-Type", "application/json")
	recT := httptest.NewRecorder()
	t2iP.HandleSubmit(recT, reqT)
	if recT.Code != http.StatusAccepted {
		t.Fatalf("t2i submit failed: %d %s", recT.Code, recT.Body.String())
	}
	var tk tasks.Task
	_ = json.Unmarshal(recT.Body.Bytes(), &tk)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := tm.Get(tk.ID)
		if cur.Status == tasks.StatusSucceeded {
			if !strings.HasPrefix(sentPrompt, "冬日清晨") {
				t.Fatalf("expected zh expanded prompt sent to Z-Image, got %q", sentPrompt)
			}
			if cur.Params["expanded_prompt"] != sentPrompt || cur.Params["expand_status"] != "expanded" {
				t.Fatalf("unexpected task params: %#v", cur.Params)
			}
			if len(capturedSys) != 2 || !strings.Contains(capturedSys[0], "严禁翻译成英文") || !strings.Contains(capturedSys[1], "严禁翻译成英文") {
				t.Fatalf("expected z_image_zh system prompt for both calls, got %d calls", len(capturedSys))
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("z_image zh expand task did not finish in time")
}
