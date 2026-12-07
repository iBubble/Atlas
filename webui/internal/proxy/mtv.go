package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/promptexpand"
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
	"srvor-webui/internal/voiceclone"
)

// MTVProxy orchestrates YuE2 song audio + MiniMax-H3 (T2VA/FL2VA/Ref2VA) + CPU FFmpeg MTV synthesis.
type MTVProxy struct {
	videoBaseURL   string
	musicBaseURL   string
	zImageBaseURL  string
	turboFL2VPath  string
	turboRef2VPath string
	maxBytes       int64
	timeout        time.Duration
	client         *http.Client
	tasks          *tasks.Manager
	store          *gallery.Store
	expander       *PromptExpander
	subtitles      *subtitle.Client
	voiceClone     *voiceclone.Client
}

// NewMTVProxy constructs an MTVProxy sharing NPU 6-7 and NPU 5 concurrency controls.
func NewMTVProxy(videoBaseURL, zImageBaseURL, turboFL2V, turboRef2V string, maxBytes int64, timeout time.Duration, tm *tasks.Manager, store *gallery.Store) *MTVProxy {
	if timeout < 0 {
		timeout = 0
	}
	return &MTVProxy{
		videoBaseURL:   strings.TrimRight(strings.TrimSpace(videoBaseURL), "/"),
		zImageBaseURL:  strings.TrimRight(strings.TrimSpace(zImageBaseURL), "/"),
		turboFL2VPath:  turboFL2V,
		turboRef2VPath: turboRef2V,
		maxBytes:       maxBytes,
		timeout:        timeout,
		client:         newUpstreamHTTPClient(timeout),
		tasks:          tm,
		store:          store,
	}
}

// SetPromptExpander attaches Qwen3.8 storyboard generation capability.
func (p *MTVProxy) SetPromptExpander(e *PromptExpander) { p.expander = e }

// SetSubtitleClient attaches the pure-CPU FFmpeg MTV composer & lyric burner.
func (p *MTVProxy) SetSubtitleClient(c *subtitle.Client) { p.subtitles = c }

// SetVoiceCloneClient attaches AI voiceprint learning and singing conversion for Tab 4 MTV.
func (p *MTVProxy) SetVoiceCloneClient(c *voiceclone.Client) { p.voiceClone = c }

// SetMusicBaseURL 绑定 YuE2 音乐服务地址，避免与外部音乐创作争抢 NPU 7。
func (p *MTVProxy) SetMusicBaseURL(u string) {
	p.musicBaseURL = strings.TrimRight(strings.TrimSpace(u), "/")
}

type mtvJobInput struct {
	MusicFilename  string
	AudioName      string
	AudioBytes     []byte
	Style          string
	Lyrics         string
	Theme          string
	VideoMode      string // t2va | fl2va | ref2va
	ClipCount      int
	ClipDuration   float64
	AspectRatio    string
	DurationMode   string // full_song | match_video
	Transition     string // fade_black | fade_white | crossfade | none
	BurnLyrics     bool
	SubtitleStyle  string
	AutoKeyframes  bool
	TurboMode      string // none | fl2v_4step | ref2v_8step
	AntiLiquify    bool
	LipSync        bool
	CoverFullSong  bool
	SongDurationS  float64
	Seed           string
	ScenePrompts   []string
	Segments       []promptexpand.MTVSegmentPlan
	Refs           []uploadedFile
	RefGallery     []string
	VoiceID        string
	VoiceName      string
	VoiceAudio     []byte
	VoiceFileName  string
	SaveVoice      bool
	VoiceAutoPitch bool
	VoiceSteps     int
}

// HandleStoryboard serves POST /api/music/mtv/storyboard to draft lyric-aligned MTV segments via Qwen3.8.
func (p *MTVProxy) HandleStoryboard(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	var req struct {
		MusicFilename string  `json:"music_filename"`
		Style         string  `json:"style"`
		Lyrics        string  `json:"lyrics"`
		Theme         string  `json:"theme"`
		ClipCount     int     `json:"clip_count"`
		ClipDuration  float64 `json:"clip_duration"`
		SongDurationS float64 `json:"song_duration_s"`
		CoverFullSong bool    `json:"cover_full_song"`
		VideoMode     string  `json:"video_mode"`
		LipSync       bool    `json:"lip_sync"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求 JSON 格式错误"})
		return
	}
	if fn := strings.TrimSpace(req.MusicFilename); fn != "" && p.store != nil {
		if _, meta, err := p.store.ReadFile("music", fn); err == nil {
			if strings.TrimSpace(req.Style) == "" {
				req.Style = meta.Style
			}
			if strings.TrimSpace(req.Lyrics) == "" {
				req.Lyrics = meta.Lyrics
			}
			if req.SongDurationS <= 0 && meta.DurationS > 0 {
				req.SongDurationS = meta.DurationS
			}
		}
	}
	if strings.TrimSpace(req.Style) == "" && strings.TrimSpace(req.Lyrics) == "" && strings.TrimSpace(req.Theme) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请先选择歌曲或提供风格、歌词、主题后再生成分镜"})
		return
	}
	if p.expander == nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "未配置 Qwen3.8 分镜助手"})
		return
	}
	segments, ms, err := p.expander.GenerateLyricMTVStoryboard(r.Context(), promptexpand.MTVStoryboardRequest{
		Style:         req.Style,
		Lyrics:        req.Lyrics,
		Theme:         req.Theme,
		VideoMode:     req.VideoMode,
		SongDurationS: req.SongDurationS,
		ClipCount:     req.ClipCount,
		ClipDuration:  req.ClipDuration,
		CoverFullSong: req.CoverFullSong,
		LipSync:       req.LipSync,
	})
	if len(segments) == 0 && err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	scenes := make([]string, 0, len(segments))
	totalVidDur := 0.0
	for _, s := range segments {
		scenes = append(scenes, s.Prompt)
		totalVidDur += s.Duration
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"segments":               segments,
		"scenes":                 scenes,
		"song_duration_s":        req.SongDurationS,
		"total_video_duration_s": totalVidDur,
		"elapsed_ms":             ms,
	})
}

// HandleExtractLyrics serves POST /api/music/mtv/extract-lyrics to read song metadata or run Whisper ASR on uploaded/gallery audio, then optionally auto-plan full-song storyboard segments.
func (p *MTVProxy) HandleExtractLyrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	uploadLimit := max(p.maxBytes, 100<<20)
	r.Body = http.MaxBytesReader(w, r.Body, uploadLimit)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求解析失败或音频超出上传限制"})
		return
	}
	musicFile := strings.TrimSpace(r.FormValue("music_filename"))
	forceASR := parseBoolForm(r.FormValue("force_asr"))
	autoSB := parseBoolForm(r.FormValue("auto_storyboard"))
	coverFull := true
	if rawCF := strings.TrimSpace(r.FormValue("cover_full_song")); rawCF != "" {
		coverFull = parseBoolForm(rawCF)
	}
	clipCount := 0
	if v, err := strconv.Atoi(strings.TrimSpace(r.FormValue("clip_count"))); err == nil && v >= 1 && v <= 24 {
		clipCount = v
	}
	clipDur := 15.0
	if v, err := strconv.ParseFloat(strings.TrimSpace(r.FormValue("clip_duration")), 64); err == nil && v >= 4 && v <= 15 {
		clipDur = v
	}
	style := strings.TrimSpace(r.FormValue("style"))
	theme := strings.TrimSpace(r.FormValue("theme"))
	videoMode := strings.TrimSpace(r.FormValue("video_mode"))
	lipSync := parseBoolForm(r.FormValue("lip_sync"))

	var audioBytes []byte
	var audioName, lyrics, source string
	var durS float64
	var cueCount int

	if files, err := readMultipartFilesWithLimit(r, "audio", 1, uploadLimit); err == nil && len(files) > 0 {
		audioBytes = files[0].Data
		audioName = files[0].Name
	}
	if len(audioBytes) == 0 && musicFile != "" && p.store != nil {
		raw, meta, err := p.store.ReadFile("music", musicFile)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": fmt.Sprintf("未找到配乐歌曲: %s", musicFile)})
			return
		}
		audioBytes = raw
		audioName = musicFile
		if style == "" {
			style = meta.Style
		}
		durS = meta.DurationS
		if !forceASR && strings.TrimSpace(meta.Lyrics) != "" {
			lyrics = meta.Lyrics
			source = "gallery"
		}
	}
	if len(audioBytes) == 0 && strings.TrimSpace(lyrics) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请先选择歌曲或上传音频文件"})
		return
	}

	var extMS int64
	if strings.TrimSpace(lyrics) == "" || forceASR {
		if p.subtitles == nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "未配置 CPU 音频歌词识别服务"})
			return
		}
		res, err := p.subtitles.ExtractMTVLyrics(r.Context(), audioBytes, audioName, clipDur)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		durS = res.DurationS
		lyrics = res.FormattedLyrics
		cueCount = res.CueCount
		extMS = res.ElapsedMS
		source = "whisper"
	}

	out := map[string]any{
		"source":          source,
		"song_duration_s": durS,
		"style":           style,
		"lyrics":          lyrics,
		"cue_count":       cueCount,
		"elapsed_ms":      extMS,
	}
	if autoSB && p.expander != nil {
		segs, sbMS, err := p.expander.GenerateLyricMTVStoryboard(r.Context(), promptexpand.MTVStoryboardRequest{
			Style: style, Lyrics: lyrics, Theme: theme, VideoMode: videoMode,
			SongDurationS: durS, ClipCount: clipCount, ClipDuration: clipDur, CoverFullSong: coverFull, LipSync: lipSync,
		})
		if err != nil && len(segs) == 0 {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		totalVid := 0.0
		scenes := make([]string, 0, len(segs))
		for _, s := range segs {
			scenes = append(scenes, s.Prompt)
			totalVid += s.Duration
		}
		out["segments"] = segs
		out["scenes"] = scenes
		out["total_video_duration_s"] = totalVid
		out["elapsed_ms"] = extMS + sbMS
	}
	writeJSON(w, http.StatusOK, out)
}

// HandleSubmit serves POST /api/music/mtv/tasks and queues an async MTV generation job.
func (p *MTVProxy) HandleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	in, errMsg := p.parseMTVInput(w, r)
	if errMsg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": errMsg})
		return
	}
	task := p.SubmitProgrammatic(in)
	writeJSON(w, http.StatusAccepted, task)
}

// SubmitProgrammatic queues an async MTV generation task directly from a prepared mtvJobInput.
func (p *MTVProxy) SubmitProgrammatic(in mtvJobInput) *tasks.Task {
	if in.VideoMode == "" {
		in.VideoMode = "t2va"
	}
	if in.ClipDuration < 4 || in.ClipDuration > 15 {
		in.ClipDuration = 15.0
	}
	if in.AspectRatio == "" {
		in.AspectRatio = "16:9"
	}
	if in.DurationMode == "" {
		in.DurationMode = "full_song"
	}
	if in.Transition == "" {
		in.Transition = "crossfade"
	}
	if in.TurboMode == "" {
		in.TurboMode = "none"
	}
	if strings.TrimSpace(in.Seed) == "" {
		in.Seed = randomSeedString()
	}
	params := map[string]any{
		"music_filename": in.MusicFilename,
		"video_mode":     in.VideoMode,
		"clip_count":     in.ClipCount,
		"clip_duration":  in.ClipDuration,
		"aspect_ratio":   in.AspectRatio,
		"duration_mode":  in.DurationMode,
		"transition":     in.Transition,
		"burn_lyrics":    in.BurnLyrics,
		"subtitle_style": in.SubtitleStyle,
		"auto_keyframes": in.AutoKeyframes,
		"turbo_mode":     in.TurboMode,
		"anti_liquify":   in.AntiLiquify,
		"lip_sync":       in.LipSync,
		"ref_count":      len(in.Refs),
		"style":          in.Style,
		"lyrics":         in.Lyrics,
		"seed":           in.Seed,
	}
	if len(in.RefGallery) > 0 {
		params["ref_gallery"] = in.RefGallery
	}
	if in.VoiceID != "" || len(in.VoiceAudio) > 0 {
		params["voice_id"] = in.VoiceID
		params["voice_name"] = firstNonEmpty(in.VoiceName, in.VoiceFileName, in.VoiceID)
	}
	prompt := strings.TrimSpace(in.Style)
	if prompt == "" {
		prompt = strings.TrimSpace(in.Theme)
	}
	if prompt == "" {
		prompt = "MTV 音乐视频创作 · " + in.AudioName
	}
	return p.tasks.Submit("mtv", prompt, params, p.timeout, func(ctx context.Context) (map[string]any, error) {
		return p.execute(ctx, in, params)
	})
}

func (p *MTVProxy) parseMTVInput(w http.ResponseWriter, r *http.Request) (mtvJobInput, string) {
	in := mtvJobInput{
		VideoMode:      "t2va",
		ClipCount:      2,
		ClipDuration:   10.0,
		AspectRatio:    "16:9",
		DurationMode:   "full_song",
		Transition:     "fade_black",
		TurboMode:      "none",
		SaveVoice:      true,
		VoiceAutoPitch: true,
		VoiceSteps:     16,
	}
	uploadLimit := max(p.maxBytes, 100<<20)
	r.Body = http.MaxBytesReader(w, r.Body, uploadLimit)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		return in, "表单解析失败或超过上传大小限制: " + err.Error()
	}

	in.MusicFilename = strings.TrimSpace(r.FormValue("music_filename"))
	in.Style = strings.TrimSpace(r.FormValue("style"))
	in.Lyrics = strings.TrimSpace(r.FormValue("lyrics"))
	in.Theme = strings.TrimSpace(r.FormValue("theme"))

	if in.MusicFilename != "" {
		audioBytes, meta, err := p.store.ReadFile("music", in.MusicFilename)
		if err != nil {
			return in, fmt.Sprintf("读取歌曲文件 %q 失败: %v", in.MusicFilename, err)
		}
		in.AudioBytes = audioBytes
		in.AudioName = filepath.Base(in.MusicFilename)
		if in.Style == "" {
			in.Style = strings.TrimSpace(meta.Style)
		}
		if in.Lyrics == "" {
			in.Lyrics = strings.TrimSpace(meta.Lyrics)
		}
		if meta.DurationS > 0 {
			in.SongDurationS = meta.DurationS
		}
	} else {
		files, err := readMultipartFilesWithLimit(r, "audio", 1, 100<<20)
		if err != nil {
			return in, err.Error()
		}
		if len(files) == 0 {
			return in, "请选择一首已创作歌曲或上传音频文件"
		}
		in.AudioBytes = files[0].Data
		in.AudioName = files[0].Name
	}

	switch strings.ToLower(strings.TrimSpace(r.FormValue("video_mode"))) {
	case "", "t2va":
		in.VideoMode = "t2va"
	case "fl2va":
		in.VideoMode = "fl2va"
	case "ref2va":
		in.VideoMode = "ref2va"
	default:
		return in, "不支持的视频模式，仅支持 t2va / fl2va / ref2va"
	}

	if v, err := strconv.Atoi(strings.TrimSpace(r.FormValue("clip_count"))); err == nil && v >= 1 && v <= 24 {
		in.ClipCount = v
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(r.FormValue("song_duration_s")), 64); err == nil && v > 0 {
		in.SongDurationS = v
	}
	in.CoverFullSong = parseBoolForm(r.FormValue("cover_full_song"))
	if v, err := strconv.ParseFloat(strings.TrimSpace(r.FormValue("clip_duration")), 64); err == nil && v >= 4 && v <= 15 {
		in.ClipDuration = v
	}
	if ar := strings.TrimSpace(r.FormValue("aspect_ratio")); ar == "16:9" || ar == "9:16" || ar == "1:1" {
		in.AspectRatio = ar
	}
	if dm := strings.ToLower(strings.TrimSpace(r.FormValue("duration_mode"))); dm == "match_video" || dm == "full_song" {
		in.DurationMode = dm
	}
	if tr := strings.ToLower(strings.TrimSpace(r.FormValue("transition"))); tr == "fade_black" || tr == "fade_white" || tr == "crossfade" || tr == "none" {
		in.Transition = tr
	}
	in.BurnLyrics = parseBoolForm(r.FormValue("burn_lyrics"))
	if ss := strings.ToLower(strings.TrimSpace(r.FormValue("subtitle_style"))); ss != "" {
		in.SubtitleStyle = ss
	}
	in.AutoKeyframes = parseBoolForm(r.FormValue("auto_keyframes"))
	in.AntiLiquify = parseBoolForm(r.FormValue("anti_liquify"))
	in.LipSync = parseBoolForm(r.FormValue("lip_sync"))
	if tb := strings.ToLower(strings.TrimSpace(r.FormValue("turbo"))); tb == "fl2v_4step" || tb == "ref2v_8step" || tb == "none" {
		in.TurboMode = tb
	}
	in.Seed = strings.TrimSpace(r.FormValue("seed"))
	if in.Seed == "" {
		in.Seed = randomSeedString()
	}

	if rawSegs := strings.TrimSpace(r.FormValue("segments")); rawSegs != "" {
		var segs []promptexpand.MTVSegmentPlan
		if json.Unmarshal([]byte(rawSegs), &segs) == nil && len(segs) > 0 {
			for _, seg := range segs {
				if len(in.Segments) >= 24 {
					break
				}
				pTxt := strings.TrimSpace(seg.Prompt)
				if pTxt == "" {
					continue
				}
				dur := seg.Duration
				if dur < 4 || dur > 15 {
					dur = in.ClipDuration
				}
				in.Segments = append(in.Segments, promptexpand.MTVSegmentPlan{
					Section:      strings.TrimSpace(seg.Section),
					LyricExcerpt: strings.TrimSpace(seg.LyricExcerpt),
					Duration:     dur,
					Prompt:       pTxt,
				})
				in.ScenePrompts = append(in.ScenePrompts, pTxt)
			}
			if len(in.Segments) > 0 {
				in.ClipCount = len(in.Segments)
			}
		}
	}

	if len(in.ScenePrompts) == 0 {
		if rawScenes := strings.TrimSpace(r.FormValue("scene_prompts")); rawScenes != "" {
			var arr []string
			if json.Unmarshal([]byte(rawScenes), &arr) == nil {
				for _, s := range arr {
					if t := strings.TrimSpace(s); t != "" {
						in.ScenePrompts = append(in.ScenePrompts, t)
					}
				}
			} else {
				for _, ln := range strings.Split(strings.ReplaceAll(rawScenes, "\r\n", "\n"), "\n") {
					if t := strings.TrimSpace(ln); t != "" {
						in.ScenePrompts = append(in.ScenePrompts, t)
					}
				}
			}
		}
	}

	refs, err := readMultipartFiles(r, "refs", 2)
	if err != nil {
		return in, err.Error()
	}
	var refGalleryNames []string
	seenGallery := make(map[string]struct{})
	for _, entry := range r.MultipartForm.Value["ref_gallery"] {
		for _, fn := range strings.Split(entry, ",") {
			fn = strings.TrimSpace(fn)
			if fn == "" {
				continue
			}
			if _, dup := seenGallery[fn]; dup {
				continue
			}
			seenGallery[fn] = struct{}{}
			refGalleryNames = append(refGalleryNames, fn)
		}
	}
	if len(refs)+len(refGalleryNames) > 2 {
		return in, "MTV 参考图最多支持 2 张（本地上传与画廊选择合计）"
	}
	for _, fn := range refGalleryNames {
		if p.store == nil {
			return in, "未初始化作品画廊存储"
		}
		data, _, err := p.store.ReadFile("images", fn)
		if err != nil {
			return in, "无法读取作品画廊图片 " + fn + ": " + err.Error()
		}
		refs = append(refs, uploadedFile{
			Name:        fn,
			ContentType: detectImageContentType(fn, data),
			Data:        data,
		})
	}
	in.RefGallery = refGalleryNames
	for _, rf := range refs {
		norm, err := normalizeStaticReferenceImage(rf)
		if err != nil {
			return in, err.Error()
		}
		in.Refs = append(in.Refs, norm)
	}
	if (in.VideoMode == "fl2va" || in.VideoMode == "ref2va") && len(in.Refs) == 0 && !in.AutoKeyframes {
		return in, fmt.Sprintf("%s 图生视频模式请至少上传或从作品画廊选择 1 张参考图，或勾选「自动用 Z-Image-Turbo 生成关键帧」", strings.ToUpper(in.VideoMode))
	}
	in.VoiceID = strings.TrimSpace(r.FormValue("voice_id"))
	in.VoiceName = strings.TrimSpace(r.FormValue("voice_name"))
	if raw := strings.TrimSpace(r.FormValue("save_voice")); raw != "" {
		in.SaveVoice = parseBoolForm(raw)
	}
	if raw := strings.TrimSpace(r.FormValue("voice_auto_pitch")); raw != "" {
		in.VoiceAutoPitch = parseBoolForm(raw)
	}
	if vs, err := strconv.Atoi(strings.TrimSpace(r.FormValue("voice_steps"))); err == nil && vs >= 8 && vs <= 30 {
		in.VoiceSteps = vs
	}
	if vfiles, err := readMultipartFilesWithLimit(r, "voice_audio", 1, max(p.maxBytes, 100<<20)); err != nil {
		return in, err.Error()
	} else if len(vfiles) > 0 {
		in.VoiceAudio = vfiles[0].Data
		in.VoiceFileName = vfiles[0].Name
	}
	if (in.VoiceID != "" || len(in.VoiceAudio) > 0) && p.voiceClone == nil {
		return in, "未配置 AI 声纹克隆服务，无法为 MTV 应用自定义声纹"
	}
	return in, ""
}
