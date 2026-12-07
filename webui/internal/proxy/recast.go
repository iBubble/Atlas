package proxy

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
)

type recastJobInput struct {
	UserPrompt         string
	ClayMode           string
	KeyframeMakeup     bool
	TurboMode          string
	SamplerMode        string
	AntiLiquify        bool
	KeepAudio          bool
	Duration           float64
	Steps              int
	FlowShift          float64
	Seed               string
	SeedAuto           bool
	SubtitleEnabled    bool
	SubtitleLangs      []string
	SourceVideoName    string
	SourceVideoBytes   []byte
	SourceVideoGallery string
	CharRefs           []uploadedFile
	CharGalleryNames   []string
}

// RecastProxy orchestrates CPU 3D clay rendering, optional Qwen-Image-Edit keyframe makeup,
// Qwen3.8 multimodal prompt synthesis, and MiniMax-H3 Ref2VA character replacement.
type RecastProxy struct {
	videoBaseURL    string
	musicBaseURL    string
	qwenEditBaseURL string
	turboRef2VPath  string
	maxBytes        int64
	timeout         time.Duration
	client          *http.Client
	tasks           *tasks.Manager
	store           *gallery.Store
	expander        *PromptExpander
	subtitles       *subtitle.Client
}

// NewRecastProxy constructs a RecastProxy for automated clay-driven video character replacement.
func NewRecastProxy(videoBaseURL, qwenEditBaseURL, turboRef2V string, maxBytes int64, timeout time.Duration, tm *tasks.Manager, store *gallery.Store) *RecastProxy {
	return &RecastProxy{
		videoBaseURL:    strings.TrimRight(strings.TrimSpace(videoBaseURL), "/"),
		qwenEditBaseURL: strings.TrimRight(strings.TrimSpace(qwenEditBaseURL), "/"),
		turboRef2VPath:  strings.TrimSpace(turboRef2V),
		maxBytes:        maxBytes,
		timeout:         max(0, timeout),
		client:          newUpstreamHTTPClient(timeout),
		tasks:           tm,
		store:           store,
	}
}

// SetPromptExpander attaches the Qwen3.8 multimodal prompt expander.
func (p *RecastProxy) SetPromptExpander(e *PromptExpander) { p.expander = e }

// SetSubtitleClient attaches the CPU sidecar client used for clay rendering and optional subtitles.
func (p *RecastProxy) SetSubtitleClient(c *subtitle.Client) { p.subtitles = c }

// SetMusicBaseURL 绑定 YuE2 音乐服务地址，避免与外部音乐创作争抢 NPU 7。
func (p *RecastProxy) SetMusicBaseURL(u string) {
	p.musicBaseURL = strings.TrimRight(strings.TrimSpace(u), "/")
}

// HandleSubmit handles POST /api/recast/tasks and schedules an async character replacement pipeline.
func (p *RecastProxy) HandleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, p.maxBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "表单解析失败或超过上传大小限制: " + err.Error()})
		return
	}

	in, errMsg := p.parseRecastInput(r)
	if errMsg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": errMsg})
		return
	}

	displayPrompt := strings.TrimSpace(in.UserPrompt)
	if displayPrompt == "" {
		displayPrompt = "自动白模角色替换 (" + in.ClayMode + ")"
	}
	params := map[string]any{
		"task":                "recast",
		"clay_mode":           in.ClayMode,
		"keyframe_makeup":     in.KeyframeMakeup,
		"turbo_mode":          in.TurboMode,
		"sampler_mode":        in.SamplerMode,
		"num_inference_steps": in.Steps,
		"flow_shift":          in.FlowShift,
		"anti_liquify":        in.AntiLiquify,
		"keep_audio":          in.KeepAudio,
		"duration":            in.Duration,
		"ref_count":           len(in.CharRefs),
		"seed":                in.Seed,
		"seed_auto":           in.SeedAuto,
		"subtitle_enabled":    in.SubtitleEnabled,
		"subtitle_langs":      in.SubtitleLangs,
		"original_prompt":     in.UserPrompt,
	}
	if in.SourceVideoGallery != "" {
		params["orig_video_url"] = "/outputs/videos/" + in.SourceVideoGallery
	}

	task := p.tasks.Submit("recast", displayPrompt, params, p.timeout, func(ctx context.Context) (map[string]any, error) {
		return p.execute(ctx, in, params)
	})
	writeJSON(w, http.StatusAccepted, task)
}

func (p *RecastProxy) parseRecastInput(r *http.Request) (recastJobInput, string) {
	clayMode := strings.ToLower(strings.TrimSpace(r.FormValue("clay_mode")))
	if clayMode == "" {
		clayMode = "subject_clay"
	}
	if clayMode != "subject_clay" && clayMode != "full_clay" && clayMode != "passthrough" {
		return recastJobInput{}, "不支持的白模模式，仅支持 subject_clay / full_clay / passthrough"
	}

	var srcName string
	var srcBytes []byte
	srcGallery := strings.TrimSpace(r.FormValue("source_video_gallery"))
	if srcGallery != "" {
		if p.store == nil {
			return recastJobInput{}, "未初始化作品画廊存储"
		}
		data, _, err := p.store.ReadFile("videos", srcGallery)
		if err != nil {
			return recastJobInput{}, "无法读取画廊源视频: " + err.Error()
		}
		srcName = srcGallery
		srcBytes = data
	} else {
		videos, err := readMultipartFilesWithLimit(r, "source_video", 1, 100<<20)
		if err != nil {
			return recastJobInput{}, err.Error()
		}
		if len(videos) == 0 {
			return recastJobInput{}, "请上传原始视频，或从作品画廊选择一个视频"
		}
		srcName = videos[0].Name
		srcBytes = videos[0].Data
	}

	charRefs, err := readMultipartFiles(r, "character_images", 4)
	if err != nil {
		return recastJobInput{}, err.Error()
	}
	charGalleryRaw := r.MultipartForm.Value["character_gallery"]
	var charGalleryNames []string
	for _, entry := range charGalleryRaw {
		for _, fn := range strings.Split(entry, ",") {
			fn = strings.TrimSpace(fn)
			if fn != "" {
				charGalleryNames = append(charGalleryNames, fn)
			}
		}
	}
	for _, fn := range charGalleryNames {
		if len(charRefs) >= 4 {
			break
		}
		if p.store == nil {
			return recastJobInput{}, "未初始化作品画廊存储"
		}
		data, _, err := p.store.ReadFile("images", fn)
		if err != nil {
			return recastJobInput{}, "无法读取画廊角色图 " + fn + ": " + err.Error()
		}
		charRefs = append(charRefs, uploadedFile{
			Name:        fn,
			ContentType: detectImageContentType(fn, data),
			Data:        data,
		})
	}
	if len(charRefs) == 0 {
		return recastJobInput{}, "请至少上传或选择 1 张目标角色图片（最多 4 张）"
	}
	for i, rf := range charRefs {
		norm, err := normalizeStaticReferenceImage(rf)
		if err != nil {
			return recastJobInput{}, err.Error()
		}
		charRefs[i] = norm
	}

	turboMode := strings.ToLower(strings.TrimSpace(r.FormValue("turbo_mode")))
	if turboMode == "" {
		turboMode = "ref2v_8step"
	}
	if turboMode != "ref2v_8step" && turboMode != "none" {
		turboMode = "ref2v_8step"
	}
	sampler := strings.ToLower(strings.TrimSpace(r.FormValue("sampler_mode")))
	if sampler != "euler" && sampler != "res_multistep" {
		sampler = "res_multistep"
	}

	defSteps, defShift := 9, 6.0
	if turboMode == "none" {
		defSteps, defShift = 21, 12.0
	}
	steps := parseIntDef(r.FormValue("num_inference_steps"), defSteps)
	shift := parseFloatDef(r.FormValue("flow_shift"), defShift)

	durRaw := parseFloatDef(r.FormValue("duration"), 0.0)
	if durRaw > 0 {
		if durRaw < 4.0 {
			durRaw = 4.0
		} else if durRaw > 15.0 {
			durRaw = 15.0
		}
	}

	keyframeMakeup := true
	if raw := strings.TrimSpace(r.FormValue("keyframe_makeup")); raw != "" {
		keyframeMakeup = parseBoolForm(raw)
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
		return recastJobInput{}, "启用同步硬字幕时，请至少勾选一种字幕语言（中文或英文）"
	}

	return recastJobInput{
		UserPrompt:         strings.TrimSpace(r.FormValue("prompt")),
		ClayMode:           clayMode,
		KeyframeMakeup:     keyframeMakeup,
		TurboMode:          turboMode,
		SamplerMode:        sampler,
		AntiLiquify:        parseBoolForm(r.FormValue("anti_liquify")),
		KeepAudio:          parseBoolForm(r.FormValue("keep_audio")),
		Duration:           durRaw,
		Steps:              steps,
		FlowShift:          shift,
		Seed:               seedRaw,
		SeedAuto:           seedAuto,
		SubtitleEnabled:    subEnabled,
		SubtitleLangs:      subLangs,
		SourceVideoName:    srcName,
		SourceVideoBytes:   srcBytes,
		SourceVideoGallery: srcGallery,
		CharRefs:           charRefs,
		CharGalleryNames:   charGalleryNames,
	}, ""
}

func detectImageContentType(name string, data []byte) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	default:
		return http.DetectContentType(data)
	}
}
