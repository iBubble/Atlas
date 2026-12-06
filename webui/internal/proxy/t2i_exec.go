package proxy

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/tasks"
)

func parseAnySeed(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		if v > 0 {
			return strconv.FormatInt(int64(v), 10)
		}
	case int:
		if v > 0 {
			return strconv.Itoa(v)
		}
	case int64:
		if v > 0 {
			return strconv.FormatInt(v, 10)
		}
	}
	return ""
}

func (p *T2IProxy) execute(ctx context.Context, in t2iInput, params map[string]any) (map[string]any, error) {
	started := time.Now()
	taskID := tasks.TaskIDFromContext(ctx)
	effectivePrompt := in.Prompt

	extraMeta := map[string]any{
		"original_prompt": in.Prompt,
	}
	if in.AutoExpand && p.expander != nil {
		p.tasks.SetCustomStage(taskID, "expanding", "提示词中文 AI 扩写中（Qwen3.8-27B）", "正在通过 Qwen3.8-27B 扩写中文画面描述…", 6)
		expanded, expMS, err := p.expander.Expand(ctx, in.Prompt, "z_image_zh", 0)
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

	reqBody := map[string]any{
		"model":               "Z-Image-Turbo",
		"prompt":              effectivePrompt,
		"n":                   1,
		"size":                in.Size,
		"response_format":     "b64_json",
		"output_format":       in.OutputFormat,
		"num_inference_steps": in.Steps,
		"guidance_scale":      in.GuidanceScale,
	}
	if v, err := strconv.ParseInt(in.Seed, 10, 64); err == nil && in.Seed != "" {
		reqBody["seed"] = v
	}
	if loraPayload := buildLoraUpstreamPayload(in.Lora); loraPayload != nil {
		reqBody["lora"] = loraPayload
	}

	rawReq, _ := json.Marshal(reqBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/images/generations", bytes.NewReader(rawReq))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 Z-Image-Turbo 服务（若当前运行 4K 模式请先切回常驻文生图）: %w", err)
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
		ext = in.OutputFormat
	}
	filename := makeFilename("zimg", ext)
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
		Prompt: in.Prompt,
		Model:  "Z-Image-Turbo",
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
