package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/tasks"
)

const (
	defaultZImageSteps    = 9
	defaultZImageGuidance = 0.0
)

// T2IProxy handles fast resident text-to-image tasks backed by Z-Image-Turbo (:29103).
type T2IProxy struct {
	baseURL  string
	maxBytes int64
	timeout  time.Duration
	client   *http.Client
	tasks    *tasks.Manager
	store    *gallery.Store
	expander *PromptExpander
}

// NewT2IProxy constructs a T2IProxy using the shared NPU 5 task manager and gallery store.
func NewT2IProxy(baseURL string, maxBytes int64, timeout time.Duration, tm *tasks.Manager, store *gallery.Store) *T2IProxy {
	return &T2IProxy{
		baseURL:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		maxBytes: maxBytes,
		timeout:  timeout,
		client:   &http.Client{Timeout: timeout},
		tasks:    tm,
		store:    store,
	}
}

// SetPromptExpander attaches an optional Qwen3.8 prompt expander (opt-in only for Z-Image-Turbo).
func (p *T2IProxy) SetPromptExpander(e *PromptExpander) {
	p.expander = e
}

type t2iInput struct {
	Prompt        string
	Size          string
	OutputFormat  string
	Steps         int
	GuidanceScale float64
	Seed          string
	SeedAuto      bool
	AutoExpand    bool
}

// HandleSubmit accepts POST /api/t2i/tasks (JSON or multipart/form-data) and queues Z-Image-Turbo generation.
func (p *T2IProxy) HandleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	in, err := p.parseSubmitRequest(w, r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	metaParams := map[string]any{
		"mode":                "t2i",
		"model":               "Z-Image-Turbo",
		"size":                in.Size,
		"output_format":       in.OutputFormat,
		"num_inference_steps": in.Steps,
		"guidance_scale":      in.GuidanceScale,
		"seed":                in.Seed,
		"seed_auto":           in.SeedAuto,
		"auto_expand":         in.AutoExpand,
		"original_prompt":     in.Prompt,
	}

	task := p.tasks.Submit("z_image", in.Prompt, metaParams, p.timeout, func(ctx context.Context) (map[string]any, error) {
		return p.execute(ctx, in, metaParams)
	})
	writeJSON(w, http.StatusAccepted, task)
}

func (p *T2IProxy) parseSubmitRequest(w http.ResponseWriter, r *http.Request) (t2iInput, error) {
	in := t2iInput{
		Size:          "1024x1024",
		OutputFormat:  "png",
		Steps:         defaultZImageSteps,
		GuidanceScale: defaultZImageGuidance,
	}
	r.Body = http.MaxBytesReader(w, r.Body, p.maxBytes)
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))

	if strings.Contains(ct, "multipart/form-data") || strings.Contains(ct, "application/x-www-form-urlencoded") {
		if strings.Contains(ct, "multipart/form-data") {
			if err := r.ParseMultipartForm(8 << 20); err != nil {
				return in, fmt.Errorf("表单解析失败: %w", err)
			}
		} else if err := r.ParseForm(); err != nil {
			return in, fmt.Errorf("表单解析失败: %w", err)
		}
		in.Prompt = strings.TrimSpace(r.FormValue("prompt"))
		if s := strings.TrimSpace(r.FormValue("size")); s != "" {
			in.Size = s
		}
		in.OutputFormat = sanitizeImageExt(r.FormValue("output_format"))
		if v, err := strconv.Atoi(strings.TrimSpace(r.FormValue("num_inference_steps"))); err == nil && v >= 1 && v <= 50 {
			in.Steps = v
		}
		if rawG := strings.TrimSpace(r.FormValue("guidance_scale")); rawG != "" {
			if g, err := strconv.ParseFloat(rawG, 64); err == nil && g >= 0 && g <= 20 {
				in.GuidanceScale = g
			}
		}
		in.Seed = strings.TrimSpace(r.FormValue("seed"))
		in.AutoExpand = parseBoolForm(r.FormValue("auto_expand"))
	} else {
		var body struct {
			Prompt            string   `json:"prompt"`
			Size              string   `json:"size"`
			OutputFormat      string   `json:"output_format"`
			NumInferenceSteps *int     `json:"num_inference_steps"`
			GuidanceScale     *float64 `json:"guidance_scale"`
			Seed              any      `json:"seed"`
			AutoExpand        bool     `json:"auto_expand"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return in, fmt.Errorf("请求 JSON 格式错误: %w", err)
		}
		in.Prompt = strings.TrimSpace(body.Prompt)
		if s := strings.TrimSpace(body.Size); s != "" {
			in.Size = s
		}
		in.OutputFormat = sanitizeImageExt(body.OutputFormat)
		if body.NumInferenceSteps != nil && *body.NumInferenceSteps >= 1 && *body.NumInferenceSteps <= 50 {
			in.Steps = *body.NumInferenceSteps
		}
		if body.GuidanceScale != nil && *body.GuidanceScale >= 0 && *body.GuidanceScale <= 20 {
			in.GuidanceScale = *body.GuidanceScale
		}
		in.Seed = parseAnySeed(body.Seed)
		in.AutoExpand = body.AutoExpand
	}

	if in.Prompt == "" {
		return in, fmt.Errorf("请输入画面描述词 (prompt)")
	}
	if in.Seed == "" {
		in.Seed = randomSeedString()
		in.SeedAuto = true
	}
	return in, nil
}
