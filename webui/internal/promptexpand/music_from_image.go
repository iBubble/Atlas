package promptexpand

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// MusicImageInput describes a single normalized image sent to Qwen3.8-27B vision analysis.
type MusicImageInput struct {
	Name        string
	ContentType string
	Data        []byte
}

// MusicFromImageRequest specifies inputs for image-to-song composition.
type MusicFromImageRequest struct {
	Images    []MusicImageInput
	Hint      string
	Target    string // both | style | lyrics
	Lang      string // auto | zh | en
	VocalPref string // auto | female | male | duet | instrumental
}

// MusicFromImageResult holds visual scene summary, song title, YuE2 style prompt, and sectioned lyrics.
type MusicFromImageResult struct {
	SceneSummary string `json:"scene_summary,omitempty"`
	Title        string `json:"title,omitempty"`
	Style        string `json:"style,omitempty"`
	Lyrics       string `json:"lyrics,omitempty"`
	ElapsedMS    int64  `json:"elapsed_ms"`
}

// ComposeMusicFromImages uses Qwen3.8-27B multimodal vision understanding to compose style and lyrics from 1-4 images.
func (e *Expander) ComposeMusicFromImages(ctx context.Context, req MusicFromImageRequest) (MusicFromImageResult, error) {
	started := time.Now()
	if len(req.Images) == 0 {
		return MusicFromImageResult{}, fmt.Errorf("请至少上传或选择 1 张图片")
	}
	if len(req.Images) > 4 {
		return MusicFromImageResult{}, fmt.Errorf("最多支持 4 张图片")
	}
	if e == nil || e.llmBaseURL == "" {
		return MusicFromImageResult{}, fmt.Errorf("未配置 LLM 服务地址")
	}

	target := normalizeMusicTarget(req.Target)
	lang := normalizeMusicImageLang(req.Lang, req.Hint)
	vocal := normalizeMusicVocalPref(req.VocalPref)

	contentParts := make([]map[string]any, 0, len(req.Images)+1)
	for _, img := range req.Images {
		if len(img.Data) == 0 {
			continue
		}
		mimeType := strings.TrimSpace(img.ContentType)
		if mimeType == "" {
			mimeType = "image/jpeg"
		}
		contentParts = append(contentParts, map[string]any{
			"type":      "image_url",
			"image_url": map[string]string{"url": "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(img.Data)},
		})
	}
	if len(contentParts) == 0 {
		return MusicFromImageResult{}, fmt.Errorf("图片内容为空，请重新上传或选择")
	}

	userText := fmt.Sprintf("Images: %d\nTarget: %s\nLyrics Language: %s\nVocal Preference: %s", len(contentParts), target, lang, vocal)
	if hint := strings.TrimSpace(req.Hint); hint != "" {
		userText += "\nAdditional Inspiration / Mood Hint: " + hint
	}
	contentParts = append(contentParts, map[string]any{"type": "text", "text": userText})

	reqCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	payload := map[string]any{
		"model": e.detectModel(reqCtx),
		"messages": []map[string]any{
			{"role": "system", "content": buildMusicFromImageSystemPrompt(target, lang, vocal, len(contentParts)-1)},
			{"role": "user", "content": contentParts},
		},
		"temperature":          0.7,
		"max_tokens":           1400,
		"stream":               false,
		"chat_template_kwargs": map[string]any{"enable_thinking": false},
	}
	bodyBytes, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, e.llmBaseURL+"/v1/chat/completions", bytes.NewReader(bodyBytes))
	if err != nil {
		return MusicFromImageResult{ElapsedMS: time.Since(started).Milliseconds()}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := e.client.Do(httpReq)
	if err != nil {
		return MusicFromImageResult{ElapsedMS: time.Since(started).Milliseconds()}, fmt.Errorf("无法连接 Qwen3.8 多模态看图作曲服务: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return MusicFromImageResult{ElapsedMS: time.Since(started).Milliseconds()}, fmt.Errorf("Qwen3.8 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || len(out.Choices) == 0 {
		return MusicFromImageResult{ElapsedMS: time.Since(started).Milliseconds()}, fmt.Errorf("解析 Qwen3.8 看图作曲响应失败")
	}

	res, err := parseMusicFromImageJSON(out.Choices[0].Message.Content, target)
	if err != nil {
		return MusicFromImageResult{ElapsedMS: time.Since(started).Milliseconds()}, err
	}
	res.ElapsedMS = time.Since(started).Milliseconds()
	return res, nil
}

func normalizeMusicImageLang(raw, hint string) string {
	lang := normalizeMusicLang(raw)
	if lang != "auto" {
		return lang
	}
	cleanHint := strings.TrimSpace(hint)
	if cleanHint == "" {
		return "zh"
	}
	for _, r := range cleanHint {
		if r > 127 {
			return "zh"
		}
	}
	return "en"
}

func normalizeMusicVocalPref(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "female", "male", "duet", "instrumental":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "auto"
	}
}

func buildMusicFromImageSystemPrompt(target, lang, vocal string, imgCount int) string {
	imgNarrative := "Carefully observe the visual subject, composition, colors, lighting, mood, atmosphere, and subtle details in the image."
	if imgCount > 1 {
		imgNarrative = fmt.Sprintf("Carefully observe all %d images in sequence, connecting their subjects, colors, lighting, mood, and scenes into a cohesive emotional story arc.", imgCount)
	}

	langRule := "Write all lyrics strictly in natural, poetic Mandarin Chinese."
	if lang == "en" {
		langRule = "Write all lyrics strictly in natural, singable English."
	}

	vocalRule := "Choose the most fitting vocal timbre (e.g. expressive female vocal, warm male vocal, or duet) matching the visual atmosphere."
	lyricsVocalRule := ""
	switch vocal {
	case "female":
		vocalRule = `Explicitly include female vocal timbre tags in "style" (e.g. expressive female vocal).`
	case "male":
		vocalRule = `Explicitly include male vocal timbre tags in "style" (e.g. warm emotive male vocal).`
	case "duet":
		vocalRule = `Explicitly include male and female duet vocal tags in "style" (e.g. intimate male and female duet vocals).`
	case "instrumental":
		vocalRule = `Must specify instrumental music in "style" including "instrumental, no vocals".`
		lyricsVocalRule = `Since Vocal Preference is instrumental, output ONLY structural arrangement tags ([intro], [verse], [chorus], [bridge], [outro]) separated by blank lines with NO sung lyric words.`
	}

	summarySpec := `Visual Scene Summary ("scene_summary"): concise, poetic Simplified Chinese appreciation (45-100 Chinese characters) capturing the visual mood, imagery, and emotional core.`
	titleSpec := `Song Title ("title"): short fitting title (2-16 characters).`
	styleSpec := `Style Prompt ("style"): concise comma-separated English musical tags tailored for YuE2-3B (15-35 words), covering genre, mood, key instruments, vocal/instrumental tags, atmosphere, and BPM. ` + vocalRule + ` Never output Chinese sentences in "style".`
	lyricsSpec := `Sectioned Lyrics ("lyrics"): complete singable song lyrics formatted with YuE2-3B structural tags on their own lines: [intro], [verse], [pre-chorus] (optional), [chorus], [bridge], [outro]. Put a blank line between sections, no notes or explanations. `
	if lyricsVocalRule != "" {
		lyricsSpec += lyricsVocalRule
	} else {
		lyricsSpec += langRule
	}

	var keysHint string
	switch target {
	case "style":
		keysHint = `Output ONLY a valid JSON object (no Markdown fences, no thinking) with keys "scene_summary", "title", and "style".`
	case "lyrics":
		keysHint = `Output ONLY a valid JSON object (no Markdown fences, no thinking) with keys "scene_summary", "title", and "lyrics".`
	default:
		keysHint = `Output ONLY a valid JSON object (no Markdown fences, no thinking) with exact keys "scene_summary", "title", "style", and "lyrics".`
	}

	return "You are a sensitive, experienced music producer and songwriter composing music inspired by visual art and photography for the YuE2-3B model.\n" +
		imgNarrative + "\n" +
		summarySpec + "\n" + titleSpec + "\n" + styleSpec + "\n" + lyricsSpec + "\n" + keysHint
}

func parseMusicFromImageJSON(raw, target string) (MusicFromImageResult, error) {
	cleaned := thinkTagRe.ReplaceAllString(raw, "")
	cleaned = strings.TrimSpace(cleaned)
	start := strings.IndexByte(cleaned, '{')
	end := strings.LastIndexByte(cleaned, '}')
	if start >= 0 && end > start {
		cleaned = cleaned[start : end+1]
	}
	var parsed struct {
		SceneSummary string `json:"scene_summary"`
		Title        string `json:"title"`
		Style        string `json:"style"`
		Lyrics       string `json:"lyrics"`
	}
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		return MusicFromImageResult{}, fmt.Errorf("Qwen3.8 返回格式非有效 JSON: %w", err)
	}
	res := MusicFromImageResult{
		SceneSummary: strings.TrimSpace(strings.Trim(parsed.SceneSummary, "\"'“”` \t\r\n")),
		Title:        strings.TrimSpace(strings.Trim(parsed.Title, "\"'“”`《》 \t\r\n")),
		Style:        CleanPrompt(parsed.Style),
		Lyrics:       strings.TrimSpace(strings.ReplaceAll(parsed.Lyrics, "\r\n", "\n")),
	}
	if target != "lyrics" && res.Style == "" {
		return MusicFromImageResult{}, fmt.Errorf("Qwen3.8 未能从图片生成有效曲风提示词")
	}
	if target != "style" && res.Lyrics == "" {
		return MusicFromImageResult{}, fmt.Errorf("Qwen3.8 未能从图片生成有效分段歌词")
	}
	return res, nil
}
