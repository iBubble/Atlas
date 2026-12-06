package proxy

import (
	"context"
	"encoding/json"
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
	loras    atomic.Pointer[loras.Registry]
}

// NewT2IProxy constructs a T2IProxy using the shared NPU 5 task manager and gallery store.
func NewT2IProxy(baseURL string, maxBytes int64, timeout time.Duration, tm *tasks.Manager, store *gallery.Store) *T2IProxy {
	return &T2IProxy{
		baseURL:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		maxBytes: maxBytes,
		timeout:  max(0, timeout),
		client:   newUpstreamHTTPClient(timeout),
		tasks:    tm,
		store:    store,
	}
}

// SetPromptExpander attaches an optional Qwen3.8 prompt expander (opt-in only for Z-Image-Turbo).
func (p *T2IProxy) SetPromptExpander(e *PromptExpander) {
	p.expander = e
}

// SetLoraRegistry 挂载动态 LoRA 注册中心。
func (p *T2IProxy) SetLoraRegistry(r *loras.Registry) {
	p.loras.Store(r)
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
	Lora          *resolvedProxyLora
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
	applyLoraMeta(metaParams, in.Lora)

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
		resolvedLora, loraErr := resolveProxyLora(p.loras.Load(), keys.TargetT2I, r.FormValue("lora_id"), r.FormValue("lora_scale"), nil)
		if loraErr != nil {
			return in, loraErr
		}
		in.Lora = resolvedLora
	} else {
		var body struct {
			Prompt            string   `json:"prompt"`
			Size              string   `json:"size"`
			OutputFormat      string   `json:"output_format"`
			NumInferenceSteps *int     `json:"num_inference_steps"`
			GuidanceScale     *float64 `json:"guidance_scale"`
			Seed              any      `json:"seed"`
			AutoExpand        bool     `json:"auto_expand"`
			LoraID            string   `json:"lora_id"`
			LoraScale         any      `json:"lora_scale"`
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
		resolvedLora, loraErr := resolveProxyLora(p.loras.Load(), keys.TargetT2I, body.LoraID, "", body.LoraScale)
		if loraErr != nil {
			return in, loraErr
		}
		in.Lora = resolvedLora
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

type resolvedProxyLora struct {
	Spec  loras.LoraSpec
	Scale float64
}

func resolveProxyLora(reg *loras.Registry, target, loraID, rawScale string, jsonScale any) (*resolvedProxyLora, error) {
	id := strings.TrimSpace(loraID)
	if id == "" {
		return nil, nil
	}
	if reg == nil {
		return nil, fmt.Errorf("未配置 LoRA 注册中心，无法使用 LoRA %q", id)
	}
	spec, ok := reg.Resolve(target, id)
	if !ok {
		return nil, fmt.Errorf("未找到或未启用的 %s LoRA：%s", target, id)
	}
	scale := spec.RecommendedScale
	if raw := strings.TrimSpace(rawScale); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && isValidLoraScale(v) {
			scale = v
		}
	} else if v, ok := parseAnyFloat(jsonScale); ok && isValidLoraScale(v) {
		scale = v
	}
	return &resolvedProxyLora{Spec: spec, Scale: scale}, nil
}

func isValidLoraScale(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= -4.0 && v <= 4.0
}

func parseAnyFloat(raw any) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func applyLoraMeta(meta map[string]any, lora *resolvedProxyLora) {
	if lora == nil || meta == nil {
		return
	}
	meta["lora_id"] = lora.Spec.ID
	meta["lora_name"] = lora.Spec.Name
	meta["lora_effect"] = lora.Spec.Effect
	meta["lora_scale"] = lora.Scale
}

func buildLoraUpstreamPayload(lora *resolvedProxyLora) map[string]any {
	if lora == nil {
		return nil
	}
	return map[string]any{
		"name":       lora.Spec.ID,
		"local_path": loras.EffectiveLocalPath(lora.Spec),
		"scale":      lora.Scale,
	}
}
