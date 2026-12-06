package proxy

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/tasks"
	"srvor-webui/internal/voiceclone"
)

// VoiceCloneProxy handles dedicated audio-to-audio and text-to-voice cloning tasks.
type VoiceCloneProxy struct {
	client   *voiceclone.Client
	maxBytes int64
	timeout  time.Duration
	tasks    *tasks.Manager
	store    *gallery.Store
}

// NewVoiceCloneProxy creates a proxy orchestrating standalone voice cloning tasks.
func NewVoiceCloneProxy(client *voiceclone.Client, maxBytes int64, timeout time.Duration, tm *tasks.Manager, store *gallery.Store) *VoiceCloneProxy {
	if timeout < 0 {
		timeout = 0
	}
	return &VoiceCloneProxy{client: client, maxBytes: maxBytes, timeout: timeout, tasks: tm, store: store}
}

type voiceCloneJobInput struct {
	SourceMode        string // audio | text
	SourceGalleryFile string
	SourceAudio       []byte
	SourceAudioName   string
	Text              string
	TTSVoice          string
	TTSRate           string
	VoiceID           string
	VoiceName         string
	VoiceAudio        []byte
	VoiceAudioName    string
	SaveVoice         bool
	PreserveBGM       bool
	AutoPitch         bool
	DiffusionSteps    int
	OutputFormat      string
}

func resolveOrLearnVoice(
	ctx context.Context,
	vc *voiceclone.Client,
	tm *tasks.Manager,
	voiceID, voiceName string,
	voiceAudio []byte,
	voiceAudioName string,
	saveVoice bool,
) (string, string, func(), error) {
	if strings.TrimSpace(voiceID) != "" {
		return strings.TrimSpace(voiceID), strings.TrimSpace(voiceName), nil, nil
	}
	if len(voiceAudio) == 0 {
		return "", "", nil, nil
	}
	if vc == nil {
		return "", "", nil, fmt.Errorf("未配置 AI 声纹克隆服务")
	}
	taskID := tasks.TaskIDFromContext(ctx)
	var stopPoller func()
	if taskID != "" && tm != nil {
		tm.SetCustomStageWithETA(taskID, "encoding", "正在学习上传人声音频声纹特征",
			"正在使用 Demucs 分离干净人声并提取 192 维声纹特征…", 12, 40)
		stopPoller = startVoiceCloneProgressPoller(ctx, vc, tm, taskID, 12, 35)
	}
	prof, err := vc.LearnVoice(ctx, voiceAudio, firstNonEmpty(voiceAudioName, "voice_ref.wav"), voiceName)
	if stopPoller != nil {
		stopPoller()
	}
	if err != nil {
		return "", "", nil, err
	}
	resolvedName := firstNonEmpty(prof.Name, voiceName, prof.ID)
	cleanup := func() {}
	if !saveVoice {
		cleanup = func() { _ = vc.DeleteVoice(context.Background(), prof.ID) }
	}
	return prof.ID, resolvedName, cleanup, nil
}

func estimateTextCloneETA(text string, steps int) int {
	n := float64(utf8.RuneCountInString(strings.TrimSpace(text)))
	speechSec := n / 4.2
	if speechSec < 2.0 {
		speechSec = 2.0
	}
	if steps < 8 {
		steps = 12
	}
	est := int(speechSec * (3.8 + 0.38*float64(steps)))
	if est < 12 {
		return 12
	}
	return est
}

func estimateAudioCloneETA(audioBytes int, preserveBGM bool, steps int) int {
	// 粗略按 128kbps~44k 压缩音频估算时长，保证在 Demucs 完成前就有合理倒计时起点
	estAudioSec := float64(audioBytes) / 24000.0
	if estAudioSec < 5.0 {
		estAudioSec = 5.0
	}
	if steps < 8 {
		steps = 16
	}
	factor := 8.0 + 0.55*float64(steps-8)
	if preserveBGM {
		factor += 2.2
	}
	est := int(estAudioSec * factor)
	if est < 20 {
		return 20
	}
	return est
}

func startVoiceCloneProgressPoller(ctx context.Context, vc *voiceclone.Client, tm *tasks.Manager, taskID string, minPct, maxPct int) func() {
	if vc == nil || tm == nil || taskID == "" {
		return func() {}
	}
	pollCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	var once sync.Once
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-pollCtx.Done():
				return
			case <-ticker.C:
				p, err := vc.GetProgress(pollCtx)
				if err != nil || !p.Active {
					continue
				}
				mappedPct := minPct
				if maxPct > minPct {
					mappedPct = minPct + (p.Progress*(maxPct-minPct))/100
				}
				if mappedPct < minPct {
					mappedPct = minPct
				} else if mappedPct > maxPct {
					mappedPct = maxPct
				}
				st := p.Stage
				if st == "" {
					st = tasks.StageDiffusing
				}
				label := strings.TrimSpace(p.StageLabel)
				if label == "" {
					label = "Seed-VC 声纹克隆渲染中…"
				}
				tm.SetCustomStageWithETA(taskID, st, label, strings.TrimSpace(p.Detail), mappedPct, p.ETASeconds)
			}
		}
	}()
	return func() {
		once.Do(func() {
			cancel()
			wg.Wait()
		})
	}
}

// HandleSubmit handles POST /api/voiceclone/tasks to enqueue a dedicated voice cloning job.
func (p *VoiceCloneProxy) HandleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	if p.client == nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "未配置 AI 声纹克隆服务"})
		return
	}
	in, errMsg := p.parseSubmitRequest(w, r)
	if errMsg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": errMsg})
		return
	}
	promptSummary := in.Text
	if in.SourceMode == "audio" {
		promptSummary = "音频换声 · " + firstNonEmpty(in.SourceGalleryFile, in.SourceAudioName)
	}
	params := map[string]any{
		"source_mode":         in.SourceMode,
		"source_gallery_file": in.SourceGalleryFile,
		"source_audio_name":   in.SourceAudioName,
		"text":                in.Text,
		"tts_voice":           in.TTSVoice,
		"tts_rate":            in.TTSRate,
		"voice_id":            in.VoiceID,
		"voice_name":          in.VoiceName,
		"save_voice":          in.SaveVoice,
		"preserve_bgm":        in.PreserveBGM,
		"auto_pitch":          in.AutoPitch,
		"diffusion_steps":     in.DiffusionSteps,
		"format":              in.OutputFormat,
	}
	job := p.tasks.Submit("voiceclone", promptSummary, params, p.timeout, func(ctx context.Context) (map[string]any, error) {
		return p.execute(ctx, in, params)
	})
	writeJSON(w, http.StatusAccepted, job)
}

func (p *VoiceCloneProxy) parseSubmitRequest(w http.ResponseWriter, r *http.Request) (voiceCloneJobInput, string) {
	in := voiceCloneJobInput{
		SourceMode:     "audio",
		TTSVoice:       "auto",
		TTSRate:        "+0%",
		SaveVoice:      true,
		PreserveBGM:    true,
		AutoPitch:      true,
		DiffusionSteps: 12,
		OutputFormat:   "flac",
	}
	uploadLimit := max(p.maxBytes, 100<<20)
	r.Body = http.MaxBytesReader(w, r.Body, uploadLimit)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		return in, "表单解析失败或音频超出大小限制: " + err.Error()
	}
	if sm := strings.ToLower(strings.TrimSpace(r.FormValue("source_mode"))); sm == "text" || sm == "audio" {
		in.SourceMode = sm
	}
	in.Text = strings.TrimSpace(r.FormValue("text"))
	if tv := strings.TrimSpace(r.FormValue("tts_voice")); tv != "" {
		in.TTSVoice = tv
	}
	if tr := strings.TrimSpace(r.FormValue("tts_rate")); tr != "" {
		in.TTSRate = tr
	}
	in.SourceGalleryFile = strings.TrimSpace(r.FormValue("source_gallery_file"))
	if in.SourceMode == "text" {
		if in.Text == "" {
			return in, "请输入要转换为目标声音的文字内容"
		}
	} else {
		if in.SourceGalleryFile != "" {
			raw, _, err := p.store.ReadFile("music", in.SourceGalleryFile)
			if err != nil {
				return in, fmt.Sprintf("读取已有音频 %q 失败: %v", in.SourceGalleryFile, err)
			}
			in.SourceAudio = raw
			in.SourceAudioName = filepath.Base(in.SourceGalleryFile)
		} else if files, err := readMultipartFilesWithLimit(r, "source_audio", 1, uploadLimit); err != nil {
			return in, err.Error()
		} else if len(files) > 0 {
			in.SourceAudio = files[0].Data
			in.SourceAudioName = files[0].Name
		} else {
			return in, "请选择原始声音文件或从系统音频库选择"
		}
	}

	in.VoiceID = strings.TrimSpace(r.FormValue("voice_id"))
	in.VoiceName = strings.TrimSpace(r.FormValue("voice_name"))
	if files, err := readMultipartFilesWithLimit(r, "voice_audio", 1, uploadLimit); err != nil {
		return in, err.Error()
	} else if len(files) > 0 {
		in.VoiceAudio = files[0].Data
		in.VoiceAudioName = files[0].Name
	}
	if in.VoiceID == "" && len(in.VoiceAudio) == 0 {
		return in, "请选择系统已有声纹，或上传目标声音片段文件"
	}
	if raw := strings.TrimSpace(r.FormValue("save_voice")); raw != "" {
		in.SaveVoice = parseBoolForm(raw)
	}
	if raw := strings.TrimSpace(r.FormValue("preserve_bgm")); raw != "" {
		in.PreserveBGM = parseBoolForm(raw)
	}
	if raw := strings.TrimSpace(r.FormValue("auto_pitch")); raw != "" {
		in.AutoPitch = parseBoolForm(raw)
	}
	if v, err := strconv.Atoi(strings.TrimSpace(r.FormValue("diffusion_steps"))); err == nil && v >= 8 && v <= 30 {
		in.DiffusionSteps = v
	}
	if ext, ok := sanitizeAudioExtStrict(r.FormValue("output_format")); ok {
		in.OutputFormat = ext
	}
	return in, ""
}

func (p *VoiceCloneProxy) execute(ctx context.Context, in voiceCloneJobInput, params map[string]any) (map[string]any, error) {
	started := time.Now()
	taskID := tasks.TaskIDFromContext(ctx)

	voiceID, voiceName, cleanup, err := resolveOrLearnVoice(
		ctx, p.client, p.tasks,
		in.VoiceID, in.VoiceName, in.VoiceAudio, in.VoiceAudioName, in.SaveVoice,
	)
	if err != nil {
		return nil, err
	}
	if cleanup != nil {
		defer cleanup()
	}
	p.tasks.UpdateParams(taskID, map[string]any{"voice_id": voiceID, "voice_name": voiceName})

	var conv voiceclone.ConvertSongResult
	if in.SourceMode == "text" {
		initETA := estimateTextCloneETA(in.Text, in.DiffusionSteps)
		p.tasks.SetCustomStageWithETA(taskID, "diffusing",
			fmt.Sprintf("正在合成语音并克隆为「%s」的音色", voiceName),
			"正在使用神经网络 TTS 生成自然语调并经 Seed-VC 转换声纹…", 35, initETA)
		stopPoller := startVoiceCloneProgressPoller(ctx, p.client, p.tasks, taskID, 35, 98)
		conv, err = p.client.TTSClone(ctx, in.Text, voiceID, in.TTSVoice, in.TTSRate, in.OutputFormat, in.AutoPitch, in.DiffusionSteps)
		stopPoller()
	} else {
		initETA := estimateAudioCloneETA(len(in.SourceAudio), in.PreserveBGM, in.DiffusionSteps)
		p.tasks.SetCustomStageWithETA(taskID, "diffusing",
			fmt.Sprintf("正在将音频人声克隆为「%s」的声纹", voiceName),
			"正在提取声学特征、经 Seed-VC 迁移目标音色并高保真渲染…", 35, initETA)
		stopPoller := startVoiceCloneProgressPoller(ctx, p.client, p.tasks, taskID, 35, 98)
		conv, err = p.client.ConvertSongWithOpts(ctx, in.SourceAudio, firstNonEmpty(in.SourceAudioName, "src.wav"), voiceID, in.OutputFormat, in.AutoPitch, in.DiffusionSteps, in.PreserveBGM)
		stopPoller()
	}
	if err != nil {
		return nil, err
	}

	elapsedSec := time.Since(started).Seconds()
	metaParams := make(map[string]any, len(params)+6)
	for k, v := range params {
		metaParams[k] = v
	}
	metaParams["kind"] = "voiceclone"
	metaParams["format"] = in.OutputFormat
	metaParams["sample_rate"] = 48000
	metaParams["duration_s"] = conv.DurationS
	metaParams["voice_id"] = voiceID
	metaParams["voice_name"] = firstNonEmpty(conv.VoiceName, voiceName)
	metaParams["pitch_shift"] = conv.PitchShift
	if conv.TTSVoice != "" {
		metaParams["tts_voice"] = conv.TTSVoice
	}
	metaParams["elapsed_s"] = fmt.Sprintf("%.2f", elapsedSec)

	title := firstNonEmpty(conv.VoiceName, voiceName) + " · "
	if in.SourceMode == "text" {
		title += in.Text
	} else {
		title += firstNonEmpty(in.SourceGalleryFile, in.SourceAudioName, "音频换声")
	}
	filename := makeFilename("voiceclone", in.OutputFormat)
	saved, err := p.store.Save("music", filename, conv.AudioBytes, gallery.ItemMetadata{
		Prompt:    title,
		Model:     "Seed-VC-44k",
		Lyrics:    in.Text,
		DurationS: conv.DurationS,
		Params:    metaParams,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"item":        saved,
		"duration_s":  conv.DurationS,
		"voice_id":    voiceID,
		"voice_name":  firstNonEmpty(conv.VoiceName, voiceName),
		"pitch_shift": conv.PitchShift,
		"tts_voice":   conv.TTSVoice,
		"elapsed_s":   elapsedSec,
	}, nil
}
