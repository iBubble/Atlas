package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/tasks"
	"srvor-webui/internal/voiceclone"
)

// MusicProxy handles YuE2-3B music planning, SheetSage2 transcription, voice cloning, and async full-song generation.
type MusicProxy struct {
	baseURL    string
	maxBytes   int64
	timeout    time.Duration
	client     *http.Client
	syncClient *http.Client
	tasks      *tasks.Manager
	store      *gallery.Store
	voiceClone *voiceclone.Client
	expander   *PromptExpander
	mtv        *MTVProxy
}

// SetPromptExpander attaches Qwen3.8 multimodal image-to-song composition capability.
func (p *MusicProxy) SetPromptExpander(e *PromptExpander) { p.expander = e }

// SetMTVProxy attaches MTVProxy so song tasks with auto_mtv automatically queue an MTV job upon completion.
func (p *MusicProxy) SetMTVProxy(m *MTVProxy) { p.mtv = m }

// NewMusicProxy creates a MusicProxy targeting the YuE2-3B + SheetSage2 backend (:29109).
func NewMusicProxy(baseURL string, maxBytes int64, timeout time.Duration, tm *tasks.Manager, store *gallery.Store) *MusicProxy {
	if timeout < 0 {
		timeout = 0
	}
	syncTimeout := timeout
	if syncTimeout > 300*time.Second {
		syncTimeout = 300 * time.Second
	}
	return &MusicProxy{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		maxBytes:   maxBytes,
		timeout:    timeout,
		client:     newUpstreamHTTPClient(timeout),
		syncClient: newUpstreamHTTPClient(syncTimeout),
		tasks:      tm,
		store:      store,
	}
}

type musicJobInput struct {
	Model          string
	Style          string
	Lyrics         string
	ABC            string
	CoT            string
	OutputFormat   string
	Seed           string
	SeedAuto       bool
	CfgScale       *float64
	Temperature    *float64
	TopP           *float64
	MaxNewTokens   *int
	VoiceID        string
	VoiceName      string
	VoiceAudio     []byte
	VoiceAudioName string
	SaveVoice        bool
	VoiceAutoPitch   bool
	VoiceSteps       int
	SourceMode       string
	SceneSummary     string
	AutoMTV          bool
	MTVVideoMode     string
	MTVAspectRatio   string
	MTVTransition    string
	MTVBurnLyrics    bool
	MTVSubtitleStyle string
	MTVCoverFullSong bool
	MTVClipDuration  float64
	MTVAutoKeyframes bool
	MTVTurboMode     string
	MTVAntiLiquify   bool
	MTVLipSync       bool
	MTVTheme         string
	MTVRefs          []uploadedFile
	MTVRefGallery    []string
}

// HandlePlan proxies POST /api/music/plan to upstream POST /v1/plan and returns editable ABC notation.
func (p *MusicProxy) HandlePlan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, p.maxBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "读取请求体失败: " + err.Error()})
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求 JSON 格式错误: " + err.Error()})
		return
	}
	style, _ := payload["style"].(string)
	lyrics, _ := payload["lyrics"].(string)
	if strings.TrimSpace(style) == "" && strings.TrimSpace(lyrics) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请至少填写风格提示词 (style) 或歌词 (lyrics)"})
		return
	}
	if cot, ok := payload["cot"].(string); ok && strings.TrimSpace(cot) != "" {
		c := strings.ToLower(strings.TrimSpace(cot))
		if c != "full" && c != "melody" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "不支持的乐谱规划模式 (cot)，仅支持 full / melody"})
			return
		}
		payload["cot"] = c
	}

	encoded, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, p.baseURL+"/v1/plan", bytes.NewReader(encoded))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	req.Header.Set("Content-Type", "application/json")
	p.forwardJSONResponse(w, req, "无法连接 YuE2-3B 乐谱规划服务")
}

// HandleTranscribe streams multipart audio upload to upstream POST /v1/transcribe (SheetSage2).
func (p *MusicProxy) HandleTranscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	if !strings.Contains(strings.ToLower(ct), "multipart/form-data") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请使用 multipart/form-data 上传音频文件（字段名 audio）"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, p.maxBytes)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, p.baseURL+"/v1/transcribe", r.Body)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	req.Header.Set("Content-Type", ct)
	if r.ContentLength > 0 && (p.maxBytes <= 0 || r.ContentLength <= p.maxBytes) {
		req.ContentLength = r.ContentLength
	}
	p.forwardJSONResponse(w, req, "无法连接 SheetSage2 音频转谱服务")
}

// HandleSubmit validates parameters and submits an async serial "music" task to YuE2-3B.
func (p *MusicProxy) HandleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	in, err := p.parseSubmitRequest(w, r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	params := buildMusicTaskParams(in)
	prompt := buildMusicDisplayPrompt(in)
	task := p.tasks.Submit("music", prompt, params, p.timeout, func(ctx context.Context) (map[string]any, error) {
		return p.execute(ctx, in, params)
	})
	writeJSON(w, http.StatusAccepted, task)
}
