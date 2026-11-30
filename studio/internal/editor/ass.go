package editor

import (
	"fmt"
	"math"
	"strings"

	"srvor-studio/internal/storage"
)

// BuildASS 根据编辑工程画布尺寸与逐条字幕样式生成 ASS v4+ 完整脚本。
func BuildASS(ep storage.EditorProject) string {
	w, h := ep.Width, ep.Height
	if w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 720
	}
	marginLR := int(math.Max(24, float64(w)*0.04))
	marginV := int(math.Max(20, float64(h)*0.05))

	var sb strings.Builder
	sb.WriteString("[Script Info]\n")
	sb.WriteString("ScriptType: v4.00+\n")
	fmt.Fprintf(&sb, "PlayResX: %d\n", w)
	fmt.Fprintf(&sb, "PlayResY: %d\n", h)
	sb.WriteString("WrapStyle: 2\n")
	sb.WriteString("ScaledBorderAndShadow: yes\n\n")

	sb.WriteString("[V4+ Styles]\n")
	sb.WriteString("Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, ")
	sb.WriteString("Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, ")
	sb.WriteString("Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n")
	fmt.Fprintf(&sb, "Style: Default,Noto Sans CJK SC,36,&H00FFFFFF,&H000000FF,&H00000000,&H80000000,0,0,0,0,100,100,0,0,1,2,1,5,%d,%d,%d,1\n",
		marginLR, marginLR, marginV)
	fmt.Fprintf(&sb, "Style: Boxed,Noto Sans CJK SC,36,&H00FFFFFF,&H000000FF,&H80000000,&H80000000,0,0,0,0,100,100,0,0,3,8,0,5,%d,%d,%d,1\n\n",
		marginLR, marginLR, marginV)

	sb.WriteString("[Events]\n")
	sb.WriteString("Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")

	items := collectValidSubtitles(ep.Subtitles)
	for _, it := range items {
		styleName := "Default"
		if it.BGEnabled {
			styleName = "Boxed"
		}
		layer := 0
		if it.Kind == "title" || it.Kind == "badge" {
			layer = 1
		}
		tags := buildASSTags(it, w, h)
		body := escapeASSText(it.Text)
		fmt.Fprintf(&sb, "Dialogue: %d,%s,%s,%s,,0,0,0,,{%s}%s\n",
			layer, formatASSTime(it.Start), formatASSTime(it.End), styleName, tags, body)
	}
	return sb.String()
}

func buildASSTags(it storage.SubtitleItem, width, height int) string {
	var tags strings.Builder

	fontName := strings.TrimSpace(it.FontFamily)
	if fontName == "" {
		fontName = "Noto Sans CJK SC"
	}
	fontName = strings.NewReplacer("{", "", "}", "", "\\", "").Replace(fontName)

	fontSize := it.FontSize
	if fontSize <= 0 {
		fontSize = 36
	}
	boldVal := 0
	if it.Bold {
		boldVal = 1
	}
	italicVal := 0
	if it.Italic {
		italicVal = 1
	}

	textColor := strings.TrimSpace(it.Color)
	if textColor == "" {
		textColor = "#FFFFFF"
	}
	textOpacity := clampUnit(it.Opacity)
	fmt.Fprintf(&tags, "\\fn%s\\fs%d\\b%d\\i%d\\c&H%s&\\1a&H%s&",
		fontName, fontSize, boldVal, italicVal, HexToASSBGR(textColor), OpacityToASSAlpha(textOpacity))

	if it.BGEnabled {
		bgColor := strings.TrimSpace(it.BGColor)
		if bgColor == "" {
			bgColor = "#000000"
		}
		pad := math.Max(6, math.Round(float64(fontSize)*0.22))
		shad := math.Max(0, it.Shadow)
		fmt.Fprintf(&tags, "\\3c&H%s&\\3a&H%s&\\bord%.1f\\4c&H000000&\\4a&H80&\\shad%.1f",
			HexToASSBGR(bgColor), OpacityToASSAlpha(clampUnit(it.BGOpacity)), pad, shad)
	} else {
		outColor := strings.TrimSpace(it.OutlineColor)
		if outColor == "" {
			outColor = "#000000"
		}
		outWidth := math.Max(0, it.OutlineWidth)
		shad := math.Max(0, it.Shadow)
		fmt.Fprintf(&tags, "\\3c&H%s&\\3a&H00&\\bord%.1f\\4c&H000000&\\4a&H80&\\shad%.1f",
			HexToASSBGR(outColor), outWidth, shad)
	}

	an := assAlignment(it.Align)
	posX, posY := resolveSubtitlePos(it)
	px := posX / 100.0 * float64(width)
	py := posY / 100.0 * float64(height)
	fmt.Fprintf(&tags, "\\an%d\\pos(%.1f,%.1f)", an, px, py)

	if it.FadeInMS > 0 || it.FadeOutMS > 0 {
		fi := maxInt(0, it.FadeInMS)
		fo := maxInt(0, it.FadeOutMS)
		fmt.Fprintf(&tags, "\\fad(%d,%d)", fi, fo)
	}
	return tags.String()
}

func assAlignment(align string) int {
	switch strings.ToLower(strings.TrimSpace(align)) {
	case "left":
		return 4
	case "right":
		return 6
	default:
		return 5
	}
}

func resolveSubtitlePos(it storage.SubtitleItem) (float64, float64) {
	px, py := it.PosX, it.PosY
	if px == 0 && py == 0 {
		px = 50
		if it.Kind == "title" {
			py = 50
		} else {
			py = 88
		}
	}
	return clampRange(px, 0, 100), clampRange(py, 0, 100)
}

func escapeASSText(text string) string {
	s := strings.ReplaceAll(text, "\r\n", "\n")
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "{", "\\{")
	s = strings.ReplaceAll(s, "}", "\\}")
	s = strings.ReplaceAll(s, "\n", "\\N")
	return s
}

func formatASSTime(sec float64) string {
	totalCS := int64(math.Round(math.Max(0, sec) * 100))
	cs := totalCS % 100
	totalS := totalCS / 100
	s := totalS % 60
	totalM := totalS / 60
	m := totalM % 60
	h := totalM / 60
	return fmt.Sprintf("%d:%02d:%02d.%02d", h, m, s, cs)
}

func clampUnit(v float64) float64 {
	return clampRange(v, 0, 1)
}

func clampRange(v, minV, maxV float64) float64 {
	if math.IsNaN(v) {
		return minV
	}
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
