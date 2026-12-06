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

// I2IProxy handles resident image-to-image editing tasks backed by Qwen-Image-Edit-2511 (:29105).
type I2IProxy struct {
	baseURL  string
	maxBytes int64
	timeout  time.Duration
	client   *http.Client
	tasks    *tasks.Manager
	store    *gallery.Store
	loras    atomic.Pointer[loras.Registry]
}

// NewI2IProxy constructs an I2IProxy backed by the shared NPU 5 task manager and gallery store.
func NewI2IProxy(baseURL string, maxBytes int64, timeout time.Duration, tm *tasks.Manager, store *gallery.Store) *I2IProxy {
	return &I2IProxy{
		baseURL:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		maxBytes: maxBytes,
		timeout:  max(0, timeout),
		client:   newUpstreamHTTPClient(timeout),
		tasks:    tm,
		store:    store,
	}
}

// SetLoraRegistry 挂载动态 LoRA 注册中心。
func (p *I2IProxy) SetLoraRegistry(r *loras.Registry) {
	p.loras.Store(r)
}

// HandleSubmit accepts POST /api/i2i/tasks (multipart/form-data, 1-4 reference images) and queues editing.
func (p *I2IProxy) HandleSubmit(w http.ResponseWriter, r *http.Request) {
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
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请输入图生图修改指令 (prompt)"})
		return
	}
	refs, err := readMultipartFiles(r, "images", 4)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if len(refs) == 0 {
		refs, err = readMultipartFiles(r, "image", 4)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	}
	if len(refs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请至少上传 1 张参考图（最多支持 4 张）"})
		return
	}

	size := strings.TrimSpace(r.FormValue("size"))
	outFmt := sanitizeImageExt(r.FormValue("output_format"))
	seedRaw := strings.TrimSpace(r.FormValue("seed"))
	seedAuto := false
	if seedRaw == "" {
		seedRaw = randomSeedString()
		seedAuto = true
	}
	stepsRaw := strings.TrimSpace(r.FormValue("num_inference_steps"))
	resolvedLora, err := resolveProxyLora(p.loras.Load(), keys.TargetI2I, r.FormValue("lora_id"), r.FormValue("lora_scale"), nil)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	metaParams := map[string]any{
		"mode":            "i2i",
		"model":           "Qwen-Image-Edit-2511",
		"size":            size,
		"output_format":   outFmt,
		"ref_count":       len(refs),
		"seed":            seedRaw,
		"seed_auto":       seedAuto,
		"original_prompt": prompt,
	}
	if stepsRaw != "" {
		metaParams["num_inference_steps"] = stepsRaw
	}
	applyLoraMeta(metaParams, resolvedLora)

	task := p.tasks.Submit("qwen_edit", prompt, metaParams, p.timeout, func(ctx context.Context) (map[string]any, error) {
		return p.execute(ctx, prompt, size, outFmt, seedRaw, stepsRaw, refs, resolvedLora, metaParams)
	})
	writeJSON(w, http.StatusAccepted, task)
}

func (p *I2IProxy) execute(ctx context.Context, prompt, size, outFmt, seedRaw, stepsRaw string, refs []uploadedFile, lora *resolvedProxyLora, params map[string]any) (map[string]any, error) {
	started := time.Now()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", "Qwen-Image-Edit-2511")
	_ = mw.WriteField("prompt", prompt)
	_ = mw.WriteField("n", "1")
	if size != "" && size != "auto" {
		_ = mw.WriteField("size", size)
	}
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

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 Qwen-Image-Edit-2511 服务（权重可能排队下载中或当前处于 4K 模式）: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", readUpstreamError(resp.Body, resp.StatusCode))
	}

	var out struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
		} `json:"data"`
		OutputFormat string `json:"output_format"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("解析图生图响应失败: %w", err)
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
	filename := makeFilename("qedit", ext)
	elapsedSec := time.Since(started).Seconds()
	metaParams := make(map[string]any, len(params)+1)
	for k, v := range params {
		metaParams[k] = v
	}
	metaParams["elapsed_s"] = fmt.Sprintf("%.2f", elapsedSec)

	saved, err := p.store.Save("images", filename, rawImg, gallery.ItemMetadata{
		Prompt: prompt,
		Model:  "Qwen-Image-Edit-2511",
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
