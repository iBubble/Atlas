package voiceclone

import (
	"bytes"
	"context"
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

const maxClonedSongBytes = 256 << 20

// VoiceProfile represents one learned singer voiceprint stored by the voiceclone sidecar.
type VoiceProfile struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	CreatedAt        string  `json:"created_at"`
	DurationS        float64 `json:"duration_s"`
	F0MedianHz       float64 `json:"f0_median_hz"`
	F0MinHz          float64 `json:"f0_min_hz"`
	F0MaxHz          float64 `json:"f0_max_hz"`
	PitchLabel       string  `json:"pitch_label"`
	EmbeddingDim     int     `json:"embedding_dim"`
	SeparatedBacking bool    `json:"separated_backing"`
	SourceFilename   string  `json:"source_filename"`
	ElapsedMS        int64   `json:"elapsed_ms,omitempty"`
}

// ConvertSongResult holds the cloned singing audio and alignment metadata.
type ConvertSongResult struct {
	AudioBytes []byte
	VoiceID    string
	VoiceName  string
	PitchShift int
	DurationS  float64
	ElapsedMS  int64
	TTSVoice   string
}

// ProgressInfo describes the live synthesis progress and remaining ETA reported by /v1/progress.
type ProgressInfo struct {
	Active      bool   `json:"active"`
	Stage       string `json:"stage"`
	StageLabel  string `json:"stage_label"`
	Detail      string `json:"detail"`
	Progress    int    `json:"progress"`
	ETASeconds  int    `json:"eta_seconds"`
	Chunk       int    `json:"chunk"`
	TotalChunks int    `json:"total_chunks"`
}

// Client communicates with the local 192-core CPU voiceclone HTTP microservice (:29110).
type Client struct {
	baseURL string
	client  *http.Client
}

// NewClient constructs a voiceclone HTTP client. Zero or negative timeout disables the client deadline.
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

func parseErrMsg(raw []byte, code int) string {
	var body struct {
		Detail string `json:"detail"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(raw, &body) == nil {
		if t := strings.TrimSpace(body.Detail); t != "" {
			return t
		}
		if t := strings.TrimSpace(body.Error); t != "" {
			return t
		}
	}
	return fmt.Sprintf("HTTP %d", code)
}

func (c *Client) requireReady() error {
	if c == nil || c.baseURL == "" {
		return fmt.Errorf("未配置 AI 声纹克隆服务地址")
	}
	return nil
}

// ListVoices queries all learned singer profiles from /v1/voices.
func (c *Client) ListVoices(ctx context.Context) ([]VoiceProfile, error) {
	if err := c.requireReady(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/voices", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接声纹克隆服务: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("读取声纹库失败: %s", parseErrMsg(raw, resp.StatusCode))
	}
	var out struct {
		Voices []VoiceProfile `json:"voices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Voices, nil
}

// GetProgress queries /v1/progress with a short timeout to observe live voice cloning ETA.
func (c *Client) GetProgress(ctx context.Context) (ProgressInfo, error) {
	if err := c.requireReady(); err != nil {
		return ProgressInfo{}, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.baseURL+"/v1/progress", nil)
	if err != nil {
		return ProgressInfo{}, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return ProgressInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ProgressInfo{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var info ProgressInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
		return ProgressInfo{}, err
	}
	return info, nil
}

// LearnVoice uploads a reference vocal recording to /v1/voices/learn and returns the learned profile.
func (c *Client) LearnVoice(ctx context.Context, audioBytes []byte, filename, name string) (VoiceProfile, error) {
	if err := c.requireReady(); err != nil {
		return VoiceProfile{}, err
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fp, err := mw.CreateFormFile("audio", filename)
	if err != nil {
		return VoiceProfile{}, err
	}
	if _, err := fp.Write(audioBytes); err != nil {
		return VoiceProfile{}, err
	}
	_ = mw.WriteField("name", strings.TrimSpace(name))
	if err := mw.Close(); err != nil {
		return VoiceProfile{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/voices/learn", &buf)
	if err != nil {
		return VoiceProfile{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.client.Do(req)
	if err != nil {
		return VoiceProfile{}, fmt.Errorf("无法连接声纹克隆服务: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return VoiceProfile{}, fmt.Errorf("AI 声纹学习失败: %s", parseErrMsg(raw, resp.StatusCode))
	}
	var out struct {
		Voice VoiceProfile `json:"voice"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return VoiceProfile{}, err
	}
	return out.Voice, nil
}

// DeleteVoice deletes one voiceprint profile on /v1/voices/{id}.
func (c *Client) DeleteVoice(ctx context.Context, voiceID string) error {
	if err := c.requireReady(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL+"/v1/voices/"+url.PathEscape(voiceID), nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("无法连接声纹克隆服务: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return fmt.Errorf("%s", parseErrMsg(raw, resp.StatusCode))
	}
	return nil
}

// FetchSample downloads the cleaned reference vocal WAV bytes from /v1/voices/{id}/sample.
func (c *Client) FetchSample(ctx context.Context, voiceID string) ([]byte, error) {
	if err := c.requireReady(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/voices/"+url.PathEscape(voiceID)+"/sample", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接声纹克隆服务: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", parseErrMsg(raw, resp.StatusCode))
	}
	return raw, nil
}

// ConvertSong replaces the lead singing voice of generated music with the target cloned voiceprint.
func (c *Client) ConvertSong(ctx context.Context, songBytes []byte, songName, voiceID, outFmt string, autoPitch bool, steps int) (ConvertSongResult, error) {
	return c.ConvertSongWithOpts(ctx, songBytes, songName, voiceID, outFmt, autoPitch, steps, true)
}

// ConvertSongWithOpts replaces the voice of an uploaded song/audio with optional Demucs BGM separation.
func (c *Client) ConvertSongWithOpts(ctx context.Context, songBytes []byte, songName, voiceID, outFmt string, autoPitch bool, steps int, separateBGM bool) (ConvertSongResult, error) {
	if err := c.requireReady(); err != nil {
		return ConvertSongResult{}, err
	}
	if len(songBytes) == 0 || strings.TrimSpace(voiceID) == "" {
		return ConvertSongResult{}, fmt.Errorf("缺少源音频或目标声纹 ID")
	}
	if steps < 8 || steps > 30 {
		steps = 16
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	sp, err := mw.CreateFormFile("song", songName)
	if err != nil {
		return ConvertSongResult{}, err
	}
	if _, err := sp.Write(songBytes); err != nil {
		return ConvertSongResult{}, err
	}
	_ = mw.WriteField("voice_id", strings.TrimSpace(voiceID))
	_ = mw.WriteField("output_format", outFmt)
	_ = mw.WriteField("auto_pitch", strconv.FormatBool(autoPitch))
	_ = mw.WriteField("diffusion_steps", strconv.Itoa(steps))
	_ = mw.WriteField("separate_bgm", strconv.FormatBool(separateBGM))
	if err := mw.Close(); err != nil {
		return ConvertSongResult{}, err
	}
	return c.postAndParseAudioResult(ctx, "/v1/voices/convert", &buf, mw.FormDataContentType(), voiceID, "声音克隆合成失败")
}

// TTSClone synthesizes text to speech and clones it into the target voiceprint.
func (c *Client) TTSClone(ctx context.Context, text, voiceID, ttsVoice, ttsRate, outFmt string, autoPitch bool, steps int) (ConvertSongResult, error) {
	if err := c.requireReady(); err != nil {
		return ConvertSongResult{}, err
	}
	if strings.TrimSpace(text) == "" || strings.TrimSpace(voiceID) == "" {
		return ConvertSongResult{}, fmt.Errorf("缺少输入文本或目标声纹 ID")
	}
	if steps < 8 || steps > 30 {
		steps = 12
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("text", strings.TrimSpace(text))
	_ = mw.WriteField("voice_id", strings.TrimSpace(voiceID))
	if strings.TrimSpace(ttsVoice) != "" {
		_ = mw.WriteField("tts_voice", strings.TrimSpace(ttsVoice))
	}
	if strings.TrimSpace(ttsRate) != "" {
		_ = mw.WriteField("tts_rate", strings.TrimSpace(ttsRate))
	}
	_ = mw.WriteField("output_format", outFmt)
	_ = mw.WriteField("auto_pitch", strconv.FormatBool(autoPitch))
	_ = mw.WriteField("diffusion_steps", strconv.Itoa(steps))
	if err := mw.Close(); err != nil {
		return ConvertSongResult{}, err
	}
	return c.postAndParseAudioResult(ctx, "/v1/voices/tts-clone", &buf, mw.FormDataContentType(), voiceID, "文字转声音克隆失败")
}

func (c *Client) postAndParseAudioResult(ctx context.Context, route string, body io.Reader, contentType, voiceID, errPrefix string) (ConvertSongResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+route, body)
	if err != nil {
		return ConvertSongResult{}, err
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := c.client.Do(req)
	if err != nil {
		return ConvertSongResult{}, fmt.Errorf("无法连接声纹克隆服务: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxClonedSongBytes))
	if err != nil {
		return ConvertSongResult{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return ConvertSongResult{}, fmt.Errorf("%s: %s", errPrefix, parseErrMsg(raw, resp.StatusCode))
	}
	pitchShift, _ := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-VoiceClone-Pitch-Shift")))
	durS, _ := strconv.ParseFloat(strings.TrimSpace(resp.Header.Get("X-VoiceClone-Duration")), 64)
	elapsedMS, _ := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("X-VoiceClone-Elapsed-Ms")), 10, 64)
	return ConvertSongResult{
		AudioBytes: raw,
		VoiceID:    voiceID,
		VoiceName:  strings.TrimSpace(resp.Header.Get("X-VoiceClone-Voice-Name")),
		PitchShift: pitchShift,
		DurationS:  durS,
		ElapsedMS:  elapsedMS,
		TTSVoice:   strings.TrimSpace(resp.Header.Get("X-VoiceClone-TTS-Voice")),
	}, nil
}

// SeparateVocals extracts clean 16kHz mono singing vocals from a mixed song via Demucs.
func (c *Client) SeparateVocals(ctx context.Context, songBytes []byte, songName string) ([]byte, error) {
	if err := c.requireReady(); err != nil {
		return nil, err
	}
	if len(songBytes) == 0 {
		return nil, fmt.Errorf("缺少源音频内容")
	}
	if strings.TrimSpace(songName) == "" {
		songName = "song.flac"
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	sp, err := mw.CreateFormFile("song", songName)
	if err != nil {
		return nil, err
	}
	if _, err := sp.Write(songBytes); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/voices/separate-vocals", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接声纹克隆服务: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxClonedSongBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("人声分离失败: %s", parseErrMsg(raw, resp.StatusCode))
	}
	return raw, nil
}
