package proxy

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/keys"
	"srvor-webui/internal/loras"
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
	"srvor-webui/internal/voiceclone"
)

const (
	minimaxH3FixedFPS    = 24
	minimaxH3MinDuration = 4.0
	minimaxH3MaxDuration = 15.0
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
	AntiLiquify     bool
	LipSync         bool
	SubtitleEnabled bool
	SubtitleLangs   []string
	TurboMode       string
	LoraPath        string
	Lora            *resolvedProxyLora
	AudioRefURL     string
	Refs            []uploadedFile
}

// VideoProxy 通过上游原生异步接口 /v1/videos（必要时回退 /v1/videos/sync）处理 MiniMax-H3 音视频生成。
type VideoProxy struct {
	baseURL        string
	musicBaseURL   string
	turboFL2VPath  string
	turboRef2VPath string
	maxBytes       int64
	timeout        time.Duration
	client         *http.Client
	tasks          *tasks.Manager
	store          *gallery.Store
	expander       *PromptExpander
	subtitles      *subtitle.Client
	voiceClone     *voiceclone.Client
	loras          atomic.Pointer[loras.Registry]
}

// NewVideoProxy 构建 VideoProxy（timeout<=0 时表示不限总超时，仅限制建连超时）。
func NewVideoProxy(baseURL, turboFL2V, turboRef2V string, maxBytes int64, timeout time.Duration, tm *tasks.Manager, store *gallery.Store) *VideoProxy {
	return &VideoProxy{
		baseURL:        strings.TrimRight(baseURL, "/"),
		turboFL2VPath:  turboFL2V,
		turboRef2VPath: turboRef2V,
		maxBytes:       maxBytes,
		timeout:        max(0, timeout),
		client:         newUpstreamHTTPClient(timeout),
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

// SetVoiceCloneClient attaches an optional CPU Demucs vocal separation client for video lip-sync.
func (p *VideoProxy) SetVoiceCloneClient(c *voiceclone.Client) {
	p.voiceClone = c
}

// SetLoraRegistry 挂载动态 LoRA 注册中心。
func (p *VideoProxy) SetLoraRegistry(r *loras.Registry) {
	p.loras.Store(r)
}

// SetMusicBaseURL 绑定 YuE2 音乐服务地址，用于在提交视频前避让外部音乐任务对 NPU 7 的占用。
func (p *VideoProxy) SetMusicBaseURL(u string) {
	p.musicBaseURL = strings.TrimRight(strings.TrimSpace(u), "/")
}

// HandleSubmit 接收 POST /api/videos/tasks 并将任务加入后台异步队列。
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
		"anti_liquify":        in.AntiLiquify,
		"lip_sync":            in.LipSync,
		"subtitle_enabled":    in.SubtitleEnabled,
		"subtitle_langs":      in.SubtitleLangs,
		"original_prompt":     in.Prompt,
	}
	if in.Width > 0 && in.Height > 0 {
		params["resolution"] = strconv.Itoa(in.Width) + "x" + strconv.Itoa(in.Height)
	}
	applyLoraMeta(params, in.Lora)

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

	maxRefFiles := 8
	maxRefBytes := int64(25 << 20)
	if taskType == "ref2va" {
		maxRefFiles = 12
		maxRefBytes = 52 << 20
	}
	refs, err := readMultipartFilesWithLimit(r, "references", maxRefFiles, maxRefBytes)
	if err != nil {
		return videoJobInput{}, err.Error()
	}
	if taskType == "fl2va" && (len(refs) < 1 || len(refs) > 2) {
		return videoJobInput{}, "FL2VA 模式需要上传 1 张首帧图，或 2 张（首帧 + 尾帧）图"
	}
	if taskType == "ref2va" && len(refs) < 1 {
		return videoJobInput{}, "Ref2VA 模式需要至少上传 1 张参考图或参考视频"
	}

	turboMode := strings.ToLower(strings.TrimSpace(r.FormValue("turbo_mode")))
	loraID := strings.TrimSpace(r.FormValue("lora_id"))
	var resolvedLora *resolvedProxyLora
	if loraID != "" {
		var loraErr error
		resolvedLora, loraErr = resolveProxyLora(p.loras.Load(), keys.TargetVideo, loraID, r.FormValue("lora_scale"), nil)
		if loraErr != nil {
			return videoJobInput{}, loraErr.Error()
		}
		if len(resolvedLora.Spec.Tasks) > 0 && !containsTaskFold(resolvedLora.Spec.Tasks, taskType) {
			return videoJobInput{}, fmt.Sprintf("LoRA %q 仅适用于 %s 任务，当前任务为 %s", resolvedLora.Spec.Name, strings.Join(resolvedLora.Spec.Tasks, "/"), taskType)
		}
		if resolvedLora.Spec.ID == "turbo4" || (resolvedLora.Spec.Kind == "turbo" && containsTaskFold(resolvedLora.Spec.Tasks, "fl2va")) {
			turboMode = "fl2v_4step"
		} else if resolvedLora.Spec.ID == "turbo8" || (resolvedLora.Spec.Kind == "turbo" && containsTaskFold(resolvedLora.Spec.Tasks, "ref2va")) {
			turboMode = "ref2v_8step"
		} else {
			turboMode = "none"
		}
	}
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

	durRaw := strings.TrimSpace(r.FormValue("duration"))
	duration := 5.0
	if durRaw != "" {
		parsedDur, err := strconv.ParseFloat(durRaw, 64)
		if err != nil || math.IsNaN(parsedDur) || math.IsInf(parsedDur, 0) || parsedDur < minimaxH3MinDuration || parsedDur > minimaxH3MaxDuration {
			return videoJobInput{}, "MiniMax-H3 视频时长必须在 4 至 15 秒之间"
		}
		duration = parsedDur
	}

	in := videoJobInput{
		TaskType:        taskType,
		Prompt:          prompt,
		Duration:        duration,
		FPS:             minimaxH3FixedFPS,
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
		AntiLiquify:     parseBoolForm(r.FormValue("anti_liquify")),
		LipSync:         parseBoolForm(r.FormValue("lip_sync")),
		SubtitleEnabled: subEnabled,
		SubtitleLangs:   subLangs,
		TurboMode:       turboMode,
		LoraPath:        strings.TrimSpace(r.FormValue("lora_path")),
		Lora:            resolvedLora,
		AudioRefURL:     strings.TrimSpace(r.FormValue("audio_reference_url")),
		Refs:            refs,
	}
	return in, ""
}

func containsTaskFold(tasks []string, target string) bool {
	for _, t := range tasks {
		if strings.EqualFold(strings.TrimSpace(t), target) {
			return true
		}
	}
	return false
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
