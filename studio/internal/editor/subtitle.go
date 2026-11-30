package editor

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"srvor-studio/internal/storage"
)

// BuildSRT 根据编辑工程中的字幕条目生成标准 SRT 字幕文本。
func BuildSRT(ep storage.EditorProject) string {
	items := collectValidSubtitles(ep.Subtitles)
	if len(items) == 0 {
		return ""
	}
	var sb strings.Builder
	for i, it := range items {
		text := normalizeSRTText(it.Text)
		fmt.Fprintf(&sb, "%d\n%s --> %s\n%s\n\n",
			i+1, formatSRTTime(it.Start), formatSRTTime(it.End), text)
	}
	return sb.String()
}

func collectValidSubtitles(src []storage.SubtitleItem) []storage.SubtitleItem {
	out := make([]storage.SubtitleItem, 0, len(src))
	for _, it := range src {
		if strings.TrimSpace(it.Text) == "" || it.End <= it.Start {
			continue
		}
		if it.Start < 0 {
			it.Start = 0
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		return out[i].End < out[j].End
	})
	return out
}

func normalizeSRTText(text string) string {
	s := strings.ReplaceAll(text, "\r\n", "\n")
	return strings.TrimSpace(s)
}

func formatSRTTime(sec float64) string {
	totalMS := int64(math.Round(math.Max(0, sec) * 1000))
	ms := totalMS % 1000
	totalS := totalMS / 1000
	s := totalS % 60
	totalM := totalS / 60
	m := totalM % 60
	h := totalM / 60
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, ms)
}

// HexToASSBGR 将网页十六进制颜色 (#RRGGBB 或 #RGB) 转换为 ASS 倒序 BGR 字符串 (BBGGRR)。
func HexToASSBGR(hexColor string) string {
	s := strings.TrimSpace(hexColor)
	s = strings.TrimPrefix(s, "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return "FFFFFF"
	}
	if _, err := strconv.ParseUint(s, 16, 32); err != nil {
		return "FFFFFF"
	}
	s = strings.ToUpper(s)
	// RGB -> BGR 倒序: RR GG BB => BB GG RR
	return s[4:6] + s[2:4] + s[0:2]
}

// OpacityToASSAlpha 将不透明度 [0, 1] 转换为 ASS 两位十六进制透明度 (00=不透明, FF=完全透明)。
func OpacityToASSAlpha(opacity float64) string {
	if math.IsNaN(opacity) {
		opacity = 1.0
	}
	if opacity < 0 {
		opacity = 0
	} else if opacity > 1 {
		opacity = 1
	}
	alpha := int(math.Round((1.0 - opacity) * 255.0))
	if alpha < 0 {
		alpha = 0
	} else if alpha > 255 {
		alpha = 255
	}
	return fmt.Sprintf("%02X", alpha)
}

// HexToASSColor 将网页颜色与不透明度组合为标准 ASS 颜色格式 (&HAABBGGRR)。
func HexToASSColor(hexColor string, opacity float64) string {
	return "&H" + OpacityToASSAlpha(opacity) + HexToASSBGR(hexColor)
}
