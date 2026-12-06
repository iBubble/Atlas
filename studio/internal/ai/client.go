package ai

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Client 封装对本地 Qwen3.8-27B、Z-Image-Turbo、Qwen-Image-Edit-2511 与 MiniMax-H3 服务的调用。
type Client struct {
	LLMBaseURL      string
	ZImageBaseURL   string
	QwenEditBaseURL string
	VideoBaseURL    string
	TurboFL2VPath   string
	HTTPClient      *http.Client
}

// NewClient 初始化 AI 上游服务客户端；timeout<=0 时不限单次请求总超时（仅限制 TCP 建连超时为 10s）。
func NewClient(llmURL, zImageURL, qwenEditURL, videoURL, turboFL2VPath string, timeout time.Duration) *Client {
	if timeout < 0 {
		timeout = 0
	}
	return &Client{
		LLMBaseURL:      strings.TrimRight(llmURL, "/"),
		ZImageBaseURL:   strings.TrimRight(zImageURL, "/"),
		QwenEditBaseURL: strings.TrimRight(qwenEditURL, "/"),
		VideoBaseURL:    strings.TrimRight(videoURL, "/"),
		TurboFL2VPath:   turboFL2VPath,
		HTTPClient: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				DialContext:     (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				MaxIdleConns:    32,
				IdleConnTimeout: 90 * time.Second,
			},
		},
	}
}

func readUpstreamError(body io.Reader, statusCode int) string {
	raw, _ := io.ReadAll(io.LimitReader(body, 64*1024))
	trimmed := strings.TrimSpace(string(raw))
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) == nil {
		if msg, ok := parsed["detail"].(string); ok && msg != "" {
			return fmt.Sprintf("上游服务异常 (HTTP %d): %s", statusCode, msg)
		}
		if errObj, ok := parsed["error"].(map[string]any); ok {
			if msg, ok := errObj["message"].(string); ok && msg != "" {
				return fmt.Sprintf("上游服务异常 (HTTP %d): %s", statusCode, msg)
			}
		}
		if msg, ok := parsed["error"].(string); ok && msg != "" {
			return fmt.Sprintf("上游服务异常 (HTTP %d): %s", statusCode, msg)
		}
	}
	if trimmed != "" {
		if len(trimmed) > 300 {
			trimmed = trimmed[:300] + "..."
		}
		return fmt.Sprintf("上游服务异常 (HTTP %d): %s", statusCode, trimmed)
	}
	return fmt.Sprintf("上游服务返回错误状态码 HTTP %d", statusCode)
}

var thinkTagRe = regexp.MustCompile(`(?is)<think>.*?</think>`)

// ExtractJSON 容错剥离推理模型 <think>...</think> 标签与 Markdown 代码块并提取纯 JSON 对象。
func ExtractJSON(raw string) (string, error) {
	cleaned := thinkTagRe.ReplaceAllString(raw, "")
	if idx := strings.Index(strings.ToLower(cleaned), "<think>"); idx >= 0 {
		// 若存在未闭合的 <think> 标签，尝试剥离到首个 '{' 之前
		if brace := strings.Index(cleaned[idx:], "{"); brace >= 0 {
			cleaned = cleaned[:idx] + cleaned[idx+brace:]
		}
	}
	cleaned = strings.TrimSpace(cleaned)
	cleaned = strings.TrimPrefix(cleaned, "```json")
	cleaned = strings.TrimPrefix(cleaned, "```JSON")
	cleaned = strings.TrimPrefix(cleaned, "```")
	cleaned = strings.TrimSuffix(cleaned, "```")
	cleaned = strings.TrimSpace(cleaned)

	start := strings.Index(cleaned, "{")
	end := strings.LastIndex(cleaned, "}")
	if start < 0 || end <= start {
		return "", fmt.Errorf("模型输出中未找到有效 JSON 对象")
	}
	candidate := cleaned[start : end+1]
	if !json.Valid([]byte(candidate)) {
		return "", fmt.Errorf("提取到的 JSON 格式不合法")
	}
	return candidate, nil
}
