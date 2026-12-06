package promptexpand

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// MTVSegmentPlan describes one lyric-aligned video segment for MiniMax-H3 MTV creation.
type MTVSegmentPlan struct {
	Section      string  `json:"section"`
	LyricExcerpt string  `json:"lyric_excerpt"`
	Duration     float64 `json:"duration"`
	Prompt       string  `json:"prompt"`
}

// MTVStoryboardRequest specifies inputs for generating lyric-aligned MTV video segments.
type MTVStoryboardRequest struct {
	Style         string
	Lyrics        string
	Theme         string
	VideoMode     string
	SongDurationS float64
	ClipCount     int
	ClipDuration  float64
	CoverFullSong bool
	LipSync       bool
}

var sectionTagLineRe = regexp.MustCompile(`^\s*\[([^\]]+)\]\s*$`)

// SplitLyricSections parses structured [verse]/[chorus] lyric blocks or groups plain lines into stanzas.
func SplitLyricSections(lyrics string) []MTVSegmentPlan {
	lines := strings.Split(strings.ReplaceAll(lyrics, "\r\n", "\n"), "\n")
	var sections []MTVSegmentPlan
	curTag := "[section]"
	var buf []string
	flush := func() {
		excerpt := strings.TrimSpace(strings.Join(buf, "\n"))
		if excerpt != "" || (curTag != "[section]" && len(sections) == 0) {
			sections = append(sections, MTVSegmentPlan{
				Section:      curTag,
				LyricExcerpt: excerpt,
			})
		} else if curTag != "[section]" {
			sections = append(sections, MTVSegmentPlan{
				Section:      curTag,
				LyricExcerpt: curTag + " instrumental / atmosphere",
			})
		}
		buf = nil
	}
	hasTags := false
	for _, raw := range lines {
		ln := strings.TrimSpace(raw)
		if ln == "" {
			if !hasTags && len(buf) > 0 {
				flush()
			}
			continue
		}
		if sectionTagLineRe.MatchString(ln) {
			if len(buf) > 0 || hasTags {
				flush()
			}
			hasTags = true
			curTag = ln
			continue
		}
		buf = append(buf, ln)
	}
	if len(buf) > 0 || (hasTags && curTag != "[section]") {
		flush()
	}
	return sections
}

// GenerateLyricMTVStoryboard creates lyric-aligned segmented video prompts (1..16 segments) via Qwen3.8-27B.
func (e *Expander) GenerateLyricMTVStoryboard(ctx context.Context, req MTVStoryboardRequest) ([]MTVSegmentPlan, int64, error) {
	started := time.Now()
	clipDur := req.ClipDuration
	if clipDur < 4 || clipDur > 15 {
		clipDur = 15
	}
	sections := SplitLyricSections(req.Lyrics)
	aiDecidesCount := req.ClipCount <= 0
	want := req.ClipCount
	if want <= 0 {
		if req.CoverFullSong && req.SongDurationS > 0 {
			effPerClip := max(3.4, clipDur-0.5)
			want = int(math.Ceil(req.SongDurationS / effPerClip))
		} else if len(sections) > 0 {
			want = len(sections)
		} else {
			want = 4
		}
	}
	if want < 1 {
		want = 1
	}
	if want > 24 {
		want = 24
	}

	fallback := buildLyricMTVFallback(req.Style, req.Theme, sections, want, clipDur, req.SongDurationS, req.LipSync)
	if e == nil || e.llmBaseURL == "" {
		return fallback, time.Since(started).Milliseconds(), fmt.Errorf("未配置 LLM 服务")
	}

	reqCtx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()

	var countRule string
	if !aiDecidesCount {
		countRule = fmt.Sprintf("1) Output EXACTLY %d cohesive scenes progressing chronologically through the song.\n", want)
	} else if req.CoverFullSong && req.SongDurationS > 0 {
		needSum := req.SongDurationS + float64(max(0, want-1))*0.5
		maxScenes := min(24, want+2)
		maxSum := needSum + 16.0
		countRule = fmt.Sprintf(
			"1) Song length is %.1f seconds. YOU choose the ideal cohesive scene count between %d and %d scenes (NEVER exceed %d scenes) so that sum(duration) lands tightly between %.1f and %.1f seconds (zero clip repetition, zero wasted footage). STRICTLY GROUP 2-4 consecutive lyric lines into each 11-15s narrative scene—NEVER make one clip per lyric line.\n",
			req.SongDurationS, want, maxScenes, maxScenes, needSum, maxSum,
		)
	} else {
		countRule = "1) YOU decide the optimal number of cohesive cinematic scenes (between 3 and 8 scenes) based on the song's stanza structure. STRICTLY GROUP 2-4 consecutive lyric lines into each scene—NEVER make one scene per lyric line.\n"
	}

	shotRule := `4) For each scene's "prompt", write ONE vivid cinematic English paragraph (55-85 words) capturing the narrative imagery, protagonist continuity, action, camera movement, and lighting across the MTV—avoiding close-up lip-sync singing.`
	if req.LipSync {
		shotRule = `4) For each scene's "prompt", write ONE vivid cinematic English paragraph (55-85 words) capturing protagonist continuity, lighting, and atmosphere. LIP-SYNC DIRECTIVE: For every segment with vocal lyrics (non-instrumental), frame a steady eye-level chest-up medium close-up shot of the lead singer facing the camera with clearly visible moving lips, unobstructed lower face (no microphone or hand covering mouth), and clean frontal key lighting; reserve wide scenery shots ONLY for instrumental intros, bridges, or outros.`
	}

	sysPrompt := fmt.Sprintf(
		"You are an expert MTV director designing sequential MiniMax-H3 (%s mode) video scenes aligned to a song's story and mood.\n"+
			"Rules:\n"+
			"%s"+
			"2) Map each scene to the grouped lyric section it represents: copy a concise verbatim excerpt in the lyrics' ORIGINAL language (Chinese/English as written, do NOT translate it) into \"lyric_excerpt\", and put the section label like \"[verse 1]\" into \"section\".\n"+
			"3) Set \"duration\" per scene between 4 and 15 seconds (13-15s for sweeping verses/choruses/outros, 6-11s for dynamic transitions).\n"+
			"%s\n"+
			"Output ONLY valid JSON: {\"segments\":[{\"section\":\"...\",\"lyric_excerpt\":\"...\",\"duration\":%.0f,\"prompt\":\"...\"}]}",
		strings.TrimSpace(req.VideoMode), countRule, shotRule, clipDur,
	)

	var userB strings.Builder
	if req.SongDurationS > 0 {
		userB.WriteString(fmt.Sprintf("Total Song Duration: %.1f seconds\n", req.SongDurationS))
	}
	if t := strings.TrimSpace(req.Theme); t != "" {
		userB.WriteString("Theme: " + t + "\n")
	}
	if s := strings.TrimSpace(req.Style); s != "" {
		userB.WriteString("Music Style: " + s + "\n")
	}
	if l := strings.TrimSpace(req.Lyrics); l != "" {
		if len([]rune(l)) > 2400 {
			l = string([]rune(l)[:2400])
		}
		userB.WriteString("Full Lyrics:\n" + l + "\n")
	}

	payload := map[string]any{
		"model": e.detectModel(reqCtx),
		"messages": []map[string]string{
			{"role": "system", "content": sysPrompt},
			{"role": "user", "content": userB.String()},
		},
		"temperature":          0.65,
		"max_tokens":           3400,
		"stream":               false,
		"chat_template_kwargs": map[string]any{"enable_thinking": false},
	}
	rawBody, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, e.llmBaseURL+"/v1/chat/completions", bytes.NewReader(rawBody))
	if err != nil {
		return fallback, time.Since(started).Milliseconds(), err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 180 * time.Second}
	resp, err := client.Do(httpReq)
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
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out); err != nil || len(out.Choices) == 0 {
		return fallback, time.Since(started).Milliseconds(), fmt.Errorf("空分段分镜响应")
	}
	segs := parseMTVSegmentsJSON(out.Choices[0].Message.Content, want, clipDur)
	if len(segs) == 0 {
		return fallback, time.Since(started).Milliseconds(), fmt.Errorf("分段分镜 JSON 解析失败")
	}
	if !aiDecidesCount {
		for len(segs) < want {
			segs = append(segs, fallback[len(segs)%len(fallback)])
		}
		return segs[:want], time.Since(started).Milliseconds(), nil
	}
	// AI 自主决定模式：若要求全曲覆盖且不重复播放，检查总有效时长（扣去 0.5s 转场交叠）
	if req.CoverFullSong && req.SongDurationS > 0 {
		effSum := func(list []MTVSegmentPlan) float64 {
			s := 0.0
			for i, item := range list {
				s += item.Duration
				if i > 0 {
					s -= 0.5
				}
			}
			return s
		}
		for effSum(segs) < req.SongDurationS-0.1 && len(segs) < 24 {
			extIdx := min(len(segs), len(fallback)-1)
			extra := fallback[extIdx]
			extra.Section = fmt.Sprintf("[outro / bridge %d]", len(segs)+1)
			segs = append(segs, extra)
		}
	}
	if len(segs) > 24 {
		segs = segs[:24]
	}
	return segs, time.Since(started).Milliseconds(), nil
}

func parseMTVSegmentsJSON(raw string, want int, defaultDur float64) []MTVSegmentPlan {
	cleaned := thinkTagRe.ReplaceAllString(raw, "")
	cleaned = strings.TrimSpace(cleaned)
	start := strings.IndexByte(cleaned, '{')
	end := strings.LastIndexByte(cleaned, '}')
	if start >= 0 && end > start {
		cleaned = cleaned[start : end+1]
	}
	var parsed struct {
		Segments []MTVSegmentPlan `json:"segments"`
		Scenes   []string         `json:"scenes"`
	}
	if json.Unmarshal([]byte(cleaned), &parsed) != nil {
		return nil
	}
	if len(parsed.Segments) == 0 && len(parsed.Scenes) > 0 {
		for i, sc := range parsed.Scenes {
			if p := CleanPrompt(sc); p != "" {
				parsed.Segments = append(parsed.Segments, MTVSegmentPlan{
					Section:  fmt.Sprintf("第 %d 段", i+1),
					Duration: defaultDur,
					Prompt:   p,
				})
			}
		}
	}
	out := make([]MTVSegmentPlan, 0, want)
	for i, seg := range parsed.Segments {
		prompt := CleanPrompt(seg.Prompt)
		if prompt == "" {
			continue
		}
		dur := seg.Duration
		if dur < 4 || dur > 15 {
			dur = defaultDur
		}
		sec := strings.TrimSpace(seg.Section)
		if sec == "" {
			sec = fmt.Sprintf("第 %d 段", i+1)
		}
		out = append(out, MTVSegmentPlan{
			Section:      sec,
			LyricExcerpt: strings.TrimSpace(seg.LyricExcerpt),
			Duration:     dur,
			Prompt:       prompt,
		})
	}
	return out
}

func buildLyricMTVFallback(style, theme string, sections []MTVSegmentPlan, want int, clipDur, songDurS float64, lipSync bool) []MTVSegmentPlan {
	mood := strings.TrimSpace(style)
	if mood == "" {
		mood = strings.TrimSpace(theme)
	}
	if mood == "" {
		mood = "cinematic emotional music"
	}
	perDur := clipDur
	if songDurS > 0 && want > 0 {
		est := math.Ceil(songDurS / float64(want))
		if est >= 4 && est <= 15 {
			perDur = est
		}
	}
	shotAngles := []string{
		"wide establishing aerial dolly shot with deep atmospheric perspective",
		"slow Steadicam side-tracking medium shot in moody ambient backlight",
		"intimate handheld profile shot with shallow depth of field and soft lens bokeh",
		"sweeping crane pullback revealing dramatic horizon light and reflections",
		"low-angle forward push capturing dynamic silhouette motion and environmental textures",
		"serene golden-hour wide shot fading gently into quiet twilight atmosphere",
	}
	out := make([]MTVSegmentPlan, 0, want)
	for i := 0; i < want; i++ {
		secLabel := fmt.Sprintf("第 %d 段", i+1)
		excerpt := ""
		if len(sections) > 0 {
			srcIdx := (i * len(sections)) / want
			secLabel = sections[srcIdx].Section
			excerpt = sections[srcIdx].LyricExcerpt
		}
		angle := shotAngles[i%len(shotAngles)]
		lowerSec := strings.ToLower(secLabel)
		lowerExc := strings.ToLower(excerpt)
		hasVocal := lipSync && strings.TrimSpace(excerpt) != "" &&
			!strings.Contains(lowerExc, "instrumental") &&
			!strings.Contains(lowerSec, "[intro]") &&
			!strings.Contains(lowerSec, "[outro]")
		prompt := fmt.Sprintf(
			"Photorealistic cinematic music video scene %d matching %s (%s), %s, natural expressive protagonist action, cohesive color grading and 35mm film grain.",
			i+1, mood, secLabel, angle,
		)
		if hasVocal {
			prompt = fmt.Sprintf(
				"Photorealistic cinematic chest-up medium close-up of the lead singer matching %s (%s), front-facing toward the camera at eye level, singing expressively with clearly visible moving lips and unobstructed lower face, soft frontal key lighting and 35mm film grain.",
				mood, secLabel,
			)
		}
		out = append(out, MTVSegmentPlan{
			Section:      secLabel,
			LyricExcerpt: excerpt,
			Duration:     perDur,
			Prompt:       prompt,
		})
	}
	return out
}
