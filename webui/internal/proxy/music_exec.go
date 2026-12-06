package proxy

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/tasks"
)

func (p *MusicProxy) forwardJSONResponse(w http.ResponseWriter, req *http.Request, connErrPrefix string) {
	resp, err := p.syncClient.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": fmt.Sprintf("%s（可能正在部署或离线）: %v", connErrPrefix, err)})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		statusCode := http.StatusBadGateway
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			statusCode = resp.StatusCode
		}
		writeJSON(w, statusCode, map[string]any{"error": readUpstreamError(resp.Body, resp.StatusCode)})
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "读取上游响应失败: " + err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (p *MusicProxy) parseSubmitRequest(w http.ResponseWriter, r *http.Request) (musicJobInput, error) {
	in := musicJobInput{
		Model:            "YuE2-3B",
		CoT:              "full",
		OutputFormat:     "flac",
		SaveVoice:        true,
		VoiceAutoPitch:   true,
		VoiceSteps:       16,
		MTVVideoMode:     "t2va",
		MTVAspectRatio:   "16:9",
		MTVTransition:    "crossfade",
		MTVBurnLyrics:    true,
		MTVSubtitleStyle: "classic",
		MTVCoverFullSong: true,
		MTVClipDuration:  15.0,
		MTVAutoKeyframes: true,
	}
	uploadLimit := max(p.maxBytes, 100<<20)
	r.Body = http.MaxBytesReader(w, r.Body, uploadLimit)

	var body struct {
		Model            string   `json:"model"`
		Style            string   `json:"style"`
		Lyrics           string   `json:"lyrics"`
		ABC              string   `json:"abc"`
		CoT              string   `json:"cot"`
		Format           string   `json:"format"`
		OutputFormat     string   `json:"output_format"`
		AudioFormat      string   `json:"audio_format"`
		ResponseFormat   string   `json:"response_format"`
		Seed             any      `json:"seed"`
		CfgScale         *float64 `json:"cfg_scale"`
		Temperature      *float64 `json:"temperature"`
		TopP             *float64 `json:"top_p"`
		MaxNewTokens     *int     `json:"max_new_tokens"`
		VoiceID          string   `json:"voice_id"`
		VoiceName        string   `json:"voice_name"`
		SaveVoice        *bool    `json:"save_voice"`
		VoiceAutoPitch   *bool    `json:"voice_auto_pitch"`
		VoiceSteps       *int     `json:"voice_steps"`
		SourceMode       string   `json:"source_mode"`
		SceneSummary     string   `json:"scene_summary"`
		AutoMTV          *bool    `json:"auto_mtv"`
		MTVVideoMode     string   `json:"mtv_video_mode"`
		MTVAspectRatio   string   `json:"mtv_aspect_ratio"`
		MTVTransition    string   `json:"mtv_transition"`
		MTVBurnLyrics    *bool    `json:"mtv_burn_lyrics"`
		MTVSubtitleStyle string   `json:"mtv_subtitle_style"`
		MTVCoverFullSong *bool    `json:"mtv_cover_full_song"`
		MTVClipDuration  *float64 `json:"mtv_clip_duration"`
		MTVAutoKeyframes *bool    `json:"mtv_auto_keyframes"`
		MTVTurbo         string   `json:"mtv_turbo"`
		MTVAntiLiquify   *bool    `json:"mtv_anti_liquify"`
		MTVLipSync       *bool    `json:"mtv_lip_sync"`
		MTVTheme         string   `json:"mtv_theme"`
		MTVRefGallery    []string `json:"mtv_ref_gallery"`
	}
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			return in, fmt.Errorf("表单解析失败或超出上传限制: %w", err)
		}
		if rawPayload := strings.TrimSpace(r.FormValue("payload")); rawPayload != "" {
			if err := json.Unmarshal([]byte(rawPayload), &body); err != nil {
				return in, fmt.Errorf("请求参数 JSON 格式错误: %w", err)
			}
		} else {
			body.Model = r.FormValue("model")
			body.Style = r.FormValue("style")
			body.Lyrics = r.FormValue("lyrics")
			body.ABC = r.FormValue("abc")
			body.CoT = r.FormValue("cot")
			body.Format = r.FormValue("format")
			body.OutputFormat = r.FormValue("output_format")
			body.VoiceID = r.FormValue("voice_id")
			body.VoiceName = r.FormValue("voice_name")
		}
		if sv := strings.TrimSpace(r.FormValue("save_voice")); sv != "" {
			b := parseBoolForm(sv)
			body.SaveVoice = &b
		}
		if ap := strings.TrimSpace(r.FormValue("voice_auto_pitch")); ap != "" {
			b := parseBoolForm(ap)
			body.VoiceAutoPitch = &b
		}
		if vs, err := strconv.Atoi(strings.TrimSpace(r.FormValue("voice_steps"))); err == nil {
			body.VoiceSteps = &vs
		}
		if files, err := readMultipartFilesWithLimit(r, "voice_audio", 1, uploadLimit); err != nil {
			return in, err
		} else if len(files) > 0 {
			in.VoiceAudio = files[0].Data
			in.VoiceAudioName = files[0].Name
		}
		if mfiles, err := readMultipartFilesWithLimit(r, "mtv_refs", 2, uploadLimit); err != nil {
			return in, err
		} else if len(mfiles) > 0 {
			in.MTVRefs = mfiles
		}
		if len(r.MultipartForm.Value["mtv_ref_gallery"]) > 0 {
			body.MTVRefGallery = append(body.MTVRefGallery, r.MultipartForm.Value["mtv_ref_gallery"]...)
		}
		if rawSM := strings.TrimSpace(r.FormValue("source_mode")); rawSM != "" && body.SourceMode == "" {
			body.SourceMode = rawSM
		}
		if rawSS := strings.TrimSpace(r.FormValue("scene_summary")); rawSS != "" && body.SceneSummary == "" {
			body.SceneSummary = rawSS
		}
		if rawAuto := strings.TrimSpace(r.FormValue("auto_mtv")); rawAuto != "" && body.AutoMTV == nil {
			b := parseBoolForm(rawAuto)
			body.AutoMTV = &b
		}
		if v := strings.TrimSpace(r.FormValue("mtv_video_mode")); v != "" && body.MTVVideoMode == "" {
			body.MTVVideoMode = v
		}
		if v := strings.TrimSpace(r.FormValue("mtv_aspect_ratio")); v != "" && body.MTVAspectRatio == "" {
			body.MTVAspectRatio = v
		}
		if v := strings.TrimSpace(r.FormValue("mtv_transition")); v != "" && body.MTVTransition == "" {
			body.MTVTransition = v
		}
		if v := strings.TrimSpace(r.FormValue("mtv_burn_lyrics")); v != "" && body.MTVBurnLyrics == nil {
			b := parseBoolForm(v)
			body.MTVBurnLyrics = &b
		}
		if v := strings.TrimSpace(r.FormValue("mtv_subtitle_style")); v != "" && body.MTVSubtitleStyle == "" {
			body.MTVSubtitleStyle = v
		}
		if v := strings.TrimSpace(r.FormValue("mtv_cover_full_song")); v != "" && body.MTVCoverFullSong == nil {
			b := parseBoolForm(v)
			body.MTVCoverFullSong = &b
		}
		if v, err := strconv.ParseFloat(strings.TrimSpace(r.FormValue("mtv_clip_duration")), 64); err == nil && body.MTVClipDuration == nil {
			body.MTVClipDuration = &v
		}
		if v := strings.TrimSpace(r.FormValue("mtv_auto_keyframes")); v != "" && body.MTVAutoKeyframes == nil {
			b := parseBoolForm(v)
			body.MTVAutoKeyframes = &b
		}
		if v := strings.TrimSpace(r.FormValue("mtv_turbo")); v != "" && body.MTVTurbo == "" {
			body.MTVTurbo = v
		}
		if v := strings.TrimSpace(r.FormValue("mtv_anti_liquify")); v != "" && body.MTVAntiLiquify == nil {
			b := parseBoolForm(v)
			body.MTVAntiLiquify = &b
		}
		if v := strings.TrimSpace(r.FormValue("mtv_lip_sync")); v != "" && body.MTVLipSync == nil {
			b := parseBoolForm(v)
			body.MTVLipSync = &b
		}
		if v := strings.TrimSpace(r.FormValue("mtv_theme")); v != "" && body.MTVTheme == "" {
			body.MTVTheme = v
		}
	} else {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return in, fmt.Errorf("请求 JSON 格式错误: %w", err)
		}
	}
	if m := strings.TrimSpace(body.Model); m != "" {
		in.Model = m
	}
	in.Style = strings.TrimSpace(body.Style)
	in.Lyrics = strings.TrimSpace(body.Lyrics)
	in.ABC = strings.TrimSpace(body.ABC)
	if in.Style == "" && in.Lyrics == "" && in.ABC == "" {
		return in, fmt.Errorf("请至少填写风格提示词 (style)、歌词 (lyrics) 或 ABC 乐谱 (abc)")
	}
	if c := strings.ToLower(strings.TrimSpace(body.CoT)); c != "" {
		if c != "full" && c != "melody" && c != "off" {
			return in, fmt.Errorf("不支持的乐谱规划模式 (cot)，仅支持 full / melody / off")
		}
		in.CoT = c
	}
	rawFmt := firstNonEmpty(body.Format, body.OutputFormat, body.AudioFormat)
	if rawFmt == "" && body.ResponseFormat != "" && !strings.EqualFold(strings.TrimSpace(body.ResponseFormat), "json") {
		rawFmt = body.ResponseFormat
	}
	if rawFmt != "" {
		ext, ok := sanitizeAudioExtStrict(rawFmt)
		if !ok {
			return in, fmt.Errorf("不支持的输出音频格式，仅支持 flac / wav / mp3")
		}
		in.OutputFormat = ext
	}
	in.Seed = parseAnySeed(body.Seed)
	if in.Seed == "" {
		in.Seed = randomSeedString()
		in.SeedAuto = true
	}
	if body.CfgScale != nil && *body.CfgScale >= 0 && *body.CfgScale <= 20 {
		v := *body.CfgScale
		in.CfgScale = &v
	}
	if body.Temperature != nil && *body.Temperature > 0 && *body.Temperature <= 2 {
		v := *body.Temperature
		in.Temperature = &v
	}
	if body.TopP != nil && *body.TopP > 0 && *body.TopP <= 1 {
		v := *body.TopP
		in.TopP = &v
	}
	if body.MaxNewTokens != nil && *body.MaxNewTokens >= 64 && *body.MaxNewTokens <= 32768 {
		v := *body.MaxNewTokens
		in.MaxNewTokens = &v
	}
	in.VoiceID = strings.TrimSpace(body.VoiceID)
	in.VoiceName = strings.TrimSpace(body.VoiceName)
	if body.SaveVoice != nil {
		in.SaveVoice = *body.SaveVoice
	}
	if body.VoiceAutoPitch != nil {
		in.VoiceAutoPitch = *body.VoiceAutoPitch
	}
	if body.VoiceSteps != nil && *body.VoiceSteps >= 8 && *body.VoiceSteps <= 30 {
		in.VoiceSteps = *body.VoiceSteps
	}
	if (in.VoiceID != "" || len(in.VoiceAudio) > 0) && p.voiceClone == nil {
		return in, fmt.Errorf("未配置 AI 声纹克隆服务，请取消选择声音克隆后再试")
	}
	in.SourceMode = strings.TrimSpace(body.SourceMode)
	in.SceneSummary = strings.TrimSpace(body.SceneSummary)
	if body.AutoMTV != nil && *body.AutoMTV {
		if p.mtv == nil {
			return in, fmt.Errorf("未配置 MTV 合成服务，无法自动生成 MV")
		}
		in.AutoMTV = true
		switch strings.ToLower(strings.TrimSpace(body.MTVVideoMode)) {
		case "", "t2va":
			in.MTVVideoMode = "t2va"
		case "fl2va":
			in.MTVVideoMode = "fl2va"
		case "ref2va":
			in.MTVVideoMode = "ref2va"
		default:
			return in, fmt.Errorf("不支持的 MV 视频模式，仅支持 t2va / fl2va / ref2va")
		}
		if ar := strings.TrimSpace(body.MTVAspectRatio); ar == "16:9" || ar == "9:16" || ar == "1:1" {
			in.MTVAspectRatio = ar
		}
		if tr := strings.ToLower(strings.TrimSpace(body.MTVTransition)); tr == "fade_black" || tr == "fade_white" || tr == "crossfade" || tr == "none" {
			in.MTVTransition = tr
		}
		if body.MTVBurnLyrics != nil {
			in.MTVBurnLyrics = *body.MTVBurnLyrics
		}
		if ss := strings.ToLower(strings.TrimSpace(body.MTVSubtitleStyle)); ss != "" {
			in.MTVSubtitleStyle = ss
		}
		if body.MTVCoverFullSong != nil {
			in.MTVCoverFullSong = *body.MTVCoverFullSong
		}
		if body.MTVClipDuration != nil && *body.MTVClipDuration >= 4 && *body.MTVClipDuration <= 15 {
			in.MTVClipDuration = *body.MTVClipDuration
		}
		if body.MTVAutoKeyframes != nil {
			in.MTVAutoKeyframes = *body.MTVAutoKeyframes
		}
		if body.MTVAntiLiquify != nil {
			in.MTVAntiLiquify = *body.MTVAntiLiquify
		}
		if body.MTVLipSync != nil {
			in.MTVLipSync = *body.MTVLipSync
		}
		in.MTVTheme = strings.TrimSpace(body.MTVTheme)
		switch strings.ToLower(strings.TrimSpace(body.MTVTurbo)) {
		case "fl2v_4step", "ref2v_8step", "none":
			in.MTVTurboMode = strings.ToLower(strings.TrimSpace(body.MTVTurbo))
		default:
			if in.MTVVideoMode == "fl2va" {
				in.MTVTurboMode = "fl2v_4step"
			} else if in.MTVVideoMode == "ref2va" {
				in.MTVTurboMode = "ref2v_8step"
			} else {
				in.MTVTurboMode = "none"
			}
		}
		galRefs, galNames, err := collectGalleryImages(p.store, body.MTVRefGallery, len(in.MTVRefs), 2, true)
		if err != nil {
			return in, err
		}
		in.MTVRefGallery = galNames
		rawRefs := append(in.MTVRefs, galRefs...)
		normRefs := make([]uploadedFile, 0, len(rawRefs))
		for _, rf := range rawRefs {
			norm, normErr := normalizeStaticReferenceImage(rf)
			if normErr != nil {
				return in, normErr
			}
			normRefs = append(normRefs, norm)
		}
		in.MTVRefs = normRefs
		if in.MTVVideoMode != "t2va" && len(in.MTVRefs) == 0 {
			in.MTVAutoKeyframes = true
		}
	}
	return in, nil
}

func (p *MusicProxy) execute(ctx context.Context, in musicJobInput, params map[string]any) (map[string]any, error) {
	started := time.Now()
	if in.VoiceID == "" && len(in.VoiceAudio) > 0 && p.voiceClone != nil {
		vid, vname, cleanup, err := resolveOrLearnVoice(ctx, p.voiceClone, p.tasks, "", in.VoiceName, in.VoiceAudio, in.VoiceAudioName, in.SaveVoice)
		if err != nil {
			return nil, err
		}
		if cleanup != nil {
			defer cleanup()
		}
		in.VoiceID = vid
		in.VoiceName = vname
		if taskID := tasks.TaskIDFromContext(ctx); taskID != "" {
			p.tasks.UpdateParams(taskID, map[string]any{"voice_id": vid, "voice_name": vname})
		}
	}
	reqBody := map[string]any{
		"model":           in.Model,
		"style":           in.Style,
		"lyrics":          in.Lyrics,
		"cot":             in.CoT,
		"response_format": "json",
		"format":          in.OutputFormat,
		"audio_format":    in.OutputFormat,
	}
	if in.ABC != "" {
		reqBody["abc"] = in.ABC
	}
	if v, err := strconv.ParseInt(in.Seed, 10, 64); err == nil && in.Seed != "" {
		reqBody["seed"] = v
	}
	if in.CfgScale != nil {
		reqBody["cfg_scale"] = *in.CfgScale
	}
	if in.Temperature != nil {
		reqBody["temperature"] = *in.Temperature
	}
	if in.TopP != nil {
		reqBody["top_p"] = *in.TopP
	}
	if in.MaxNewTokens != nil {
		reqBody["max_new_tokens"] = *in.MaxNewTokens
	}

	rawReq, _ := json.Marshal(reqBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/generations", bytes.NewReader(rawReq))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 YuE2-3B 音乐生成服务（可能正在部署或离线）: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", readUpstreamError(resp.Body, resp.StatusCode))
	}
	return p.decodeAndSave(ctx, started, in, params, resp.Body)
}

func (p *MusicProxy) decodeAndSave(ctx context.Context, started time.Time, in musicJobInput, params map[string]any, body io.Reader) (map[string]any, error) {
	var out struct {
		ID         string  `json:"id"`
		Model      string  `json:"model"`
		Format     string  `json:"format"`
		SampleRate int     `json:"sample_rate"`
		DurationS  float64 `json:"duration_s"`
		ABC        string  `json:"abc"`
		Truncated  bool    `json:"truncated"`
		ElapsedMS  int64   `json:"elapsed_ms"`
		AudioB64   string  `json:"audio_b64"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 128<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("解析音乐生成响应失败: %w", err)
	}
	if strings.TrimSpace(out.AudioB64) == "" {
		return nil, fmt.Errorf("上游未返回有效音频数据 (audio_b64)")
	}
	audioBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(out.AudioB64))
	if err != nil {
		return nil, fmt.Errorf("音频 Base64 解码失败: %w", err)
	}
	if len(audioBytes) == 0 {
		return nil, fmt.Errorf("解码后的音频数据为空")
	}

	ext, ok := sanitizeAudioExtStrict(out.Format)
	if !ok {
		ext = in.OutputFormat
	}
	abcText := strings.TrimSpace(out.ABC)
	if abcText == "" {
		abcText = in.ABC
	}
	sampleRate := out.SampleRate
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	pitchShift := 0
	voiceLabel := ""
	if in.VoiceID != "" && p.voiceClone != nil {
		taskID := tasks.TaskIDFromContext(ctx)
		label := firstNonEmpty(in.VoiceName, in.VoiceID)
		initETA := estimateAudioCloneETA(len(audioBytes), true, in.VoiceSteps)
		p.tasks.SetCustomStageWithETA(taskID, "cloning",
			fmt.Sprintf("正在用克隆声纹「%s」重唱与混音重构人声", label),
			"正在用 Demucs 分离伴奏干声、Seed-VC 转换目标音色并母带混音…", 88, initETA)
		stopPoller := startVoiceCloneProgressPoller(ctx, p.voiceClone, p.tasks, taskID, 88, 98)
		conv, convErr := p.voiceClone.ConvertSong(ctx, audioBytes, "yue2_src."+ext, in.VoiceID, ext, in.VoiceAutoPitch, in.VoiceSteps)
		stopPoller()
		if convErr != nil {
			return nil, convErr
		}
		audioBytes = conv.AudioBytes
		if conv.DurationS > 0 {
			out.DurationS = conv.DurationS
		}
		pitchShift = conv.PitchShift
		voiceLabel = firstNonEmpty(conv.VoiceName, label)
	}
	elapsedSec := time.Since(started).Seconds()
	metaParams := make(map[string]any, len(params)+10)
	for k, v := range params {
		metaParams[k] = v
	}
	metaParams["format"] = ext
	metaParams["sample_rate"] = sampleRate
	metaParams["duration_s"] = out.DurationS
	metaParams["truncated"] = out.Truncated
	metaParams["elapsed_s"] = fmt.Sprintf("%.2f", elapsedSec)
	if abcText != "" {
		metaParams["abc"] = abcText
	}
	if in.VoiceID != "" {
		metaParams["voice_id"] = in.VoiceID
		metaParams["voice_name"] = voiceLabel
		metaParams["voice_pitch_shift"] = pitchShift
	}

	modelName := strings.TrimSpace(out.Model)
	if modelName == "" {
		modelName = in.Model
	}
	if in.VoiceID != "" {
		modelName += " + Seed-VC 克隆"
	}
	promptSummary := buildMusicDisplayPrompt(in)
	filename := makeFilename("yue2", ext)
	saved, err := p.store.Save("music", filename, audioBytes, gallery.ItemMetadata{
		Prompt:    promptSummary,
		Model:     modelName,
		Style:     in.Style,
		Lyrics:    in.Lyrics,
		ABC:       abcText,
		DurationS: out.DurationS,
		Params:    metaParams,
	})
	if err != nil {
		return nil, err
	}
	res := map[string]any{
		"item":        saved,
		"abc":         abcText,
		"duration_s":  out.DurationS,
		"sample_rate": sampleRate,
		"truncated":   out.Truncated,
		"format":      ext,
		"elapsed_s":   elapsedSec,
	}
	if in.VoiceID != "" {
		res["voice_id"] = in.VoiceID
		res["voice_name"] = voiceLabel
		res["voice_pitch_shift"] = pitchShift
	}
	if in.AutoMTV && p.mtv != nil {
		mtvTask := p.mtv.SubmitProgrammatic(mtvJobInput{
			MusicFilename: saved.Filename,
			AudioName:     saved.Filename,
			AudioBytes:    audioBytes,
			Style:         in.Style,
			Lyrics:        in.Lyrics,
			Theme:         firstNonEmpty(in.MTVTheme, in.SceneSummary),
			VideoMode:     in.MTVVideoMode,
			ClipCount:     0,
			ClipDuration:  in.MTVClipDuration,
			AspectRatio:   in.MTVAspectRatio,
			DurationMode:  "full_song",
			Transition:    in.MTVTransition,
			BurnLyrics:    in.MTVBurnLyrics,
			SubtitleStyle: in.MTVSubtitleStyle,
			AutoKeyframes: in.MTVAutoKeyframes,
			TurboMode:     in.MTVTurboMode,
			AntiLiquify:   in.MTVAntiLiquify,
			LipSync:       in.MTVLipSync,
			CoverFullSong: in.MTVCoverFullSong,
			SongDurationS: out.DurationS,
			Refs:          in.MTVRefs,
			RefGallery:    in.MTVRefGallery,
		})
		res["auto_mtv_task_id"] = mtvTask.ID
	}
	return res, nil
}

func buildMusicTaskParams(in musicJobInput) map[string]any {
	params := map[string]any{
		"model":         in.Model,
		"style":         in.Style,
		"lyrics":        in.Lyrics,
		"cot":           in.CoT,
		"format":        in.OutputFormat,
		"output_format": in.OutputFormat,
		"seed":          in.Seed,
		"seed_auto":     in.SeedAuto,
		"has_abc":       in.ABC != "",
	}
	if in.SourceMode != "" {
		params["source_mode"] = in.SourceMode
	}
	if in.SceneSummary != "" {
		params["scene_summary"] = in.SceneSummary
	}
	if in.AutoMTV {
		params["auto_mtv"] = true
		params["mtv_video_mode"] = in.MTVVideoMode
		params["mtv_aspect_ratio"] = in.MTVAspectRatio
		params["mtv_ref_count"] = len(in.MTVRefs)
		if in.MTVLipSync {
			params["mtv_lip_sync"] = true
		}
	}
	if in.ABC != "" {
		params["abc"] = in.ABC
	}
	if in.CfgScale != nil {
		params["cfg_scale"] = *in.CfgScale
	}
	if in.Temperature != nil {
		params["temperature"] = *in.Temperature
	}
	if in.TopP != nil {
		params["top_p"] = *in.TopP
	}
	if in.MaxNewTokens != nil {
		params["max_new_tokens"] = *in.MaxNewTokens
	}
	if in.VoiceID != "" || len(in.VoiceAudio) > 0 {
		params["voice_id"] = in.VoiceID
		params["voice_name"] = firstNonEmpty(in.VoiceName, in.VoiceAudioName, in.VoiceID)
	}
	return params
}

func buildMusicDisplayPrompt(in musicJobInput) string {
	if in.Style != "" {
		return in.Style
	}
	if in.Lyrics != "" {
		line := strings.TrimSpace(strings.SplitN(in.Lyrics, "\n", 2)[0])
		if line != "" {
			return line
		}
		return in.Lyrics
	}
	return "ABC 乐谱编曲渲染"
}

func sanitizeAudioExtStrict(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "flac":
		return "flac", true
	case "wav":
		return "wav", true
	case "mp3":
		return "mp3", true
	default:
		return "", false
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
