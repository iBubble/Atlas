package proxy

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
)

type videoJobInput struct {
	TaskType        string
	Prompt          string
	Duration        float64
	FPS             int
	Steps           int
	FlowShift       float64
	AudioFlowShift  float64
	SamplerMode     string
	AspectRatio     string
	Width           int
	Height          int
	ShortEdge       int
	Seed            string
	SeedAuto        bool
	AutoExpand      bool
	SubtitleEnabled bool
	SubtitleLangs   []string
	TurboMode       string
	LoraPath        string
	AudioRefURL     string
	Refs            []uploadedFile
}

// VideoProxy handles MiniMax-H3 asynchronous audio-video generation via /v1/videos/sync.
type VideoProxy struct {
	baseURL        string
	turboFL2VPath  string
	turboRef2VPath string
	maxBytes       int64
	timeout        time.Duration
	client         *http.Client
	tasks          *tasks.Manager
	store          *gallery.Store
	expander       *PromptExpander
	subtitles      *subtitle.Client
}

// NewVideoProxy builds a VideoProxy with long HTTP timeout (e.g. 1800s).
func NewVideoProxy(baseURL, turboFL2V, turboRef2V string, maxBytes int64, timeout time.Duration, tm *tasks.Manager, store *gallery.Store) *VideoProxy {
	return &VideoProxy{
		baseURL:        strings.TrimRight(baseURL, "/"),
		turboFL2VPath:  turboFL2V,
		turboRef2VPath: turboRef2V,
		maxBytes:       maxBytes,
		timeout:        timeout,
		client:         &http.Client{Timeout: timeout},
		tasks:          tm,
		store:          store,
	}
}

// SetPromptExpander attaches an optional Qwen3.8 prompt expander for automatic video prompt enrichment.
func (p *VideoProxy) SetPromptExpander(e *PromptExpander) {
	p.expander = e
}

// SetSubtitleClient attaches an optional CPU hard-subtitle sidecar client.
func (p *VideoProxy) SetSubtitleClient(c *subtitle.Client) {
	p.subtitles = c
}

// HandleSubmit accepts POST /api/videos/tasks and enqueues an async /v1/videos/sync job.
func (p *VideoProxy) HandleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, p.maxBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "表单解析失败或超过上传大小限制: " + err.Error()})
		return
	}

	in, errMsg := p.parseVideoInput(r)
	if errMsg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": errMsg})
		return
	}

	params := map[string]any{
		"task":                in.TaskType,
		"duration":            in.Duration,
		"fps":                 in.FPS,
		"num_inference_steps": in.Steps,
		"flow_shift":          in.FlowShift,
		"audio_flow_shift":    in.AudioFlowShift,
		"sampler_mode":        in.SamplerMode,
		"aspect_ratio":        in.AspectRatio,
		"turbo_mode":          in.TurboMode,
		"ref_count":           len(in.Refs),
		"seed":                in.Seed,
		"seed_auto":           in.SeedAuto,
		"auto_expand":         in.AutoExpand,
		"subtitle_enabled":    in.SubtitleEnabled,
		"subtitle_langs":      in.SubtitleLangs,
		"original_prompt":     in.Prompt,
	}
	if in.Width > 0 && in.Height > 0 {
		params["resolution"] = strconv.Itoa(in.Width) + "x" + strconv.Itoa(in.Height)
	}

	task := p.tasks.Submit("video", in.Prompt, params, p.timeout, func(ctx context.Context) (map[string]any, error) {
		return p.execute(ctx, in, params)
	})
	writeJSON(w, http.StatusAccepted, task)
}

func (p *VideoProxy) parseVideoInput(r *http.Request) (videoJobInput, string) {
	prompt := strings.TrimSpace(r.FormValue("prompt"))
	if prompt == "" {
		return videoJobInput{}, "请输入音视频提示词 (prompt)"
	}
	taskType := strings.ToLower(strings.TrimSpace(r.FormValue("task")))
	if taskType == "" {
		taskType = "t2va"
	}
	if taskType != "t2va" && taskType != "fl2va" && taskType != "ref2va" {
		return videoJobInput{}, "不支持的任务类型，仅支持 t2va / fl2va / ref2va"
	}

	refs, err := readMultipartFiles(r, "references", 8)
	if err != nil {
		return videoJobInput{}, err.Error()
	}
	if taskType == "fl2va" && (len(refs) < 1 || len(refs) > 2) {
		return videoJobInput{}, "FL2VA 模式需要上传 1 张首帧图，或 2 张（首帧 + 尾帧）图"
	}
	if taskType == "ref2va" && len(refs) < 1 {
		return videoJobInput{}, "Ref2VA 模式需要至少上传 1 张参考图"
	}

	turboMode := strings.ToLower(strings.TrimSpace(r.FormValue("turbo_mode")))
	sampler := strings.ToLower(strings.TrimSpace(r.FormValue("sampler_mode")))
	if sampler != "euler" && sampler != "res_multistep" {
		sampler = "res_multistep"
	}

	seedRaw := strings.TrimSpace(r.FormValue("seed"))
	seedAuto := false
	if seedRaw == "" {
		seedRaw = randomSeedString()
		seedAuto = true
	}

	subEnabled := parseBoolForm(r.FormValue("subtitle_enabled"))
	subLangs := subtitle.NormalizeLangs(
		parseBoolForm(r.FormValue("subtitle_zh")),
		parseBoolForm(r.FormValue("subtitle_en")),
		r.FormValue("subtitle_langs"),
	)
	if subEnabled && len(subLangs) == 0 {
		return videoJobInput{}, "启用同步硬字幕时，请至少勾选一种字幕语言（中文或英文）"
	}

	in := videoJobInput{
		TaskType:        taskType,
		Prompt:          prompt,
		Duration:        parseFloatDef(r.FormValue("duration"), 5.0),
		FPS:             parseIntDef(r.FormValue("fps"), 24),
		Steps:           parseIntDef(r.FormValue("num_inference_steps"), 21),
		FlowShift:       parseFloatDef(r.FormValue("flow_shift"), 12.0),
		AudioFlowShift:  parseFloatDef(r.FormValue("audio_flow_shift"), 3.0),
		SamplerMode:     sampler,
		AspectRatio:     strings.TrimSpace(r.FormValue("aspect_ratio")),
		Width:           parseIntDef(r.FormValue("width"), 0),
		Height:          parseIntDef(r.FormValue("height"), 0),
		ShortEdge:       parseIntDef(r.FormValue("short_edge"), 768),
		Seed:            seedRaw,
		SeedAuto:        seedAuto,
		AutoExpand:      parseBoolForm(r.FormValue("auto_expand")),
		SubtitleEnabled: subEnabled,
		SubtitleLangs:   subLangs,
		TurboMode:       turboMode,
		LoraPath:        strings.TrimSpace(r.FormValue("lora_path")),
		AudioRefURL:     strings.TrimSpace(r.FormValue("audio_reference_url")),
		Refs:            refs,
	}
	return in, ""
}

func parseIntDef(raw string, def int) int {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v <= 0 {
		return def
	}
	return v
}

func parseFloatDef(raw string, def float64) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || v <= 0 {
		return def
	}
	return v
}
