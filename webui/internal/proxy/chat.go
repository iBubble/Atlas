package proxy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"srvor-webui/internal/subtitle"
)

// ChatProxy forwards OpenAI-compatible chat & multimodal requests to Qwen3.8-27B.
type ChatProxy struct {
	baseURL  string
	maxBytes int64
	client   *http.Client
	subtitle *subtitle.Client
	inflight atomic.Int64
}

// Inflight 返回当前正在执行中的对话请求数（含流式 SSE 会话）。
func (p *ChatProxy) Inflight() int64 {
	if p == nil {
		return 0
	}
	return p.inflight.Load()
}

// SetSubtitleClient attaches the shared CPU sidecar client for audio/video understanding.
func (p *ChatProxy) SetSubtitleClient(c *subtitle.Client) {
	p.subtitle = c
}

// NewChatProxy initializes a streaming-capable chat proxy without global response timeout.
func NewChatProxy(baseURL string, maxBytes int64) *ChatProxy {
	return &ChatProxy{
		baseURL:  strings.TrimRight(baseURL, "/"),
		maxBytes: maxBytes,
		client: &http.Client{
			Transport: &http.Transport{
				ResponseHeaderTimeout: 120 * time.Second,
				IdleConnTimeout:       90 * time.Second,
			},
		},
	}
}

// HandleChat proxies POST /api/chat/completions to upstream /v1/chat/completions with SSE streaming.
func (p *ChatProxy) HandleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, p.maxBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "读取请求体失败"})
		return
	}
	if int64(len(bodyBytes)) > p.maxBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"error": fmt.Sprintf("请求内容超过上限 (%d MB)", p.maxBytes>>20),
		})
		return
	}

	var payload map[string]any
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "无效的 JSON 请求体"})
		return
	}
	if m, _ := payload["model"].(string); strings.TrimSpace(m) == "" {
		payload["model"] = "qwen3.8-27b"
	}
	streamReq, _ := payload["stream"].(bool)
	encoded, _ := json.Marshal(payload)

	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, p.baseURL+"/v1/chat/completions", bytes.NewReader(encoded))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "构造上游请求失败"})
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	if streamReq {
		upReq.Header.Set("Accept", "text/event-stream")
	}

	p.inflight.Add(1)
	defer p.inflight.Add(-1)

	resp, err := p.client.Do(upReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": "无法连接 Qwen3.8-27B 服务（可能正在启动或离线）: " + err.Error(),
		})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		writeJSON(w, resp.StatusCode, map[string]any{"error": readUpstreamError(resp.Body, resp.StatusCode)})
		return
	}

	if !streamReq {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, resp.Body)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	flusher, canFlush := w.(http.Flusher)
	reader := bufio.NewReaderSize(resp.Body, 4096)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			if _, wErr := w.Write(line); wErr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if readErr != nil {
			return
		}
	}
}

// HandleParseMedia streams audio/video uploads to the CPU sidecar for ASR transcription and keyframe extraction.
func (p *ChatProxy) HandleParseMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	if p.subtitle == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "未配置 CPU 音视频解析边车服务"})
		return
	}
	limitBytes := p.maxBytes + (2 << 20)
	if r.ContentLength > limitBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"error": fmt.Sprintf("上传媒体超过上限 (%d MB)", p.maxBytes>>20),
		})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, limitBytes)

	statusCode, raw, err := p.subtitle.UnderstandMedia(r.Context(), r.Header.Get("Content-Type"), r.ContentLength, r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
				"error": fmt.Sprintf("上传媒体超过上限 (%d MB)", p.maxBytes>>20),
			})
			return
		}
		if statusCode == http.StatusBadRequest {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}

	if statusCode != http.StatusOK {
		detail := subtitle.ExtractErrorDetail(raw)
		if detail == "" {
			detail = fmt.Sprintf("音视频解析失败 (HTTP %d)", statusCode)
		}
		writeJSON(w, statusCode, map[string]any{"error": detail})
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}
