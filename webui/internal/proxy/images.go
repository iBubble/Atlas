package proxy

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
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

type uploadedFile struct {
	Name        string
	ContentType string
	Data        []byte
}

// ImageProxy handles MiniMax-H3-Image T2I and multi-reference image editing tasks.
type ImageProxy struct {
	baseURL  string
	maxBytes int64
	timeout  time.Duration
	client   *http.Client
	tasks    *tasks.Manager
	store    *gallery.Store
	expander *PromptExpander
	loras    atomic.Pointer[loras.Registry]
}

// NewImageProxy constructs an ImageProxy backed by the async task manager and gallery store.
func NewImageProxy(baseURL string, maxBytes int64, timeout time.Duration, tm *tasks.Manager, store *gallery.Store) *ImageProxy {
	return &ImageProxy{
		baseURL:  strings.TrimRight(baseURL, "/"),
		maxBytes: maxBytes,
		timeout:  max(0, timeout),
		client:   newUpstreamHTTPClient(timeout),
		tasks:    tm,
		store:    store,
	}
}

// SetPromptExpander attaches an optional Qwen3.8 prompt expander for automatic prompt enrichment.
func (p *ImageProxy) SetPromptExpander(e *PromptExpander) {
	p.expander = e
}

// SetLoraRegistry 挂载动态 LoRA 注册中心。
func (p *ImageProxy) SetLoraRegistry(r *loras.Registry) {
	p.loras.Store(r)
}

// HandleSubmit accepts POST /api/images/tasks (multipart/form-data) and schedules image generation.
func (p *ImageProxy) HandleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, p.maxBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "表单解析失败或超过上传大小限制: " + err.Error()})
		return
	}

	prompt := strings.TrimSpace(r.FormValue("prompt"))
	if prompt == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请输入画面描述词 (prompt)"})
		return
	}
	size := strings.TrimSpace(r.FormValue("size"))
	if size == "" {
		size = "1024x1024"
	}
	outFmt := sanitizeImageExt(r.FormValue("output_format"))
	seedRaw := strings.TrimSpace(r.FormValue("seed"))
	seedAuto := false
	if seedRaw == "" {
		seedRaw = randomSeedString()
		seedAuto = true
	}
	stepsRaw := strings.TrimSpace(r.FormValue("num_inference_steps"))
	autoExpand := parseBoolForm(r.FormValue("auto_expand"))
	resolvedLora, err := resolveProxyLora(p.loras.Load(), keys.TargetImage, r.FormValue("lora_id"), r.FormValue("lora_scale"), nil)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	refs, err := readMultipartFiles(r, "images", 16)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	for i := range refs {
		norm, normErr := normalizeStaticReferenceImage(refs[i])
		if normErr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": normErr.Error()})
			return
		}
		refs[i] = norm
	}

	mode := "t2i"
	if len(refs) > 0 {
		mode = "edit"
	}
	metaParams := map[string]any{
		"mode":            mode,
		"size":            size,
		"output_format":   outFmt,
		"ref_count":       len(refs),
		"seed":            seedRaw,
		"seed_auto":       seedAuto,
		"auto_expand":     autoExpand,
		"original_prompt": prompt,
	}
	if stepsRaw != "" {
		metaParams["num_inference_steps"] = stepsRaw
	}
	applyLoraMeta(metaParams, resolvedLora)

	task := p.tasks.Submit("image", prompt, metaParams, p.timeout, func(ctx context.Context) (map[string]any, error) {
		return p.execute(ctx, prompt, size, outFmt, seedRaw, stepsRaw, autoExpand, refs, resolvedLora, metaParams)
	})
	writeJSON(w, http.StatusAccepted, task)
}

func (p *ImageProxy) execute(ctx context.Context, prompt, size, outFmt, seedRaw, stepsRaw string, autoExpand bool, refs []uploadedFile, lora *resolvedProxyLora, params map[string]any) (map[string]any, error) {
	started := time.Now()
	taskID := tasks.TaskIDFromContext(ctx)
	effectivePrompt := prompt

	extraMeta := map[string]any{
		"original_prompt": prompt,
	}
	if autoExpand && p.expander != nil {
		expandMode := "image_t2i"
		if len(refs) > 0 {
			expandMode = "image_edit"
		}
		p.tasks.SetCustomStage(taskID, "expanding", "提示词 AI 扩写优化中（Qwen3.8-27B）", "正在通过 Qwen3.8-27B 扩写为高质量英文画面描述…", 3)
		expanded, expMS, err := p.expander.Expand(ctx, prompt, expandMode, len(refs))
		if err == nil && expanded != "" {
			effectivePrompt = expanded
			extraMeta["expanded_prompt"] = expanded
			extraMeta["expand_elapsed_ms"] = expMS
			extraMeta["expand_status"] = "expanded"
		} else {
			extraMeta["expand_status"] = "fallback"
			extraMeta["expand_note"] = "Qwen3.8 扩写服务暂不可用，已自动回退使用原始提示词继续生成"
		}
		p.tasks.UpdateParams(taskID, extraMeta)
		p.tasks.ClearCustomStage(taskID)
	}

	var req *http.Request
	var err error
	if len(refs) == 0 {
		req, err = p.buildT2IRequest(ctx, effectivePrompt, size, outFmt, seedRaw, stepsRaw, lora)
	} else {
		req, err = p.buildEditRequest(ctx, effectivePrompt, size, outFmt, seedRaw, stepsRaw, refs, lora)
	}
	if err != nil {
		return nil, err
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 MiniMax-H3-Image 服务（可能正在部署或离线）: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", readUpstreamError(resp.Body, resp.StatusCode))
	}

	var out struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
		} `json:"data"`
		Size         string `json:"size"`
		OutputFormat string `json:"output_format"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("解析图像响应失败: %w", err)
	}
	if len(out.Data) == 0 || out.Data[0].B64JSON == "" {
		return nil, fmt.Errorf("上游未返回有效图像数据")
	}

	rawImg, err := base64.StdEncoding.DecodeString(out.Data[0].B64JSON)
	if err != nil {
		return nil, fmt.Errorf("图像 Base64 解码失败: %w", err)
	}
	ext := sanitizeImageExt(out.OutputFormat)
	if out.OutputFormat == "" {
		ext = outFmt
	}
	filename := makeFilename("h3img", ext)
	elapsedSec := time.Since(started).Seconds()
	metaParams := make(map[string]any, len(params)+len(extraMeta)+1)
	for k, v := range params {
		metaParams[k] = v
	}
	for k, v := range extraMeta {
		metaParams[k] = v
	}
	metaParams["elapsed_s"] = fmt.Sprintf("%.2f", elapsedSec)

	saved, err := p.store.Save("images", filename, rawImg, gallery.ItemMetadata{
		Prompt: prompt,
		Model:  "MiniMax-H3-Image",
		Params: metaParams,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"item":      saved,
		"elapsed_s": elapsedSec,
	}, nil
}

func (p *ImageProxy) buildT2IRequest(ctx context.Context, prompt, size, outFmt, seedRaw, stepsRaw string, lora *resolvedProxyLora) (*http.Request, error) {
	body := map[string]any{
		"prompt":          prompt,
		"n":               1,
		"size":            size,
		"response_format": "b64_json",
		"output_format":   outFmt,
	}
	if v, err := strconv.ParseInt(seedRaw, 10, 64); err == nil && seedRaw != "" {
		body["seed"] = v
	}
	if v, err := strconv.Atoi(stepsRaw); err == nil && v > 0 {
		body["num_inference_steps"] = v
	}
	if loraPayload := buildLoraUpstreamPayload(lora); loraPayload != nil {
		body["lora"] = loraPayload
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/images/generations", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

func (p *ImageProxy) buildEditRequest(ctx context.Context, prompt, size, outFmt, seedRaw, stepsRaw string, refs []uploadedFile, lora *resolvedProxyLora) (*http.Request, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("prompt", prompt)
	_ = mw.WriteField("n", "1")
	_ = mw.WriteField("size", size)
	_ = mw.WriteField("response_format", "b64_json")
	_ = mw.WriteField("output_format", outFmt)
	if _, err := strconv.ParseInt(seedRaw, 10, 64); err == nil && seedRaw != "" {
		_ = mw.WriteField("seed", seedRaw)
	}
	if v, err := strconv.Atoi(stepsRaw); err == nil && v > 0 {
		_ = mw.WriteField("num_inference_steps", strconv.Itoa(v))
	}
	if loraPayload := buildLoraUpstreamPayload(lora); loraPayload != nil {
		loraJSON, _ := json.Marshal(loraPayload)
		_ = mw.WriteField("lora", string(loraJSON))
	}
	for _, rf := range refs {
		part, err := createMediaPart(mw, "image", rf.Name, rf.ContentType)
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(rf.Data); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/images/edits", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req, nil
}
