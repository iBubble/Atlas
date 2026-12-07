package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"strconv"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/loras"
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
		expandInput := origPrompt
		if in.LipSync {
			expandInput += "\n（镜头与构图要求：主体人物保持正面或微侧中近景面朝镜头清晰开口说话或演唱，嘴唇动作清晰可见且下半脸无话筒或手部遮挡）"
		}
		expanded, expMS, err := p.expander.Expand(ctx, expandInput, "video", len(in.Refs))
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

	formBody, contentType, err := p.buildFormPayload(in)
	if err != nil {
		return nil, err
	}

	if err := waitForMusicNPU7Idle(ctx, p.client, p.musicBaseURL, func() {
		p.tasks.SetCustomStage(taskID, "waiting_npu", "等待 NPU 7 外部音乐任务完成", "检测到开放 API 音乐创作正在占用 NPU 7，完成后将立即启动视频渲染…", 4)
	}); err != nil {
		return nil, err
	}
	p.tasks.ClearCustomStage(taskID)

	upRes, err := submitAndAwaitVideo(ctx, p.client, p.baseURL, contentType, formBody)
	if err != nil {
		return nil, err
	}
	return p.finalizeVideoResult(ctx, taskID, started, in.TaskType, origPrompt, in.LipSync, in.SubtitleEnabled, in.SubtitleLangs, params, extraMeta, upRes)
}

// finalizeVideoResult 统一执行视频 AI 对口型、硬字幕烧录、画廊落盘归档与响应元数据组装。
func (p *VideoProxy) finalizeVideoResult(
	ctx context.Context,
	taskID string,
	started time.Time,
	taskType, origPrompt string,
	lipSync, subtitleEnabled bool,
	subtitleLangs []string,
	params, extraMeta map[string]any,
	upRes upstreamVideoResult,
) (map[string]any, error) {
	videoBytes := upRes.VideoBytes
	if extraMeta == nil {
		extraMeta = map[string]any{"original_prompt": origPrompt}
	}

	if lipSync {
		if p.subtitles == nil {
			extraMeta["lipsync_status"] = "failed"
			extraMeta["lipsync_note"] = "未配置 CPU 对口型边车服务，已自动保留原始音视频"
		} else {
			var vocalsBytes []byte
			if p.voiceClone != nil {
				p.tasks.SetCustomStage(taskID, "lipsync_sep", "正在分离视频人声干声以便 AI 对口型（CPU）", "正在使用 Demucs 剥离背景音并提取清晰人声…", 92)
				if vb, vErr := p.voiceClone.SeparateVocals(ctx, videoBytes, "video.mp4"); vErr == nil && len(vb) > 0 {
					vocalsBytes = vb
				}
			}
			p.tasks.SetCustomStage(taskID, "lipsyncing", "正在执行 AI 人物口型同步（CPU）", "正在逐帧追踪主角人脸并用 Wav2Lip + GFPGAN 对齐唇形动作…", 94)
			lipRes, lipErr := p.subtitles.LipSyncVideo(ctx, videoBytes, vocalsBytes, "vocals.wav")
			if lipErr != nil {
				extraMeta["lipsync_status"] = "failed"
				extraMeta["lipsync_note"] = "AI 对口型处理失败，已自动保留原始音视频: " + lipErr.Error()
			} else if lipRes.Status == "no_face_or_speech" {
				extraMeta["lipsync_status"] = "no_face_or_speech"
				extraMeta["lipsync_note"] = firstNonEmpty(lipRes.Message, "未检测到清晰可对齐的人脸或有效人声，已保留原始音视频")
			} else if lipRes.Status == "synced" && len(lipRes.VideoBytes) > 0 {
				videoBytes = lipRes.VideoBytes
				extraMeta["lipsync_status"] = "synced"
				extraMeta["lipsync_frames"] = lipRes.SyncedFrames
				extraMeta["lipsync_elapsed_ms"] = lipRes.ElapsedMS
			}
		}
		p.tasks.UpdateParams(taskID, extraMeta)
		p.tasks.ClearCustomStage(taskID)
	}

	if subtitleEnabled {
		if p.subtitles == nil {
			extraMeta["subtitle_status"] = "failed"
			extraMeta["subtitle_note"] = "未配置 CPU 字幕服务，已自动保留原始音视频"
		} else {
			p.tasks.SetCustomStage(taskID, "subtitling", "正在生成并烧录同步硬字幕（CPU）", "正在执行语音识别、校对与 FFmpeg 硬字幕压制…", 96)
			subRes, subErr := p.subtitles.Burn(ctx, videoBytes, subtitleLangs, origPrompt)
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
	if upRes.InferenceTimeS != "" {
		metaParams["inference_time_s"] = upRes.InferenceTimeS
	}
	if upRes.PeakMemoryMB != "" {
		metaParams["peak_memory_mb"] = upRes.PeakMemoryMB
	}
	metaParams["elapsed_s"] = fmt.Sprintf("%.2f", elapsedSec)

	if taskType == "" {
		taskType = "t2va"
	}
	filename := makeFilename("h3vid_"+taskType, "mp4")
	saved, err := p.store.Save("videos", filename, videoBytes, gallery.ItemMetadata{
		Prompt: origPrompt,
		Model:  "MiniMax-H3",
		Params: metaParams,
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"item":             saved,
		"elapsed_s":        elapsedSec,
		"inference_time_s": upRes.InferenceTimeS,
		"peak_memory_mb":   upRes.PeakMemoryMB,
		"request_id":       upRes.RequestID,
	}
	if lf, ok := extraMeta["lipsync_frames"]; ok {
		out["lipsync_frames"] = lf
	}
	return out, nil
}

func (p *VideoProxy) buildFormPayload(in videoJobInput) ([]byte, string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	_ = mw.WriteField("prompt", in.Prompt)
	fps := in.FPS
	if fps != minimaxH3FixedFPS {
		fps = minimaxH3FixedFPS
	}
	_ = mw.WriteField("fps", strconv.Itoa(fps))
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
	if in.AntiLiquify {
		extra["anti_liquify"] = true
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
		return nil, "", err
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}

	return buf.Bytes(), mw.FormDataContentType(), nil
}

func (p *VideoProxy) resolveLora(in videoJobInput) map[string]any {
	if in.Lora != nil && in.Lora.Spec.Kind != "turbo" {
		return buildLoraUpstreamPayload(in.Lora)
	}
	switch in.TurboMode {
	case "fl2v_4step":
		path := in.LoraPath
		if path == "" && in.Lora != nil {
			path = loras.EffectiveLocalPath(in.Lora.Spec)
		}
		if path == "" {
			path = p.turboFL2VPath
		}
		return map[string]any{"name": "turbo4", "local_path": path}
	case "ref2v_8step":
		path := in.LoraPath
		if path == "" && in.Lora != nil {
			path = loras.EffectiveLocalPath(in.Lora.Spec)
		}
		if path == "" {
			path = p.turboRef2VPath
		}
		return map[string]any{"name": "turbo8", "local_path": path}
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
