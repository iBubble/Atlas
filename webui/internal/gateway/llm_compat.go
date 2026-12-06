package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	defaultLLMContextWindow = 32768
	contextWindowCacheTTL   = 60 * time.Second
	imageTokenEstimate      = 1600
)

type contextWindowCache struct {
	mu        sync.Mutex
	fetchedAt time.Time
	windows   map[string]int
	fallback  int
	client    *http.Client
}

func newContextWindowCache() *contextWindowCache {
	return &contextWindowCache{
		windows: make(map[string]int),
		client:  &http.Client{Timeout: 1200 * time.Millisecond},
	}
}

func (g *ModelGateway) normalizeLLMChatRequest(r *http.Request) bool {
	if r.Body == nil {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if ct != "" && !strings.Contains(ct, "json") {
		return false
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return false
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return false
	}

	changed := stripInvalidStreamOptions(payload)
	if adjustOverlongTokenLimits(r.Context(), g, payload) {
		changed = true
	}

	if changed {
		if encoded, err := json.Marshal(payload); err == nil {
			r.Body = io.NopCloser(bytes.NewReader(encoded))
			r.ContentLength = int64(len(encoded))
			r.Header.Del("Content-Length")
			return true
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return false
}

func stripInvalidStreamOptions(payload map[string]any) bool {
	streamOn, _ := payload["stream"].(bool)
	if streamOn {
		return false
	}
	if v, exists := payload["stream_options"]; exists && v != nil {
		delete(payload, "stream_options")
		return true
	}
	return false
}

func adjustOverlongTokenLimits(ctx context.Context, g *ModelGateway, payload map[string]any) bool {
	limitKeys := [2]string{"max_tokens", "max_completion_tokens"}
	var positiveKeys []string
	changed := false
	for _, key := range limitKeys {
		rawVal, exists := payload[key]
		if !exists || rawVal == nil {
			continue
		}
		num, ok := rawVal.(float64)
		if !ok {
			continue
		}
		if num <= 0 {
			delete(payload, key)
			changed = true
			continue
		}
		positiveKeys = append(positiveKeys, key)
	}
	if len(positiveKeys) == 0 {
		return changed
	}

	modelID, _ := payload["model"].(string)
	ctxWindow := g.resolveLLMContextWindow(ctx, strings.TrimSpace(modelID))
	safetyMargin := ctxWindow / 32
	if safetyMargin < 256 {
		safetyMargin = 256
	} else if safetyMargin > 1024 {
		safetyMargin = 1024
	}
	estInput := estimateChatInputTokens(payload)

	for _, key := range positiveKeys {
		val := payload[key].(float64)
		if val >= float64(ctxWindow) || float64(estInput)+val > float64(ctxWindow-safetyMargin) {
			delete(payload, key)
			changed = true
		}
	}
	return changed
}

func (g *ModelGateway) resolveLLMContextWindow(ctx context.Context, modelID string) int {
	if g.llmCtx == nil || g.upstream == nil {
		return defaultLLMContextWindow
	}
	c := g.llmCtx
	c.mu.Lock()
	fresh := !c.fetchedAt.IsZero() && time.Since(c.fetchedAt) < contextWindowCacheTTL
	win := c.pickWindowLocked(modelID)
	c.mu.Unlock()
	if fresh {
		return win
	}

	probeCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, strings.TrimRight(g.upstream.String(), "/")+"/v1/models", nil)
	windows := make(map[string]int)
	fallback := 0
	if err == nil {
		if resp, doErr := c.client.Do(req); doErr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var parsed struct {
					Data []struct {
						ID          string `json:"id"`
						MaxModelLen int    `json:"max_model_len"`
					} `json:"data"`
				}
				if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&parsed) == nil {
					for _, item := range parsed.Data {
						if item.MaxModelLen > 0 {
							windows[item.ID] = item.MaxModelLen
							if fallback == 0 {
								fallback = item.MaxModelLen
							}
						}
					}
				}
			}
		}
	}

	c.mu.Lock()
	c.fetchedAt = time.Now()
	if len(windows) > 0 {
		c.windows = windows
		c.fallback = fallback
	}
	win = c.pickWindowLocked(modelID)
	c.mu.Unlock()
	return win
}

func (c *contextWindowCache) pickWindowLocked(modelID string) int {
	if modelID != "" {
		if w := c.windows[modelID]; w > 0 {
			return w
		}
	}
	if c.fallback > 0 {
		return c.fallback
	}
	return defaultLLMContextWindow
}

func estimateChatInputTokens(payload map[string]any) int {
	total := 64
	if msgs, ok := payload["messages"].([]any); ok {
		for _, item := range msgs {
			msg, ok := item.(map[string]any)
			if !ok {
				continue
			}
			total += 8
			if role, ok := msg["role"].(string); ok {
				total += estimateTextTokens(role)
			}
			total += estimateContentValue(msg["content"])
			if tc := msg["tool_calls"]; tc != nil {
				if b, err := json.Marshal(tc); err == nil {
					total += estimateTextTokens(string(b))
				}
			}
			if fc := msg["function_call"]; fc != nil {
				if b, err := json.Marshal(fc); err == nil {
					total += estimateTextTokens(string(b))
				}
			}
		}
	}
	if promptVal := payload["prompt"]; promptVal != nil {
		total += estimateContentValue(promptVal)
	}
	for _, schemaKey := range [2]string{"tools", "functions"} {
		if v := payload[schemaKey]; v != nil {
			if b, err := json.Marshal(v); err == nil {
				total += estimateTextTokens(string(b))
			}
		}
	}
	return total
}

func estimateContentValue(val any) int {
	switch v := val.(type) {
	case string:
		return estimateTextTokens(v)
	case []any:
		sum := 0
		for _, elem := range v {
			switch p := elem.(type) {
			case string:
				sum += estimateTextTokens(p)
			case map[string]any:
				typ, _ := p["type"].(string)
				if typ == "image_url" || typ == "input_audio" || typ == "video_url" ||
					p["image_url"] != nil || p["input_audio"] != nil || p["video_url"] != nil {
					sum += imageTokenEstimate
					continue
				}
				if txt, ok := p["text"].(string); ok {
					sum += estimateTextTokens(txt)
				}
			}
		}
		return sum
	default:
		return 0
	}
}

func estimateTextTokens(s string) int {
	if s == "" {
		return 0
	}
	score := 0
	for _, r := range s {
		switch {
		case r > 0x7f:
			score += 100
		case unicode.IsDigit(r) || unicode.IsPunct(r) || unicode.IsSymbol(r):
			score += 65
		default:
			score += 40
		}
	}
	return (score + 99) / 100
}
