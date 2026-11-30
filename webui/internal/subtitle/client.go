package subtitle

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxSubtitleVideoBytes = 512 << 20

// BurnResult describes the outcome of a CPU hard-subtitle burn request.
type BurnResult struct {
	Status      string   `json:"status"`
	Langs       []string `json:"langs,omitempty"`
	CueCount    int      `json:"cue_count,omitempty"`
	ElapsedMS   int64    `json:"elapsed_ms,omitempty"`
	PreviewText string   `json:"preview_text,omitempty"`
	Message     string   `json:"message,omitempty"`
	VideoBytes  []byte   `json:"-"`
}

// Client communicates with the local CPU hard-subtitle sidecar service.
type Client struct {
	baseURL string
	client  *http.Client
}

// NewClient constructs a subtitle sidecar Client with the given timeout.
func NewClient(baseURL string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  &http.Client{Timeout: timeout},
	}
}

// NormalizeLangs returns deduplicated subtitle language codes ordered as ["zh", "en"].
func NormalizeLangs(zh, en bool, raw string) []string {
	hasZh := zh
	hasEn := en
	for _, part := range strings.Split(raw, ",") {
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "zh", "zh-cn", "cn":
			hasZh = true
		case "en", "en-us":
			hasEn = true
		}
	}
	out := make([]string, 0, 2)
	if hasZh {
		out = append(out, "zh")
	}
	if hasEn {
		out = append(out, "en")
	}
	return out
}

// Burn uploads an MP4 to /v1/subtitles/burn and returns either burned MP4 bytes or a no_speech notice.
func (c *Client) Burn(ctx context.Context, mp4 []byte, langs []string, prompt string) (BurnResult, error) {
	if c == nil || c.baseURL == "" {
		return BurnResult{}, fmt.Errorf("未配置字幕服务地址")
	}
	if len(mp4) == 0 {
		return BurnResult{}, fmt.Errorf("视频内容为空")
	}
	if len(langs) == 0 {
		return BurnResult{}, fmt.Errorf("未选择字幕语言")
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return BurnResult{}, ctx.Err()
			case <-time.After(1 * time.Second):
			}
		}
		res, retryable, err := c.burnOnce(ctx, mp4, langs, prompt)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !retryable || ctx.Err() != nil {
			break
		}
	}
	return BurnResult{}, lastErr
}

func (c *Client) burnOnce(ctx context.Context, mp4 []byte, langs []string, prompt string) (BurnResult, bool, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("video", "input.mp4")
	if err != nil {
		return BurnResult{}, false, err
	}
	if _, err := part.Write(mp4); err != nil {
		return BurnResult{}, false, err
	}
	_ = mw.WriteField("langs", strings.Join(langs, ","))
	if strings.TrimSpace(prompt) != "" {
		_ = mw.WriteField("prompt", strings.TrimSpace(prompt))
	}
	if err := mw.Close(); err != nil {
		return BurnResult{}, false, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/subtitles/burn", &body)
	if err != nil {
		return BurnResult{}, false, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := c.client.Do(req)
	if err != nil {
		return BurnResult{}, true, fmt.Errorf("无法连接 CPU 字幕服务: %w", err)
	}
	defer resp.Body.Close()

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		msg := extractErrorDetail(rawErr)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return BurnResult{}, resp.StatusCode >= 502, fmt.Errorf("字幕服务异常: %s", msg)
	}

	if strings.Contains(ct, "application/json") {
		var payload struct {
			Status    string `json:"status"`
			Message   string `json:"message"`
			ElapsedMS int64  `json:"elapsed_ms"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
			return BurnResult{}, false, fmt.Errorf("解析字幕服务响应失败: %w", err)
		}
		return BurnResult{
			Status:    strings.TrimSpace(payload.Status),
			Message:   strings.TrimSpace(payload.Message),
			ElapsedMS: payload.ElapsedMS,
		}, false, nil
	}

	burnedBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxSubtitleVideoBytes))
	if err != nil {
		return BurnResult{}, false, fmt.Errorf("读取硬字幕视频流失败: %w", err)
	}
	if len(burnedBytes) == 0 {
		return BurnResult{}, false, fmt.Errorf("字幕服务返回空视频流")
	}

	cueCount, _ := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-Subtitle-Count")))
	elapsedMS, _ := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("X-Subtitle-Elapsed-Ms")), 10, 64)
	respLangs := NormalizeLangs(false, false, resp.Header.Get("X-Subtitle-Langs"))
	if len(respLangs) == 0 {
		respLangs = append([]string(nil), langs...)
	}
	preview := ""
	if b64 := strings.TrimSpace(resp.Header.Get("X-Subtitle-Preview-B64")); b64 != "" {
		if decoded, err := base64.StdEncoding.DecodeString(b64); err == nil {
			preview = string(decoded)
		}
	}

	return BurnResult{
		Status:      "burned",
		Langs:       respLangs,
		CueCount:    cueCount,
		ElapsedMS:   elapsedMS,
		PreviewText: preview,
		VideoBytes:  burnedBytes,
	}, false, nil
}

func extractErrorDetail(raw []byte) string {
	var body struct {
		Detail string `json:"detail"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(raw, &body) == nil {
		if strings.TrimSpace(body.Detail) != "" {
			return strings.TrimSpace(body.Detail)
		}
		if strings.TrimSpace(body.Error) != "" {
			return strings.TrimSpace(body.Error)
		}
	}
	return strings.TrimSpace(string(raw))
}
