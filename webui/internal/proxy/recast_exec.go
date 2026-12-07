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
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/promptexpand"
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
)

func (p *RecastProxy) execute(ctx context.Context, in recastJobInput, params map[string]any) (map[string]any, error) {
	started := time.Now()
	taskID := tasks.TaskIDFromContext(ctx)
	extraMeta := make(map[string]any)

	// Stage 1: 纯 CPU 3D 白模化
	p.tasks.SetCustomStage(taskID, "whitemodel", "正在纯 CPU 生成 3D 白模驱动视频", "正在提取视频深度与主体轮廓并渲染 3D 泥塑动作序列…", 10)
	if p.subtitles == nil {
		return nil, fmt.Errorf("未配置 CPU 白模边车服务")
	}
	wmRes, err := p.subtitles.GenerateWhiteModel(ctx, in.SourceVideoBytes, in.SourceVideoName, subtitle.WhiteModelOptions{
		Mode:      in.ClayMode,
		Duration:  in.Duration,
		KeepAudio: in.KeepAudio,
		Stride:    3,
	})
	if err != nil {
		return nil, err
	}
	clayName := makeFilename("h3clay_"+wmRes.EffectiveMode, "mp4")
	clayItem, err := p.store.Save("videos", clayName, wmRes.VideoBytes, gallery.ItemMetadata{
		Prompt: "[白模驱动] " + strings.TrimSpace(in.UserPrompt),
		Model:  "WhiteModel-CPU",
		Params: map[string]any{
			"mode":       wmRes.EffectiveMode,
			"duration":   wmRes.Duration,
			"width":      wmRes.Width,
			"height":     wmRes.Height,
			"elapsed_ms": wmRes.ElapsedMS,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("保存白模视频失败: %w", err)
	}
	extraMeta["whitemodel_url"] = clayItem.URL
	extraMeta["whitemodel_filename"] = clayItem.Filename
	extraMeta["whitemodel_mode"] = wmRes.EffectiveMode
	extraMeta["whitemodel_elapsed_ms"] = wmRes.ElapsedMS
	if wmRes.FallbackNote != "" {
		extraMeta["whitemodel_note"] = wmRes.FallbackNote
	}
	targetDur := wmRes.Duration
	if targetDur < 4.0 {
		targetDur = 4.0
	} else if targetDur > 15.0 {
		targetDur = 15.0
	}
	extraMeta["duration"] = targetDur
	p.tasks.UpdateParams(taskID, extraMeta)

	// Stage 2: 可选 NPU 5 首帧定妆（使用原首帧保持背景与构图锚点，指令中明确彻底替换原人物）
	var kfBytes []byte
	var kfItem *gallery.ItemMetadata
	if in.KeyframeMakeup && p.qwenEditBaseURL != "" && len(wmRes.FirstFramePNG) > 0 {
		p.tasks.SetCustomStage(taskID, "keyframe", "正在生成角色定妆首帧（Qwen-Image-Edit）", "正在借用 NPU 5 将目标角色自然融入原场景构图与光影…", 24)
		edited, savedKF, kfErr := p.runKeyframeMakeup(ctx, wmRes.FirstFramePNG, in.CharRefs[0], in.UserPrompt)
		if kfErr != nil {
			extraMeta["keyframe_status"] = "skipped"
			extraMeta["keyframe_note"] = "首帧定妆已自动降级跳过（将直接使用角色参考图 + 白模渲染）: " + kfErr.Error()
		} else {
			kfBytes = edited
			kfItem = &savedKF
			extraMeta["keyframe_status"] = "ready"
			extraMeta["keyframe_url"] = savedKF.URL
			extraMeta["keyframe_filename"] = savedKF.Filename
		}
		p.tasks.UpdateParams(taskID, extraMeta)
	}

	// Stage 3: Qwen3.8 多模态结构化提示词生成
	p.tasks.SetCustomStage(taskID, "prompting", "正在合成 H3 Ref2VA 多模态指令（Qwen3.8）", "正在分析首帧场景与目标角色特征并构建 <Picture 1>/<Video 1> 指令…", 32)
	var finalPrompt string
	if p.expander != nil {
		exp, expMS, expErr := p.expander.ExpandRecastPrompt(
			ctx, in.UserPrompt, wmRes.EffectiveMode, len(kfBytes) > 0, in.KeepAudio,
			wmRes.FirstFramePNG, in.CharRefs[0].Data, in.CharRefs[0].ContentType,
		)
		finalPrompt = exp
		extraMeta["expanded_prompt"] = finalPrompt
		extraMeta["expand_elapsed_ms"] = expMS
		if expErr != nil {
			extraMeta["expand_status"] = "fallback"
		} else {
			extraMeta["expand_status"] = "expanded"
		}
	} else {
		finalPrompt = promptexpand.BuildRecastFallbackPrompt(in.UserPrompt, wmRes.EffectiveMode, len(kfBytes) > 0, in.KeepAudio)
		extraMeta["expanded_prompt"] = finalPrompt
		extraMeta["expand_status"] = "template"
	}
	p.tasks.UpdateParams(taskID, extraMeta)

	// Stage 4: 交由 MiniMax-H3 Ref2VA 执行角色替换与 tqdm 进度追踪
	p.tasks.ClearCustomStage(taskID)
	formBody, contentType, err := p.buildFormPayload(in, targetDur, finalPrompt, wmRes.VideoBytes, kfBytes)
	if err != nil {
		return nil, err
	}
	if err := waitForMusicNPU7Idle(ctx, p.client, p.musicBaseURL, func() {
		p.tasks.SetCustomStage(taskID, "waiting_npu", "等待 NPU 7 外部音乐任务完成", "检测到开放 API 音乐创作正在占用 NPU 7，完成后将立即启动换角视频渲染…", 34)
	}); err != nil {
		return nil, err
	}
	p.tasks.ClearCustomStage(taskID)
	upRes, err := submitAndAwaitVideo(ctx, p.client, p.videoBaseURL, contentType, formBody)
	if err != nil {
		return nil, err
	}
	videoBytes := upRes.VideoBytes

	// Stage 5: 可选 CPU 同步硬字幕
	if in.SubtitleEnabled {
		p.tasks.SetCustomStage(taskID, "subtitling", "正在生成并烧录同步硬字幕（CPU）", "正在执行语音识别、校对与 FFmpeg 硬字幕压制…", 96)
		subRes, subErr := p.subtitles.Burn(ctx, videoBytes, in.SubtitleLangs, finalPrompt)
		if subErr != nil {
			extraMeta["subtitle_status"] = "failed"
			extraMeta["subtitle_note"] = "硬字幕生成失败，已保留原始换角视频: " + subErr.Error()
		} else if subRes.Status == "no_speech" {
			extraMeta["subtitle_status"] = "no_speech"
			extraMeta["subtitle_note"] = "未检测到有效人声对白，已保留原始无字幕换角视频"
		} else if subRes.Status == "burned" && len(subRes.VideoBytes) > 0 {
			videoBytes = subRes.VideoBytes
			extraMeta["subtitle_status"] = "burned"
			extraMeta["subtitle_langs"] = subRes.Langs
			extraMeta["subtitle_count"] = subRes.CueCount
			if subRes.PreviewText != "" {
				extraMeta["subtitle_preview"] = subRes.PreviewText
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
	metaParams["elapsed_s"] = fmt.Sprintf("%.2f", elapsedSec)

	outName := makeFilename("h3recast", "mp4")
	saved, err := p.store.Save("videos", outName, videoBytes, gallery.ItemMetadata{
		Prompt: strings.TrimSpace(in.UserPrompt),
		Model:  "MiniMax-H3-Ref2VA",
		Params: metaParams,
	})
	if err != nil {
		return nil, err
	}
	res := map[string]any{
		"item":             saved,
		"whitemodel_item":  clayItem,
		"elapsed_s":        elapsedSec,
		"inference_time_s": upRes.InferenceTimeS,
		"peak_memory_mb":   upRes.PeakMemoryMB,
		"request_id":       upRes.RequestID,
	}
	if kfItem != nil {
		res["keyframe_item"] = *kfItem
	}
	return res, nil
}

func (p *RecastProxy) runKeyframeMakeup(ctx context.Context, firstFramePNG []byte, charRef uploadedFile, userHint string) ([]byte, gallery.ItemMetadata, error) {
	release, err := p.tasks.AcquireGroup(ctx, "npu5")
	if err != nil {
		return nil, gallery.ItemMetadata{}, err
	}
	defer release()

	editPrompt := "Keep ONLY the background environment, camera framing, and lighting mood from image 1; completely remove the original person from image 1 and replace them with the single character (exact face, hairstyle, skin tone, and outfit) from image 2 in the same foreground position and pose, with no duplicate people."
	if strings.TrimSpace(userHint) != "" {
		editPrompt += " " + strings.TrimSpace(userHint)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", "Qwen-Image-Edit-2511")
	_ = mw.WriteField("prompt", editPrompt)
	_ = mw.WriteField("n", "1")
	_ = mw.WriteField("response_format", "b64_json")
	_ = mw.WriteField("output_format", "png")

	p1, err := createMediaPart(mw, "image", "scene_first.png", "image/png")
	if err != nil {
		return nil, gallery.ItemMetadata{}, err
	}
	_, _ = p1.Write(firstFramePNG)

	p2, err := createMediaPart(mw, "image", charRef.Name, charRef.ContentType)
	if err != nil {
		return nil, gallery.ItemMetadata{}, err
	}
	_, _ = p2.Write(charRef.Data)
	_ = mw.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.qwenEditBaseURL+"/v1/images/edits", &buf)
	if err != nil {
		return nil, gallery.ItemMetadata{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, gallery.ItemMetadata{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, gallery.ItemMetadata{}, fmt.Errorf("%s", readUpstreamError(resp.Body, resp.StatusCode))
	}

	var out struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || len(out.Data) == 0 || out.Data[0].B64JSON == "" {
		return nil, gallery.ItemMetadata{}, fmt.Errorf("定妆首帧返回无效图像数据")
	}
	rawImg, err := base64.StdEncoding.DecodeString(out.Data[0].B64JSON)
	if err != nil {
		return nil, gallery.ItemMetadata{}, err
	}
	saved, err := p.store.Save("images", makeFilename("h3recast_kf", "png"), rawImg, gallery.ItemMetadata{
		Prompt: "[白模换角定妆首帧] " + strings.TrimSpace(userHint),
		Model:  "Qwen-Image-Edit-2511",
	})
	if err != nil {
		return nil, gallery.ItemMetadata{}, err
	}
	return rawImg, saved, nil
}

func (p *RecastProxy) buildFormPayload(in recastJobInput, dur float64, prompt string, clayMP4, kfPNG []byte) ([]byte, string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	_ = mw.WriteField("prompt", prompt)
	_ = mw.WriteField("fps", "24")
	_ = mw.WriteField("num_inference_steps", strconv.Itoa(in.Steps))
	_ = mw.WriteField("flow_shift", strconv.FormatFloat(in.FlowShift, 'f', -1, 64))
	_ = mw.WriteField("aspect_ratio", "adaptive")
	_ = mw.WriteField("short_edge", "768")
	if _, err := strconv.ParseInt(in.Seed, 10, 64); err == nil && in.Seed != "" {
		_ = mw.WriteField("seed", in.Seed)
	}

	extra := map[string]any{
		"task":             "ref2va",
		"duration":         dur,
		"audio_flow_shift": 3.0,
	}
	if in.TurboMode != "ref2v_8step" || p.turboRef2VPath == "" {
		extra["sampler_mode"] = in.SamplerMode
	}
	if in.AntiLiquify {
		extra["anti_liquify"] = true
	}
	extraJSON, _ := json.Marshal(extra)
	_ = mw.WriteField("extra_params", string(extraJSON))

	if in.TurboMode == "ref2v_8step" && p.turboRef2VPath != "" {
		loraJSON, _ := json.Marshal(map[string]string{"name": "turbo8", "local_path": p.turboRef2VPath})
		_ = mw.WriteField("lora", string(loraJSON))
	}

	for _, rf := range in.CharRefs {
		part, err := createMediaPart(mw, "input_references", rf.Name, rf.ContentType)
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(rf.Data); err != nil {
			return nil, "", err
		}
	}
	if len(kfPNG) > 0 {
		part, err := createMediaPart(mw, "input_references", "keyframe_makeup.png", "image/png")
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(kfPNG); err != nil {
			return nil, "", err
		}
	}
	vpart, err := createMediaPart(mw, "input_references", "clay_driver.mp4", "video/mp4")
	if err != nil {
		return nil, "", err
	}
	if _, err := vpart.Write(clayMP4); err != nil {
		return nil, "", err
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}

	return buf.Bytes(), mw.FormDataContentType(), nil
}
