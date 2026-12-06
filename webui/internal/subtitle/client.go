package subtitle

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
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

// NewClient constructs a subtitle sidecar Client with the given timeout (<=0 means unlimited).
func NewClient(baseURL string, timeout time.Duration) *Client {
	if timeout < 0 {
		timeout = 0
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				DialContext:     (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				MaxIdleConns:    16,
				IdleConnTimeout: 90 * time.Second,
			},
		},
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

// MediaUnderstandMaxResponseBytes caps JSON response size from /v1/media/understand.
const MediaUnderstandMaxResponseBytes = 32 << 20

// WhiteModelMaxResponseBytes caps JSON response size from /v1/whitemodel/generate.
const WhiteModelMaxResponseBytes = 128 << 20

// WhiteModelOptions configures CPU 3D clay render generation for a source video.
type WhiteModelOptions struct {
	Mode      string
	Duration  float64
	KeepAudio bool
	Stride    int
}

// WhiteModelResult contains the normalized clay MP4 video and keyframe previews.
type WhiteModelResult struct {
	VideoBytes    []byte
	FirstFramePNG []byte
	ClayFramePNG  []byte
	Width         int
	Height        int
	FPS           int
	FrameCount    int
	Duration      float64
	HasAudio      bool
	EffectiveMode string
	FallbackNote  string
	ElapsedMS     int64
}

// GenerateWhiteModel uploads a source video to /v1/whitemodel/generate and decodes its MP4 + keyframes.
func (c *Client) GenerateWhiteModel(ctx context.Context, videoBytes []byte, filename string, opts WhiteModelOptions) (WhiteModelResult, error) {
	if c == nil || c.baseURL == "" {
		return WhiteModelResult{}, fmt.Errorf("未配置 CPU 白模边车服务地址")
	}
	if len(videoBytes) == 0 {
		return WhiteModelResult{}, fmt.Errorf("原始视频内容为空")
	}
	if strings.TrimSpace(filename) == "" {
		filename = "source.mp4"
	}
	mode := strings.TrimSpace(opts.Mode)
	if mode == "" {
		mode = "subject_clay"
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("video", filename)
	if err != nil {
		return WhiteModelResult{}, err
	}
	if _, err := part.Write(videoBytes); err != nil {
		return WhiteModelResult{}, err
	}
	_ = mw.WriteField("mode", mode)
	if opts.Duration > 0 {
		_ = mw.WriteField("duration", strconv.FormatFloat(opts.Duration, 'f', 2, 64))
	}
	_ = mw.WriteField("keep_audio", strconv.FormatBool(opts.KeepAudio))
	if opts.Stride > 0 {
		_ = mw.WriteField("stride", strconv.Itoa(opts.Stride))
	}
	if err := mw.Close(); err != nil {
		return WhiteModelResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/whitemodel/generate", &body)
	if err != nil {
		return WhiteModelResult{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.client.Do(req)
	if err != nil {
		return WhiteModelResult{}, fmt.Errorf("无法连接 CPU 白模服务: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, WhiteModelMaxResponseBytes+1))
	if err != nil {
		return WhiteModelResult{}, fmt.Errorf("读取白模服务响应失败: %w", err)
	}
	if int64(len(raw)) > WhiteModelMaxResponseBytes {
		return WhiteModelResult{}, fmt.Errorf("白模视频响应超过 %d MB 上限", WhiteModelMaxResponseBytes>>20)
	}
	if resp.StatusCode != http.StatusOK {
		msg := extractErrorDetail(raw)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return WhiteModelResult{}, fmt.Errorf("白模生成失败: %s", msg)
	}

	var payload struct {
		VideoB64         string  `json:"video_b64"`
		FirstFramePNGB64 string  `json:"first_frame_png_b64"`
		ClayFramePNGB64  string  `json:"clay_frame_png_b64"`
		Width            int     `json:"width"`
		Height           int     `json:"height"`
		FPS              int     `json:"fps"`
		FrameCount       int     `json:"frame_count"`
		Duration         float64 `json:"duration"`
		HasAudio         bool    `json:"has_audio"`
		EffectiveMode    string  `json:"effective_mode"`
		FallbackNote     string  `json:"fallback_note"`
		ElapsedMS        int64   `json:"elapsed_ms"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return WhiteModelResult{}, fmt.Errorf("解析白模响应 JSON 失败: %w", err)
	}
	mp4Bytes, err := base64.StdEncoding.DecodeString(payload.VideoB64)
	if err != nil || len(mp4Bytes) == 0 {
		return WhiteModelResult{}, fmt.Errorf("白模返回的视频数据无效")
	}
	origPNG, _ := base64.StdEncoding.DecodeString(payload.FirstFramePNGB64)
	clayPNG, _ := base64.StdEncoding.DecodeString(payload.ClayFramePNGB64)
	return WhiteModelResult{
		VideoBytes:    mp4Bytes,
		FirstFramePNG: origPNG,
		ClayFramePNG:  clayPNG,
		Width:         payload.Width,
		Height:        payload.Height,
		FPS:           payload.FPS,
		FrameCount:    payload.FrameCount,
		Duration:      payload.Duration,
		HasAudio:      payload.HasAudio,
		EffectiveMode: payload.EffectiveMode,
		FallbackNote:  payload.FallbackNote,
		ElapsedMS:     payload.ElapsedMS,
	}, nil
}

// UnderstandMedia streams a multipart audio/video upload to /v1/media/understand and returns status + raw JSON.
func (c *Client) UnderstandMedia(ctx context.Context, contentType string, contentLength int64, body io.Reader) (int, []byte, error) {
	if c == nil || c.baseURL == "" {
		return 0, nil, fmt.Errorf("未配置音视频解析边车地址")
	}
	if !strings.Contains(strings.ToLower(contentType), "multipart/form-data") {
		return http.StatusBadRequest, nil, fmt.Errorf("请使用 multipart/form-data 上传音视频文件")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/media/understand", body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", contentType)
	if contentLength > 0 {
		req.ContentLength = contentLength
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("无法连接 CPU 音视频解析服务: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, MediaUnderstandMaxResponseBytes+1))
	if err != nil {
		return 0, nil, fmt.Errorf("读取音视频解析结果失败: %w", err)
	}
	if int64(len(raw)) > MediaUnderstandMaxResponseBytes {
		return http.StatusBadGateway, nil, fmt.Errorf("音视频解析响应超过上限 (%d MB)", MediaUnderstandMaxResponseBytes>>20)
	}
	return resp.StatusCode, raw, nil
}

// ExtractErrorDetail parses FastAPI {"detail":...} or {"error":...} payloads into a readable message.
func ExtractErrorDetail(raw []byte) string {
	return extractErrorDetail(raw)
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

// MTVComposeOptions configures pure-CPU FFmpeg MTV composition.
type MTVComposeOptions struct {
	DurationMode  string
	Transition    string
	BurnLyrics    bool
	Lyrics        string
	SubtitleStyle string
	LipSync       bool
	VocalsBytes   []byte
	VocalsName    string
}

// MTVComposeResult holds the composed MTV MP4 bytes and probing metadata.
type MTVComposeResult struct {
	VideoBytes       []byte
	DurationS        float64
	ClipCount        int
	TimelineSegments int
	CueCount         int
	LipSyncFrames    int
	ElapsedMS        int64
}

// ComposeMTV uploads song audio and MiniMax-H3 video clips to /v1/mtv/compose.
func (c *Client) ComposeMTV(ctx context.Context, audioBytes []byte, audioName string, clips [][]byte, opts MTVComposeOptions) (MTVComposeResult, error) {
	if c == nil || c.baseURL == "" {
		return MTVComposeResult{}, fmt.Errorf("未配置 CPU 字幕/MTV 合成服务地址")
	}
	if len(audioBytes) == 0 {
		return MTVComposeResult{}, fmt.Errorf("歌曲音频内容为空")
	}
	if len(clips) == 0 {
		return MTVComposeResult{}, fmt.Errorf("视频片段列表为空")
	}
	if strings.TrimSpace(audioName) == "" {
		audioName = "song.flac"
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	ap, err := mw.CreateFormFile("audio", audioName)
	if err != nil {
		return MTVComposeResult{}, err
	}
	if _, err := ap.Write(audioBytes); err != nil {
		return MTVComposeResult{}, err
	}
	for i, clip := range clips {
		cp, err := mw.CreateFormFile("clips", fmt.Sprintf("clip_%d.mp4", i))
		if err != nil {
			return MTVComposeResult{}, err
		}
		if _, err := cp.Write(clip); err != nil {
			return MTVComposeResult{}, err
		}
	}
	mode := strings.TrimSpace(opts.DurationMode)
	if mode == "" {
		mode = "full_song"
	}
	trans := strings.TrimSpace(opts.Transition)
	if trans == "" {
		trans = "fade_black"
	}
	_ = mw.WriteField("duration_mode", mode)
	_ = mw.WriteField("transition", trans)
	_ = mw.WriteField("burn_lyrics", strconv.FormatBool(opts.BurnLyrics))
	_ = mw.WriteField("lip_sync", strconv.FormatBool(opts.LipSync))
	if strings.TrimSpace(opts.Lyrics) != "" {
		_ = mw.WriteField("lyrics", opts.Lyrics)
	}
	if strings.TrimSpace(opts.SubtitleStyle) != "" {
		_ = mw.WriteField("subtitle_style", strings.TrimSpace(opts.SubtitleStyle))
	}
	if opts.LipSync && len(opts.VocalsBytes) > 0 {
		vName := strings.TrimSpace(opts.VocalsName)
		if vName == "" {
			vName = "vocals.wav"
		}
		vp, err := mw.CreateFormFile("vocals", vName)
		if err != nil {
			return MTVComposeResult{}, err
		}
		if _, err := vp.Write(opts.VocalsBytes); err != nil {
			return MTVComposeResult{}, err
		}
	}
	if err := mw.Close(); err != nil {
		return MTVComposeResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/mtv/compose", &body)
	if err != nil {
		return MTVComposeResult{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.client.Do(req)
	if err != nil {
		return MTVComposeResult{}, fmt.Errorf("无法连接 CPU MTV 合成服务: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSubtitleVideoBytes))
	if err != nil {
		return MTVComposeResult{}, fmt.Errorf("读取 MTV 合成视频流失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := extractErrorDetail(raw)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return MTVComposeResult{}, fmt.Errorf("MTV 合成失败: %s", msg)
	}
	if len(raw) == 0 {
		return MTVComposeResult{}, fmt.Errorf("MTV 合成服务返回空视频")
	}

	durS, _ := strconv.ParseFloat(strings.TrimSpace(resp.Header.Get("X-MTV-Duration")), 64)
	clipCnt, _ := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-MTV-Clip-Count")))
	segCnt, _ := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-MTV-Timeline-Segments")))
	cueCnt, _ := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-MTV-Cue-Count")))
	lipFrames, _ := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-MTV-LipSync-Frames")))
	elapsedMS, _ := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("X-MTV-Elapsed-Ms")), 10, 64)
	return MTVComposeResult{
		VideoBytes:       raw,
		DurationS:        durS,
		ClipCount:        clipCnt,
		TimelineSegments: segCnt,
		CueCount:         cueCnt,
		LipSyncFrames:    lipFrames,
		ElapsedMS:        elapsedMS,
	}, nil
}

// MTVExtractedSegment describes one time-bucketed lyric segment probed from audio via CPU Whisper.
type MTVExtractedSegment struct {
	Section      string  `json:"section"`
	StartS       float64 `json:"start_s"`
	EndS         float64 `json:"end_s"`
	Duration     float64 `json:"duration"`
	LyricExcerpt string  `json:"lyric_excerpt"`
}

// MTVExtractLyricsResult holds duration, ASR cues count, structured lyrics, and time buckets.
type MTVExtractLyricsResult struct {
	DurationS       float64               `json:"duration_s"`
	CueCount        int                   `json:"cue_count"`
	FormattedLyrics string                `json:"formatted_lyrics"`
	Segments        []MTVExtractedSegment `json:"segments"`
	ElapsedMS       int64                 `json:"elapsed_ms"`
}

// ExtractMTVLyrics uploads an audio file to /v1/mtv/extract-lyrics on the CPU subtitle service.
func (c *Client) ExtractMTVLyrics(ctx context.Context, audioBytes []byte, audioName string, targetClipDur float64) (MTVExtractLyricsResult, error) {
	if c == nil || c.baseURL == "" {
		return MTVExtractLyricsResult{}, fmt.Errorf("未配置 CPU 音频歌词识别服务地址")
	}
	if len(audioBytes) == 0 {
		return MTVExtractLyricsResult{}, fmt.Errorf("音频文件内容为空")
	}
	if strings.TrimSpace(audioName) == "" {
		audioName = "song.flac"
	}
	if targetClipDur < 4 || targetClipDur > 15 {
		targetClipDur = 15
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	ap, err := mw.CreateFormFile("audio", audioName)
	if err != nil {
		return MTVExtractLyricsResult{}, err
	}
	if _, err := ap.Write(audioBytes); err != nil {
		return MTVExtractLyricsResult{}, err
	}
	_ = mw.WriteField("target_clip_duration", fmt.Sprintf("%.1f", targetClipDur))
	if err := mw.Close(); err != nil {
		return MTVExtractLyricsResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/mtv/extract-lyrics", &body)
	if err != nil {
		return MTVExtractLyricsResult{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.client.Do(req)
	if err != nil {
		return MTVExtractLyricsResult{}, fmt.Errorf("无法连接 CPU 音频歌词识别服务: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return MTVExtractLyricsResult{}, fmt.Errorf("读取音频歌词识别结果失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := extractErrorDetail(raw)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return MTVExtractLyricsResult{}, fmt.Errorf("音频歌词识别失败: %s", msg)
	}
	var out MTVExtractLyricsResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return MTVExtractLyricsResult{}, fmt.Errorf("解析音频歌词识别响应失败: %w", err)
	}
	return out, nil
}

// ExtractVideoThumb requests a scaled JPEG cover frame from GET /v1/media/thumbnail on the CPU sidecar.
func (c *Client) ExtractVideoThumb(ctx context.Context, filename string, maxSide int) ([]byte, error) {
	if c == nil || c.baseURL == "" {
		return nil, fmt.Errorf("未配置视频缩略图抽取服务")
	}
	if maxSide <= 0 {
		maxSide = 480
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	endpoint := fmt.Sprintf("%s/v1/media/thumbnail?filename=%s&max_side=%d", c.baseURL, url.QueryEscape(filename), maxSide)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求视频缩略图失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("视频缩略图返回 HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("读取视频缩略图失败: %w", err)
	}
	if len(raw) < 4 || raw[0] != 0xFF || raw[1] != 0xD8 {
		return nil, fmt.Errorf("无效的视频缩略图 JPEG 数据")
	}
	return raw, nil
}

// LipSyncResult represents the CPU lip-sync outcome from POST /v1/videos/lip-sync.
type LipSyncResult struct {
	Status       string `json:"status"`
	VideoBytes   []byte `json:"-"`
	SyncedFrames int    `json:"synced_frames"`
	TotalFrames  int    `json:"total_frames"`
	ElapsedMS    int64  `json:"elapsed_ms"`
	Message      string `json:"message"`
}

// LipSyncVideo aligns lip motion in videoBytes against vocalsBytes (or the video audio track if empty).
func (c *Client) LipSyncVideo(ctx context.Context, videoBytes, vocalsBytes []byte, vocalsName string) (LipSyncResult, error) {
	if c == nil || c.baseURL == "" {
		return LipSyncResult{}, fmt.Errorf("未配置 CPU 对口型服务地址")
	}
	if len(videoBytes) == 0 {
		return LipSyncResult{}, fmt.Errorf("待处理视频内容为空")
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	vp, err := mw.CreateFormFile("video", "input.mp4")
	if err != nil {
		return LipSyncResult{}, err
	}
	if _, err := vp.Write(videoBytes); err != nil {
		return LipSyncResult{}, err
	}
	if len(vocalsBytes) > 0 {
		vName := strings.TrimSpace(vocalsName)
		if vName == "" {
			vName = "vocals.wav"
		}
		ap, err := mw.CreateFormFile("vocals", vName)
		if err != nil {
			return LipSyncResult{}, err
		}
		if _, err := ap.Write(vocalsBytes); err != nil {
			return LipSyncResult{}, err
		}
	}
	if err := mw.Close(); err != nil {
		return LipSyncResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/videos/lip-sync", &body)
	if err != nil {
		return LipSyncResult{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.client.Do(req)
	if err != nil {
		return LipSyncResult{}, fmt.Errorf("无法连接 CPU 对口型服务: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSubtitleVideoBytes))
	if err != nil {
		return LipSyncResult{}, fmt.Errorf("读取对口型响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := extractErrorDetail(raw)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return LipSyncResult{}, fmt.Errorf("CPU 对口型服务返回错误: %s", msg)
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		var res LipSyncResult
		if err := json.Unmarshal(raw, &res); err != nil {
			return LipSyncResult{}, fmt.Errorf("解析对口型状态失败: %w", err)
		}
		if res.Status == "" {
			res.Status = "no_face_or_speech"
		}
		return res, nil
	}
	if len(raw) == 0 {
		return LipSyncResult{}, fmt.Errorf("CPU 对口型服务返回空视频")
	}
	syncedFrames, _ := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-LipSync-Frames")))
	totalFrames, _ := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-LipSync-Total-Frames")))
	elapsedMS, _ := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("X-LipSync-Elapsed-Ms")), 10, 64)
	status := strings.TrimSpace(resp.Header.Get("X-LipSync-Status"))
	if status == "" {
		status = "synced"
	}
	return LipSyncResult{
		Status:       status,
		VideoBytes:   raw,
		SyncedFrames: syncedFrames,
		TotalFrames:  totalFrames,
		ElapsedMS:    elapsedMS,
	}, nil
}
