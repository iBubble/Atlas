package proxy

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/promptexpand"
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
)

func (p *MTVProxy) execute(ctx context.Context, in mtvJobInput, params map[string]any) (map[string]any, error) {
	started := time.Now()
	taskID := tasks.TaskIDFromContext(ctx)
	perClipSec := estimateMTVClipSec(in)

	if (in.VoiceID != "" || len(in.VoiceAudio) > 0) && p.voiceClone != nil {
		vid, vname, cleanup, err := resolveOrLearnVoice(
			ctx, p.voiceClone, p.tasks,
			in.VoiceID, in.VoiceName, in.VoiceAudio, in.VoiceFileName, in.SaveVoice,
		)
		if err != nil {
			return nil, err
		}
		if cleanup != nil {
			defer cleanup()
		}
		initETA := estimateAudioCloneETA(len(in.AudioBytes), true, in.VoiceSteps)
		p.tasks.SetCustomStageWithETA(taskID, "cloning",
			fmt.Sprintf("正在将 MTV 歌曲人声克隆为「%s」", vname),
			"正在用 Demucs 分离原曲人声与伴奏，并用 Seed-VC 转换目标音色…", 4, initETA)
		stopPoller := startVoiceCloneProgressPoller(ctx, p.voiceClone, p.tasks, taskID, 4, 13)
		conv, convErr := p.voiceClone.ConvertSong(ctx, in.AudioBytes, firstNonEmpty(in.AudioName, "mtv_src.flac"), vid, "flac", in.VoiceAutoPitch, in.VoiceSteps)
		stopPoller()
		if convErr != nil {
			return nil, convErr
		}
		in.AudioBytes = conv.AudioBytes
		in.AudioName = "cloned_" + strings.TrimSuffix(firstNonEmpty(in.AudioName, "song"), filepath.Ext(in.AudioName)) + ".flac"
		if conv.DurationS > 0 {
			in.SongDurationS = conv.DurationS
		}
		p.tasks.UpdateParams(taskID, map[string]any{
			"voice_id":          vid,
			"voice_name":        firstNonEmpty(conv.VoiceName, vname),
			"voice_pitch_shift": conv.PitchShift,
		})
	}

	segments := append([]promptexpand.MTVSegmentPlan(nil), in.Segments...)
	if len(segments) == 0 && len(in.ScenePrompts) > 0 {
		for idx, sp := range in.ScenePrompts {
			segments = append(segments, promptexpand.MTVSegmentPlan{
				Section:  fmt.Sprintf("第 %d 段", idx+1),
				Duration: in.ClipDuration,
				Prompt:   sp,
			})
		}
	}
	if len(segments) == 0 || (len(segments) < in.ClipCount && !in.CoverFullSong) {
		estCount := in.ClipCount
		if estCount <= 0 {
			estCount = 4
		}
		p.tasks.SetCustomStageWithETA(taskID, "encoding", "Qwen3.8-27B 正在按歌词策划 MTV 分段脚本",
			"正在根据歌曲歌词段落与时长生成逐段电影级分镜提示词…", 5, estCount*perClipSec+25)
		var gen []promptexpand.MTVSegmentPlan
		if p.expander != nil {
			gen, _, _ = p.expander.GenerateLyricMTVStoryboard(ctx, promptexpand.MTVStoryboardRequest{
				Style:         in.Style,
				Lyrics:        in.Lyrics,
				Theme:         in.Theme,
				VideoMode:     in.VideoMode,
				SongDurationS: in.SongDurationS,
				ClipCount:     in.ClipCount,
				ClipDuration:  in.ClipDuration,
				CoverFullSong: in.CoverFullSong,
				LipSync:       in.LipSync,
			})
		}
		for _, g := range gen {
			if len(segments) >= 24 {
				break
			}
			segments = append(segments, g)
		}
		for len(segments) < max(1, in.ClipCount) {
			segments = append(segments, promptexpand.MTVSegmentPlan{
				Section:  fmt.Sprintf("第 %d 段", len(segments)+1),
				Duration: in.ClipDuration,
				Prompt:   "Photorealistic cinematic atmospheric music video shot inspired by " + firstNonEmpty(in.Style, in.Theme, "emotional song") + ", smooth camera motion, dramatic lighting, 35mm film optics.",
			})
		}
	}
	clipCount := len(segments)
	scenes := make([]string, 0, clipCount)
	for _, seg := range segments {
		scenes = append(scenes, seg.Prompt)
	}
	p.tasks.UpdateParams(taskID, map[string]any{"clip_count": clipCount, "segments": segments})

	perClipRefs := make([][]uploadedFile, clipCount)
	if in.VideoMode != "t2va" {
		if len(in.Refs) > 0 {
			for i := 0; i < clipCount; i++ {
				perClipRefs[i] = in.Refs
			}
		} else if in.AutoKeyframes {
			if p.zImageBaseURL == "" {
				return nil, fmt.Errorf("未配置 Z-Image-Turbo 地址，无法自动生成 MTV 视觉参考图")
			}
			keyCount := clipCount
			if in.VideoMode == "ref2va" {
				keyCount = 1
			}
			genRefs := make([]uploadedFile, 0, keyCount)
			for i := 0; i < keyCount; i++ {
				p.tasks.SetCustomStageWithETA(taskID, "encoding",
					fmt.Sprintf("Z-Image-Turbo 正在绘制第 %d/%d 张 MTV 关键帧（NPU 5）", i+1, keyCount),
					"等待 NPU 5 信号量并生成参考图…", 8+i*3, (keyCount-i)*5+clipCount*perClipSec+20)
				imgFile, err := p.generateKeyframeImage(ctx, scenes[i], in.AspectRatio, i)
				if err != nil {
					return nil, err
				}
				genRefs = append(genRefs, imgFile)
			}
			for i := 0; i < clipCount; i++ {
				if in.VideoMode == "ref2va" {
					perClipRefs[i] = []uploadedFile{genRefs[0]}
				} else {
					perClipRefs[i] = []uploadedFile{genRefs[i]}
				}
			}
		}
	}

	var clipCacheDir string
	if p.store != nil && taskID != "" {
		clipCacheDir = filepath.Join(p.store.BaseDir(), ".mtv_cache", taskID)
	}
	clipMP4s := make([][]byte, 0, clipCount)
	for i, seg := range segments {
		segDur := seg.Duration
		if segDur < 4 || segDur > 15 {
			segDur = in.ClipDuration
		}
		pct := 14 + (i*72)/clipCount
		remETA := (clipCount-i)*perClipSec + 20
		secNote := seg.Section
		if secNote == "" {
			secNote = fmt.Sprintf("第 %d 段", i+1)
		}
		p.tasks.SetCustomStageWithETA(taskID, "diffusing",
			fmt.Sprintf("MiniMax-H3 正在渲染 MTV %s（%d / %d 镜 · %s）", secNote, i+1, clipCount, strings.ToUpper(in.VideoMode)),
			fmt.Sprintf("正在生成 %.0fs %s 视频片段 · 预计剩余 %s", segDur, in.AspectRatio, formatSimpleDur(remETA)),
			pct, remETA)
		if err := waitForMusicNPU7Idle(ctx, p.client, p.musicBaseURL, func() {
			p.tasks.SetCustomStageWithETA(taskID, "waiting_npu",
				fmt.Sprintf("等待 NPU 7 外部音乐任务释放后渲染第 %d/%d 镜", i+1, clipCount),
				"检测到开放 API 音乐创作正在占用 NPU 7，完成后将立即恢复 MTV 渲染…",
				pct, remETA)
		}); err != nil {
			return nil, err
		}
		stopWatcher := p.startMTVClipProgressWatcher(ctx, taskID, in, secNote, segDur, i, clipCount, perClipSec)
		mp4, callErr := p.callMiniMaxH3Clip(ctx, in, seg.Prompt, segDur, perClipRefs[i], i)
		stopWatcher()
		if callErr != nil {
			return nil, fmt.Errorf("第 %d 段 MTV 视频生成失败: %w", i+1, callErr)
		}
		if clipCacheDir != "" {
			if os.MkdirAll(clipCacheDir, 0o755) == nil {
				_ = os.WriteFile(filepath.Join(clipCacheDir, fmt.Sprintf("clip_%02d.mp4", i+1)), mp4, 0o644)
			}
		}
		clipMP4s = append(clipMP4s, mp4)
	}

	if p.subtitles == nil {
		return nil, fmt.Errorf("未配置 CPU FFmpeg MTV 合成边车服务")
	}
	var vocalsBytes []byte
	if in.LipSync && p.voiceClone != nil {
		p.tasks.SetCustomStageWithETA(taskID, "decoding", "正在分离歌曲纯净人声以便 AI 对口型（CPU）",
			"正在使用 Demucs 剥离伴奏提取纯净人声干声…", 86, 20)
		if vb, vErr := p.voiceClone.SeparateVocals(ctx, in.AudioBytes, firstNonEmpty(in.AudioName, "song.flac")); vErr == nil && len(vb) > 0 {
			vocalsBytes = vb
		}
	}
	stageTitle := "正在将 MiniMax-H3 画面与 YuE2 歌曲合成为 MTV（CPU）"
	stageDetail := "正在剥离视频原声、拼接转场并混入 48kHz 歌曲音轨…"
	composeETA := 20
	if in.LipSync {
		stageTitle = "正在执行 AI 人物口型同步并合成 MTV（CPU）"
		stageDetail = "正在依次完成视频拼接、逐帧 AI 口型对齐、歌词压制与混音…"
		composeETA = max(45, clipCount*20)
	}
	p.tasks.SetCustomStageWithETA(taskID, "decoding", stageTitle, stageDetail, 90, composeETA)
	compRes, err := p.subtitles.ComposeMTV(ctx, in.AudioBytes, in.AudioName, clipMP4s, subtitle.MTVComposeOptions{
		DurationMode:  in.DurationMode,
		Transition:    in.Transition,
		BurnLyrics:    in.BurnLyrics,
		Lyrics:        in.Lyrics,
		SubtitleStyle: in.SubtitleStyle,
		LipSync:       in.LipSync,
		VocalsBytes:   vocalsBytes,
		VocalsName:    "vocals.wav",
	})
	if err != nil {
		return nil, err
	}

	elapsedSec := time.Since(started).Seconds()
	metaParams := make(map[string]any, len(params)+8)
	for k, v := range params {
		metaParams[k] = v
	}
	metaParams["kind"] = "mtv"
	metaParams["clip_count"] = clipCount
	metaParams["scene_prompts"] = scenes
	metaParams["segments"] = segments
	metaParams["mtv_duration_s"] = compRes.DurationS
	metaParams["timeline_segments"] = compRes.TimelineSegments
	metaParams["cue_count"] = compRes.CueCount
	metaParams["lipsync_frames"] = compRes.LipSyncFrames
	metaParams["elapsed_s"] = fmt.Sprintf("%.2f", elapsedSec)

	filename := makeFilename("mtv_"+in.VideoMode, "mp4")
	saved, err := p.store.Save("videos", filename, compRes.VideoBytes, gallery.ItemMetadata{
		Prompt:    firstNonEmpty(in.Style, in.Theme, "MTV 音乐视频 · "+in.AudioName),
		Model:     "YuE2-3B + MiniMax-H3",
		Style:     in.Style,
		Lyrics:    in.Lyrics,
		DurationS: compRes.DurationS,
		Params:    metaParams,
	})
	if err != nil {
		return nil, err
	}
	if clipCacheDir != "" {
		_ = os.RemoveAll(clipCacheDir)
	}
	return map[string]any{
		"item":              saved,
		"scene_prompts":     scenes,
		"segments":          segments,
		"duration_s":        compRes.DurationS,
		"clip_count":        compRes.ClipCount,
		"timeline_segments": compRes.TimelineSegments,
		"cue_count":         compRes.CueCount,
		"lipsync_frames":    compRes.LipSyncFrames,
		"elapsed_s":         elapsedSec,
	}, nil
}

func estimateMTVClipSec(in mtvJobInput) int {
	base := 450
	if in.VideoMode == "fl2va" && in.TurboMode == "fl2v_4step" {
		base = 160
	} else if in.VideoMode == "ref2va" && in.TurboMode == "ref2v_8step" {
		base = 300
	}
	if in.ClipDuration > 10 {
		base = int(float64(base) * (in.ClipDuration / 10.0))
	}
	if in.AntiLiquify {
		base = int(float64(base) * 1.35)
	}
	return base
}

func expectedMTVClipStepRange(in mtvJobInput) (int, int) {
	if in.VideoMode == "fl2va" && in.TurboMode == "fl2v_4step" {
		return 3, 7
	}
	if in.VideoMode == "ref2va" && in.TurboMode == "ref2v_8step" {
		return 6, 12
	}
	return 15, 28
}

func (p *MTVProxy) startMTVClipProgressWatcher(
	ctx context.Context,
	taskID string,
	in mtvJobInput,
	secNote string,
	segDur float64,
	clipIdx, clipCount, perClipSec int,
) func() {
	if p.tasks == nil || taskID == "" || clipCount <= 0 {
		return func() {}
	}
	logOff := p.tasks.CurrentLogSize("video")
	clipStarted := time.Now()
	basePct := 14 + (clipIdx*72)/clipCount
	nextPct := 14 + ((clipIdx+1)*72)/clipCount
	remOthers := max(0, clipCount-clipIdx-1)*perClipSec + 20
	minSteps, maxSteps := expectedMTVClipStepRange(in)

	done := make(chan struct{})
	var once sync.Once
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-ticker.C:
			}
			clipElapsed := max(1, int(time.Since(clipStarted).Seconds()))
			step, total, rate, etaSec, found := p.tasks.ProbeLogProgress("video", logOff)
			if found && total >= minSteps && total <= maxSteps && total > 0 {
				pct := basePct + (step*(nextPct-basePct))/total
				if pct >= nextPct {
					pct = nextPct - 1
				}
				totalETA := remOthers
				if etaSec >= 0 {
					totalETA += etaSec
				}
				p.tasks.SetCustomStageWithETA(taskID, "diffusing",
					fmt.Sprintf("MiniMax-H3 正在渲染 MTV %s（%d / %d 镜 · 第 %d/%d 步）", secNote, clipIdx+1, clipCount, step, total),
					fmt.Sprintf("单镜 %.0fs %s · 步速 %s · 本镜已耗时 %s", segDur, in.AspectRatio, rate, formatSimpleDur(clipElapsed)),
					pct, totalETA)
			} else {
				remThis := max(30, perClipSec-clipElapsed)
				p.tasks.SetCustomStageWithETA(taskID, "diffusing",
					fmt.Sprintf("MiniMax-H3 正在渲染 MTV %s（%d / %d 镜 · %s）", secNote, clipIdx+1, clipCount, strings.ToUpper(in.VideoMode)),
					fmt.Sprintf("第 %d/%d 镜（%.0fs %s）正在上游引擎排队或编码中，本镜已等待 %s…", clipIdx+1, clipCount, segDur, in.AspectRatio, formatSimpleDur(clipElapsed)),
					basePct, remOthers+remThis)
			}
		}
	}()
	return func() {
		once.Do(func() {
			close(done)
			wg.Wait()
		})
	}
}

func formatSimpleDur(sec int) string {
	if sec < 60 {
		return fmt.Sprintf("%d秒", sec)
	}
	return fmt.Sprintf("%d分%d秒", sec/60, sec%60)
}

func (p *MTVProxy) generateKeyframeImage(ctx context.Context, prompt, aspectRatio string, idx int) (uploadedFile, error) {
	release, err := p.tasks.AcquireGroup(ctx, "npu5")
	if err != nil {
		return uploadedFile{}, err
	}
	defer release()

	size := "1024x576"
	switch aspectRatio {
	case "9:16":
		size = "576x1024"
	case "1:1":
		size = "1024x1024"
	}
	reqBody := map[string]any{
		"model":               "Z-Image-Turbo",
		"prompt":              prompt,
		"n":                   1,
		"size":                size,
		"response_format":     "b64_json",
		"output_format":       "png",
		"num_inference_steps": 9,
		"guidance_scale":      0.0,
	}
	raw, _ := json.Marshal(reqBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.zImageBaseURL+"/v1/images/generations", bytes.NewReader(raw))
	if err != nil {
		return uploadedFile{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return uploadedFile{}, fmt.Errorf("Z-Image-Turbo 生成关键帧失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return uploadedFile{}, fmt.Errorf("%s", readUpstreamError(resp.Body, resp.StatusCode))
	}
	var out struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&out); err != nil || len(out.Data) == 0 {
		return uploadedFile{}, fmt.Errorf("解析 Z-Image-Turbo 关键帧响应失败")
	}
	imgBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(out.Data[0].B64JSON))
	if err != nil || len(imgBytes) == 0 {
		return uploadedFile{}, fmt.Errorf("Z-Image-Turbo 关键帧图像解码失败")
	}
	return uploadedFile{
		Name:        fmt.Sprintf("mtv_keyframe_%d.png", idx+1),
		ContentType: "image/png",
		Data:        imgBytes,
	}, nil
}

func (p *MTVProxy) callMiniMaxH3Clip(ctx context.Context, in mtvJobInput, scenePrompt string, clipDur float64, refs []uploadedFile, clipIdx int) ([]byte, error) {
	if p.videoBaseURL == "" {
		return nil, fmt.Errorf("未配置 MiniMax-H3 视频服务地址")
	}
	if clipDur < 4 || clipDur > 15 {
		clipDur = in.ClipDuration
	}
	steps := 21
	flowShift := 12.0
	var loraPayload map[string]string
	if in.VideoMode == "fl2va" && in.TurboMode == "fl2v_4step" && p.turboFL2VPath != "" {
		steps = 5
		flowShift = 6.0
		loraPayload = map[string]string{"name": "turbo4", "local_path": p.turboFL2VPath}
	} else if in.VideoMode == "ref2va" && in.TurboMode == "ref2v_8step" && p.turboRef2VPath != "" {
		steps = 9
		flowShift = 6.0
		loraPayload = map[string]string{"name": "turbo8", "local_path": p.turboRef2VPath}
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("prompt", scenePrompt)
	_ = mw.WriteField("fps", "24")
	_ = mw.WriteField("num_inference_steps", strconv.Itoa(steps))
	_ = mw.WriteField("flow_shift", strconv.FormatFloat(flowShift, 'f', -1, 64))
	_ = mw.WriteField("aspect_ratio", in.AspectRatio)
	_ = mw.WriteField("short_edge", "768")
	if baseSeed, err := strconv.ParseInt(in.Seed, 10, 64); err == nil && baseSeed > 0 {
		_ = mw.WriteField("seed", strconv.FormatInt(baseSeed+int64(clipIdx), 10))
	}

	extra := map[string]any{
		"task":             in.VideoMode,
		"duration":         clipDur,
		"audio_flow_shift": 3.0,
	}
	if loraPayload == nil {
		extra["sampler_mode"] = "res_multistep"
	}
	if in.AntiLiquify {
		extra["anti_liquify"] = true
	}
	if in.VideoMode == "fl2va" && len(refs) == 2 {
		extra["frame_indices"] = []int{0, -1}
	}
	extraJSON, _ := json.Marshal(extra)
	_ = mw.WriteField("extra_params", string(extraJSON))
	if loraPayload != nil {
		loraJSON, _ := json.Marshal(loraPayload)
		_ = mw.WriteField("lora", string(loraJSON))
	}
	if err := writeVideoRefFiles(mw, in.VideoMode, refs); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	res, err := submitAndAwaitVideo(ctx, p.client, p.videoBaseURL, mw.FormDataContentType(), buf.Bytes())
	if err != nil {
		return nil, err
	}
	return res.VideoBytes, nil
}
