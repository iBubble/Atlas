package promptexpand

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// MusicComposeRequest specifies inputs for AI-assisted style prompt and structured lyrics generation.
type MusicComposeRequest struct {
	Theme  string `json:"theme"`
	Target string `json:"target"` // both | style | lyrics
	Lang   string `json:"lang"`   // auto | zh | en
	Style  string `json:"style"`
	Lyrics string `json:"lyrics"`
}

// MusicComposeResult holds generated YuE2-3B style prompt and sectioned lyrics.
type MusicComposeResult struct {
	Style     string `json:"style,omitempty"`
	Lyrics    string `json:"lyrics,omitempty"`
	ElapsedMS int64  `json:"elapsed_ms"`
}

// ComposeMusic turns a user theme/story prompt into YuE2-3B style tags and sectioned lyrics via Qwen3.8-27B.
func (e *Expander) ComposeMusic(ctx context.Context, req MusicComposeRequest) (MusicComposeResult, error) {
	started := time.Now()
	target := normalizeMusicTarget(req.Target)
	lang := normalizeMusicLang(req.Lang)
	theme := strings.TrimSpace(req.Theme)
	curStyle := strings.TrimSpace(req.Style)
	curLyrics := strings.TrimSpace(req.Lyrics)

	if theme == "" {
		theme = curStyle
	}
	if theme == "" {
		return MusicComposeResult{}, fmt.Errorf("请先输入创作主题或风格灵感")
	}
	if e == nil || e.llmBaseURL == "" {
		return MusicComposeResult{}, fmt.Errorf("未配置 LLM 服务地址")
	}

	reqCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	payload := map[string]any{
		"model": e.detectModel(reqCtx),
		"messages": []map[string]string{
			{"role": "system", "content": buildMusicComposeSystemPrompt(target, lang)},
			{"role": "user", "content": buildMusicComposeUserPrompt(theme, target, lang, curStyle, curLyrics)},
		},
		"temperature":          0.7,
		"max_tokens":           1200,
		"stream":               false,
		"chat_template_kwargs": map[string]any{"enable_thinking": false},
	}
	bodyBytes, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, e.llmBaseURL+"/v1/chat/completions", bytes.NewReader(bodyBytes))
	if err != nil {
		return MusicComposeResult{ElapsedMS: time.Since(started).Milliseconds()}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := e.client.Do(httpReq)
	if err != nil {
		return MusicComposeResult{ElapsedMS: time.Since(started).Milliseconds()}, fmt.Errorf("无法连接 Qwen3.8 作曲助手: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return MusicComposeResult{ElapsedMS: time.Since(started).Milliseconds()}, fmt.Errorf("Qwen3.8 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || len(out.Choices) == 0 {
		return MusicComposeResult{ElapsedMS: time.Since(started).Milliseconds()}, fmt.Errorf("解析 Qwen3.8 作曲响应失败")
	}

	style, lyrics, err := parseMusicComposeJSON(out.Choices[0].Message.Content, target)
	if err != nil {
		return MusicComposeResult{ElapsedMS: time.Since(started).Milliseconds()}, err
	}
	return MusicComposeResult{
		Style:     style,
		Lyrics:    lyrics,
		ElapsedMS: time.Since(started).Milliseconds(),
	}, nil
}

// HandleMusicCompose serves POST /api/music/compose-prompt under WebUI authentication.
func (e *Expander) HandleMusicCompose(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	var reqBody MusicComposeRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&reqBody); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "无效的 JSON 请求体"})
		return
	}
	res, err := e.ComposeMusic(r.Context(), reqBody)
	if err != nil {
		code := http.StatusBadGateway
		if strings.Contains(err.Error(), "请先输入") {
			code = http.StatusBadRequest
		}
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(res)
}

func normalizeMusicTarget(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "style":
		return "style"
	case "lyrics":
		return "lyrics"
	default:
		return "both"
	}
}

func normalizeMusicLang(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "zh", "zh-cn", "chinese":
		return "zh"
	case "en", "english":
		return "en"
	default:
		return "auto"
	}
}

func buildMusicComposeSystemPrompt(target, lang string) string {
	langRule := "Follow the language of the user's theme for lyrics (Chinese theme -> Mandarin Chinese lyrics; English theme -> English lyrics)."
	if lang == "zh" {
		langRule = "Write all lyrics strictly in natural, poetic Mandarin Chinese."
	} else if lang == "en" {
		langRule = "Write all lyrics strictly in natural, singable English."
	}

	styleSpec := `Style Prompt ("style"): concise comma-separated English musical tags specifically tailored for YuE2-3B (15-35 words), covering genre, mood/emotion, key instruments, vocal gender/timbre, atmosphere, and BPM (e.g. "melancholic mandopop ballad, sparse piano and warm cello, acoustic guitar, intimate emotional female vocal, late night rain atmosphere, 76 bpm"). Never output Chinese sentences or storytelling prose in "style".`
	lyricsSpec := `Sectioned Lyrics ("lyrics"): complete singable song lyrics formatted with YuE2-3B structural tags on their own lines: [intro], [verse], [pre-chorus] (optional), [chorus], [bridge], [outro]. Put a blank line between sections, keep lines rhythmic and natural to sing, and never include explanations or notes. ` + langRule

	switch target {
	case "style":
		return "You are an expert music producer crafting style tags for the YuE2-3B song generation model.\n" +
			styleSpec + "\nOutput ONLY a valid JSON object with key \"style\": {\"style\": \"...\"}."
	case "lyrics":
		return "You are a professional songwriter crafting structured lyrics for the YuE2-3B song generation model.\n" +
			lyricsSpec + "\nOutput ONLY a valid JSON object with key \"lyrics\": {\"lyrics\": \"...\"}."
	default:
		return "You are an expert music producer and songwriter crafting prompts for the YuE2-3B song generation model.\n" +
			styleSpec + "\n" + lyricsSpec +
			"\nOutput ONLY a valid JSON object with exact keys \"style\" and \"lyrics\": {\"style\": \"...\", \"lyrics\": \"...\"}."
	}
}

func buildMusicComposeUserPrompt(theme, target, lang, curStyle, curLyrics string) string {
	var b strings.Builder
	b.WriteString("Theme / Inspiration: ")
	b.WriteString(theme)
	b.WriteString("\nTarget: ")
	b.WriteString(target)
	b.WriteString("\nLyrics Language: ")
	b.WriteString(lang)
	if target == "lyrics" && curStyle != "" {
		b.WriteString("\nCurrent Music Style: ")
		b.WriteString(curStyle)
	}
	if target == "style" && curLyrics != "" {
		b.WriteString("\nExisting Lyrics Context:\n")
		b.WriteString(curLyrics)
	}
	return b.String()
}

func parseMusicComposeJSON(raw, target string) (string, string, error) {
	cleaned := thinkTagRe.ReplaceAllString(raw, "")
	cleaned = strings.TrimSpace(cleaned)
	start := strings.IndexByte(cleaned, '{')
	end := strings.LastIndexByte(cleaned, '}')
	if start >= 0 && end > start {
		cleaned = cleaned[start : end+1]
	}
	var parsed struct {
		Style  string `json:"style"`
		Lyrics string `json:"lyrics"`
	}
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		return "", "", fmt.Errorf("Qwen3.8 返回格式非有效 JSON: %w", err)
	}
	style := CleanPrompt(parsed.Style)
	lyrics := strings.TrimSpace(strings.ReplaceAll(parsed.Lyrics, "\r\n", "\n"))
	if target != "lyrics" && style == "" {
		return "", "", fmt.Errorf("Qwen3.8 未生成有效风格提示词")
	}
	if target != "style" && lyrics == "" {
		return "", "", fmt.Errorf("Qwen3.8 未生成有效分段歌词")
	}
	return style, lyrics, nil
}

// GenerateMTVStoryboard crafts clipCount cohesive English visual scene prompts for MiniMax-H3 MTV generation.
func (e *Expander) GenerateMTVStoryboard(ctx context.Context, style, lyrics, theme string, clipCount int, videoMode string) ([]string, int64, error) {
	started := time.Now()
	if clipCount < 1 {
		clipCount = 1
	} else if clipCount > 4 {
		clipCount = 4
	}
	fallback := buildMTVStoryboardFallback(style, lyrics, theme, clipCount)
	if e == nil || e.llmBaseURL == "" {
		return fallback, time.Since(started).Milliseconds(), fmt.Errorf("未配置 LLM 服务")
	}

	reqCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	sysPrompt := fmt.Sprintf(
		"You are an award-winning music video (MTV) director crafting cinematic visual prompts for MiniMax-H3 (%s mode). "+
			"Based on the song style, lyrics, and theme, design %d sequential, visually cohesive MTV scenes forming a continuous story arc. "+
			"For EACH scene, write ONE vivid English paragraph (80-130 words) specifying setting, subject appearance & emotion, natural body movement, camera motion, lighting color palette, and atmospheric details. "+
			"Avoid depicting visible singing lip-sync closeups; focus on evocative cinematic storytelling and mood. "+
			"Output ONLY valid JSON: {\"scenes\": [\"scene 1 prompt\", ...]} with exactly %d items.",
		strings.TrimSpace(videoMode), clipCount, clipCount,
	)
	var userB strings.Builder
	if t := strings.TrimSpace(theme); t != "" {
		userB.WriteString("Theme: " + t + "\n")
	}
	if s := strings.TrimSpace(style); s != "" {
		userB.WriteString("Music Style: " + s + "\n")
	}
	if l := strings.TrimSpace(lyrics); l != "" {
		if len([]rune(l)) > 900 {
			l = string([]rune(l)[:900])
		}
		userB.WriteString("Lyrics:\n" + l + "\n")
	}

	payload := map[string]any{
		"model": e.detectModel(reqCtx),
		"messages": []map[string]string{
			{"role": "system", "content": sysPrompt},
			{"role": "user", "content": userB.String()},
		},
		"temperature":          0.7,
		"max_tokens":           1200,
		"stream":               false,
		"chat_template_kwargs": map[string]any{"enable_thinking": false},
	}
	rawBody, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, e.llmBaseURL+"/v1/chat/completions", bytes.NewReader(rawBody))
	if err != nil {
		return fallback, time.Since(started).Milliseconds(), err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		return fallback, time.Since(started).Milliseconds(), err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fallback, time.Since(started).Milliseconds(), fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || len(out.Choices) == 0 {
		return fallback, time.Since(started).Milliseconds(), fmt.Errorf("空分镜响应")
	}
	scenes := parseMTVScenesJSON(out.Choices[0].Message.Content, clipCount)
	if len(scenes) == 0 {
		return fallback, time.Since(started).Milliseconds(), fmt.Errorf("分镜解析失败")
	}
	for len(scenes) < clipCount {
		scenes = append(scenes, fallback[len(scenes)])
	}
	return scenes[:clipCount], time.Since(started).Milliseconds(), nil
}

func parseMTVScenesJSON(raw string, want int) []string {
	cleaned := thinkTagRe.ReplaceAllString(raw, "")
	cleaned = strings.TrimSpace(cleaned)
	start := strings.IndexByte(cleaned, '{')
	end := strings.LastIndexByte(cleaned, '}')
	if start >= 0 && end > start {
		cleaned = cleaned[start : end+1]
	}
	var parsed struct {
		Scenes []string `json:"scenes"`
	}
	if json.Unmarshal([]byte(cleaned), &parsed) != nil {
		return nil
	}
	out := make([]string, 0, want)
	for _, s := range parsed.Scenes {
		if c := CleanPrompt(s); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func buildMTVStoryboardFallback(style, lyrics, theme string, clipCount int) []string {
	mood := strings.TrimSpace(style)
	if mood == "" {
		mood = strings.TrimSpace(theme)
	}
	if mood == "" && strings.TrimSpace(lyrics) != "" {
		mood = "emotional narrative song"
	}
	if mood == "" {
		mood = "cinematic music atmosphere"
	}
	templates := []string{
		"Photorealistic cinematic wide tracking shot opening an atmospheric music video inspired by " + mood + ". Soft volumetric light, slow drifting camera movement, rich depth of field, moody film color grading, subtle motion in wind and reflections.",
		"Cinematic medium shot capturing an emotional turning point in a music video matching " + mood + ". Expressive natural lighting contrast, smooth dolly push-in, realistic human silhouette and environment texture, dramatic film atmosphere.",
		"Dynamic sweeping cinematic shot elevating the chorus climax of a music video inspired by " + mood + ". Golden rim light, gentle lens flare, flowing motion, crisp 35mm film optics and rich depth.",
		"Poetic slow-motion closing shot fading into quiet dusk inspired by " + mood + ". Gentle crane pull-back, lingering atmospheric haze, warm-to-cool twilight gradient, peaceful visual resolution.",
	}
	out := make([]string, 0, clipCount)
	for i := 0; i < clipCount; i++ {
		out = append(out, templates[i%len(templates)])
	}
	return out
}
