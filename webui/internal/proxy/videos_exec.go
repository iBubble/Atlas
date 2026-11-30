package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/tasks"
)

func (p *VideoProxy) execute(ctx context.Context, in videoJobInput, params map[string]any) (map[string]any, error) {
	started := time.Now()
	taskID := tasks.TaskIDFromContext(ctx)
	origPrompt := in.Prompt
	extraMeta := map[string]any{
		"original_prompt": origPrompt,
	}
	if in.AutoExpand && p.expander != nil {
		p.tasks.SetCustomStage(taskID, "expanding", "提示词 AI 扩写优化中（Qwen3.8-27B）", "正在通过 Qwen3.8-27B 扩写为高质量英文音视频描述…", 3)
		expanded, expMS, err := p.expander.Expand(ctx, origPrompt, "video", len(in.Refs))
		if err == nil && expanded != "" {
			in.Prompt = expanded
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

	req, err := p.buildSyncRequest(ctx, in)
	if err != nil {
		return nil, err
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 MiniMax-H3 视频服务（可能正在部署或离线）: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", readUpstreamError(resp.Body, resp.StatusCode))
	}

	videoBytes, err := io.ReadAll(io.LimitReader(resp.Body, 512<<20))
	if err != nil {
		return nil, fmt.Errorf("读取视频响应流失败: %w", err)
	}
	if len(videoBytes) == 0 {
		return nil, fmt.Errorf("上游返回空视频数据")
	}

	if in.SubtitleEnabled {
		if p.subtitles == nil {
			extraMeta["subtitle_status"] = "failed"
			extraMeta["subtitle_note"] = "未配置 CPU 字幕服务，已自动保留原始音视频"
		} else {
			p.tasks.SetCustomStage(taskID, "subtitling", "正在生成并烧录同步硬字幕（CPU）", "正在执行语音识别、校对与 FFmpeg 硬字幕压制…", 96)
			subRes, subErr := p.subtitles.Burn(ctx, videoBytes, in.SubtitleLangs, origPrompt)
			if subErr != nil {
				extraMeta["subtitle_status"] = "failed"
				extraMeta["subtitle_note"] = "硬字幕生成失败，已自动保留原始音视频: " + subErr.Error()
			} else if subRes.Status == "no_speech" {
				extraMeta["subtitle_status"] = "no_speech"
				extraMeta["subtitle_note"] = "未检测到有效人声对白，已保留原始无字幕音视频"
			} else if subRes.Status == "burned" && len(subRes.VideoBytes) > 0 {
				videoBytes = subRes.VideoBytes
				extraMeta["subtitle_status"] = "burned"
				extraMeta["subtitle_langs"] = subRes.Langs
				extraMeta["subtitle_count"] = subRes.CueCount
				extraMeta["subtitle_elapsed_ms"] = subRes.ElapsedMS
				if subRes.PreviewText != "" {
					extraMeta["subtitle_preview"] = subRes.PreviewText
				}
			}
		}
		p.tasks.UpdateParams(taskID, extraMeta)
		p.tasks.ClearCustomStage(taskID)
	}

	elapsedSec := time.Since(started).Seconds()
	metaParams := make(map[string]any, len(params)+len(extraMeta)+3)
	for k, v := range params {
		metaParams[k] = v
	}
	for k, v := range extraMeta {
		metaParams[k] = v
	}
	if inf := resp.Header.Get("X-Inference-Time-S"); inf != "" {
		metaParams["inference_time_s"] = inf
	}
	if mem := resp.Header.Get("X-Peak-Memory-MB"); mem != "" {
		metaParams["peak_memory_mb"] = mem
	}
	metaParams["elapsed_s"] = fmt.Sprintf("%.2f", elapsedSec)

	filename := makeFilename("h3vid_"+in.TaskType, "mp4")
	saved, err := p.store.Save("videos", filename, videoBytes, gallery.ItemMetadata{
		Prompt: origPrompt,
		Model:  "MiniMax-H3",
		Params: metaParams,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"item":             saved,
		"elapsed_s":        elapsedSec,
		"inference_time_s": resp.Header.Get("X-Inference-Time-S"),
		"peak_memory_mb":   resp.Header.Get("X-Peak-Memory-MB"),
		"request_id":       resp.Header.Get("X-Request-Id"),
	}, nil
}

func (p *VideoProxy) buildSyncRequest(ctx context.Context, in videoJobInput) (*http.Request, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	_ = mw.WriteField("prompt", in.Prompt)
	_ = mw.WriteField("fps", strconv.Itoa(in.FPS))
	_ = mw.WriteField("num_inference_steps", strconv.Itoa(in.Steps))
	_ = mw.WriteField("flow_shift", strconv.FormatFloat(in.FlowShift, 'f', -1, 64))

	if in.Width > 0 && in.Height > 0 {
		_ = mw.WriteField("width", strconv.Itoa(in.Width))
		_ = mw.WriteField("height", strconv.Itoa(in.Height))
	}
	if in.AspectRatio != "" {
		_ = mw.WriteField("aspect_ratio", in.AspectRatio)
	}
	if in.AspectRatio == "adaptive" || (in.Width == 0 && in.Height == 0 && in.ShortEdge > 0) {
		_ = mw.WriteField("short_edge", strconv.Itoa(in.ShortEdge))
	}
	if _, err := strconv.ParseInt(in.Seed, 10, 64); err == nil && in.Seed != "" {
		_ = mw.WriteField("seed", in.Seed)
	}

	extra := map[string]any{
		"task":             in.TaskType,
		"duration":         in.Duration,
		"audio_flow_shift": in.AudioFlowShift,
	}
	if in.TurboMode == "" || in.TurboMode == "none" {
		extra["sampler_mode"] = in.SamplerMode
	}
	if in.TaskType == "fl2va" && len(in.Refs) == 2 {
		extra["frame_indices"] = []int{0, -1}
	}
	extraJSON, _ := json.Marshal(extra)
	_ = mw.WriteField("extra_params", string(extraJSON))

	if loraPayload := p.resolveLora(in); loraPayload != nil {
		loraJSON, _ := json.Marshal(loraPayload)
		_ = mw.WriteField("lora", string(loraJSON))
	}
	if in.AudioRefURL != "" {
		audioJSON, _ := json.Marshal(map[string]string{"audio_url": in.AudioRefURL})
		_ = mw.WriteField("audio_reference", string(audioJSON))
	}

	if err := writeVideoRefFiles(mw, in.TaskType, in.Refs); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/videos/sync", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req, nil
}

func (p *VideoProxy) resolveLora(in videoJobInput) map[string]string {
	switch in.TurboMode {
	case "fl2v_4step":
		path := in.LoraPath
		if path == "" {
			path = p.turboFL2VPath
		}
		return map[string]string{"name": "turbo4", "local_path": path}
	case "ref2v_8step":
		path := in.LoraPath
		if path == "" {
			path = p.turboRef2VPath
		}
		return map[string]string{"name": "turbo8", "local_path": path}
	default:
		return nil
	}
}

func writeVideoRefFiles(mw *multipart.Writer, taskType string, refs []uploadedFile) error {
	if len(refs) == 0 || taskType == "t2va" {
		return nil
	}
	field := "input_reference"
	if len(refs) > 1 {
		field = "input_references"
	}
	for _, rf := range refs {
		part, err := createMediaPart(mw, field, rf.Name, rf.ContentType)
		if err != nil {
			return err
		}
		if _, err := part.Write(rf.Data); err != nil {
			return err
		}
	}
	return nil
}
