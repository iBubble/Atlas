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

func TestLLMGatewayContextAndTokenCompat(t *testing.T) {
	var seenBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.8-27b","max_model_len":32768}]}`))
			return
		}
		seenBody = nil
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &seenBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","choices":[{"message":{"content":"OK"}}]}`))
	}))
	defer upstream.Close()

	store, err := keys.NewStore(t.TempDir(), "WebUIPass2026!")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	gw, err := NewModelGateway(ModelRouteConfig{
		Target:       keys.TargetLLM,
		DisplayName:  "Qwen3.8-27B",
		Prefix:       "/v1/llm",
		UpstreamBase: upstream.URL,
		RespTimeout:  10 * time.Second,
		MaxBodyBytes: 16 << 20,
	}, store)
	if err != nil {
		t.Fatalf("NewModelGateway: %v", err)
	}
	apiKey := store.Get(keys.TargetLLM)

	send := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/llm/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+apiKey)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
		}
		return rec
	}

	// 1. Cherry Studio 复现：max_tokens=32768 + 27183 字符 -> 清除 max_tokens
	longPrompt := strings.Repeat("测", 27183)
	rec1 := send(`{"model":"qwen3.8-27b","messages":[{"role":"user","content":"` + longPrompt + `"}],"max_tokens":32768}`)
	if rec1.Header().Get("X-Gateway-Compat") != "llm-params-adjusted" {
		t.Fatalf("expected compat header, got %q", rec1.Header().Get("X-Gateway-Compat"))
	}
	if _, exists := seenBody["max_tokens"]; exists {
		t.Fatalf("expected max_tokens removed, got %#v", seenBody["max_tokens"])
	}

	// 2. max_completion_tokens=131072 -> 清除 max_completion_tokens
	send(`{"model":"qwen3.8-27b","messages":[{"role":"user","content":"你好"}],"max_completion_tokens":131072}`)
	if _, exists := seenBody["max_completion_tokens"]; exists {
		t.Fatalf("expected max_completion_tokens removed, got %#v", seenBody["max_completion_tokens"])
	}

	// 3. 长提示词 (27183 字符) + 中等偏大 max_tokens=16384 -> 总和超限，清除 max_tokens
	send(`{"model":"qwen3.8-27b","messages":[{"role":"user","content":"` + longPrompt + `"}],"max_tokens":16384}`)
	if _, exists := seenBody["max_tokens"]; exists {
		t.Fatalf("expected max_tokens removed for long prompt overflow, got %#v", seenBody["max_tokens"])
	}

	// 4. 短提示词 + 合理 max_tokens=2048 -> 完整保留，无调整标记
	rec4 := send(`{"model":"qwen3.8-27b","messages":[{"role":"user","content":"你好"}],"max_tokens":2048}`)
	if rec4.Header().Get("X-Gateway-Compat") != "" || seenBody["max_tokens"] != float64(2048) {
		t.Fatalf("expected max_tokens=2048 preserved, header=%q got=%#v", rec4.Header().Get("X-Gateway-Compat"), seenBody["max_tokens"])
	}

	// 5. max_tokens=0 -> 移除（防止 vLLM 报 >= 1 错误）
	send(`{"model":"qwen3.8-27b","messages":[{"role":"user","content":"你好"}],"max_tokens":0}`)
	if _, exists := seenBody["max_tokens"]; exists {
		t.Fatalf("expected max_tokens=0 removed, got %#v", seenBody["max_tokens"])
	}

	// 6. 非流式请求带 stream_options -> 剥离；流式请求带 stream_options -> 保留
	send(`{"model":"qwen3.8-27b","messages":[{"role":"user","content":"你好"}],"stream":false,"stream_options":{"include_usage":true}}`)
	if _, exists := seenBody["stream_options"]; exists {
		t.Fatalf("expected stream_options stripped when stream=false, got %#v", seenBody["stream_options"])
	}
	send(`{"model":"qwen3.8-27b","messages":[{"role":"user","content":"你好"}],"stream":true,"stream_options":{"include_usage":true}}`)
	if _, exists := seenBody["stream_options"]; !exists {
		t.Fatal("expected stream_options preserved when stream=true")
	}

	// 7. 多模态超长 base64 图片 + max_tokens=4096 -> 按固定图像 token 估算，不误删
	fakeImg := "data:image/png;base64," + strings.Repeat("A", 120000)
	rec7 := send(`{"model":"qwen3.8-27b","messages":[{"role":"user","content":[{"type":"text","text":"看图"},{"type":"image_url","image_url":{"url":"` + fakeImg + `"}}]}],"max_tokens":4096}`)
	if rec7.Header().Get("X-Gateway-Compat") != "" || seenBody["max_tokens"] != float64(4096) {
		t.Fatalf("expected image base64 excluded from text estimate, header=%q max_tokens=%#v", rec7.Header().Get("X-Gateway-Compat"), seenBody["max_tokens"])
	}

	// 8. 附带超大 MCP tools 定义 + max_tokens=16384 -> 计入 tools 长度并清除 max_tokens
	bigToolDesc := strings.Repeat("tool_schema_desc_", 2400)
	send(`{"model":"qwen3.8-27b","messages":[{"role":"user","content":"你好"}],"tools":[{"type":"function","function":{"name":"f","description":"` + bigToolDesc + `"}}],"max_tokens":16384}`)
	if _, exists := seenBody["max_tokens"]; exists {
		t.Fatalf("expected max_tokens removed when tools + max_tokens exceed window, got %#v", seenBody["max_tokens"])
	}

	// 9. 重复 /v1 前缀 (/v1/llm/v1/chat/completions) 同样生效
	reqDup := httptest.NewRequest(http.MethodPost, "/v1/llm/v1/chat/completions", strings.NewReader(`{"model":"qwen3.8-27b","messages":[{"role":"user","content":"你好"}],"max_tokens":32768}`))
	reqDup.Header.Set("Content-Type", "application/json")
	reqDup.Header.Set("X-API-Key", apiKey)
	recDup := httptest.NewRecorder()
	gw.ServeHTTP(recDup, reqDup)
	if recDup.Code != http.StatusOK || seenBody["max_tokens"] != nil {
		t.Fatalf("expected /v1/llm/v1/chat/completions compat, code=%d max_tokens=%#v", recDup.Code, seenBody["max_tokens"])
	}
}

func TestLLMGatewayDynamic131KContextWindow(t *testing.T) {
	var seenBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.8-27b","max_model_len":131072}]}`))
			return
		}
		raw, _ := io.ReadAll(r.Body)
		seenBody = nil
		_ = json.Unmarshal(raw, &seenBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","choices":[{"message":{"content":"OK"}}]}`))
	}))
	defer upstream.Close()

	store, err := keys.NewStore(t.TempDir(), "WebUIPass2026!")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	gw, err := NewModelGateway(ModelRouteConfig{
		Target: keys.TargetLLM, DisplayName: "Qwen3.8-27B", Prefix: "/v1/llm",
		UpstreamBase: upstream.URL, RespTimeout: 10 * time.Second, MaxBodyBytes: 8 << 20,
	}, store)
	if err != nil {
		t.Fatalf("NewModelGateway: %v", err)
	}
	apiKey := store.Get(keys.TargetLLM)

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/llm/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+apiKey)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		return rec
	}

	// 131K 模式下，32768 输出上限合理，应保留
	recKeep := post(`{"model":"qwen3.8-27b","messages":[{"role":"user","content":"你好"}],"max_tokens":32768}`)
	if recKeep.Code != http.StatusOK || seenBody["max_tokens"] != float64(32768) {
		t.Fatalf("expected 32768 kept under 131072 window, code=%d got=%#v", recKeep.Code, seenBody["max_tokens"])
	}
	// 131K 模式下，131072 填满窗口应被移除
	recDrop := post(`{"model":"qwen3.8-27b","messages":[{"role":"user","content":"你好"}],"max_tokens":131072}`)
	if recDrop.Code != http.StatusOK || seenBody["max_tokens"] != nil {
		t.Fatalf("expected 131072 removed under 131072 window, code=%d got=%#v", recDrop.Code, seenBody["max_tokens"])
	}
}
