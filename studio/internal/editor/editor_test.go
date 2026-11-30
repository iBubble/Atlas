package editor

import (
	"strings"
	"testing"

	"srvor-studio/internal/storage"
)

func TestASSColorConversion(t *testing.T) {
	cases := []struct {
		hex     string
		opacity float64
		want    string
	}{
		{hex: "#FF0000", opacity: 1.0, want: "&H000000FF"},
		{hex: "#0000FF", opacity: 1.0, want: "&H00FF0000"},
		{hex: "#00FF00", opacity: 1.0, want: "&H0000FF00"},
		{hex: "#FFFFFF", opacity: 0.5, want: "&H80FFFFFF"},
		{hex: "#123456", opacity: 0.0, want: "&HFF563412"},
		{hex: "#f0a", opacity: 1.0, want: "&H00AA00FF"},
	}
	for _, tc := range cases {
		got := HexToASSColor(tc.hex, tc.opacity)
		if got != tc.want {
			t.Errorf("HexToASSColor(%q, %.2f) = %q, want %q", tc.hex, tc.opacity, got, tc.want)
		}
	}
}

func TestBuildSRTAndASS(t *testing.T) {
	ep := storage.EditorProject{
		Width:  1280,
		Height: 720,
		FPS:    24,
		Subtitles: []storage.SubtitleItem{
			{
				ID: "s2", Kind: "caption", Text: "第二句字幕\n换行测试", Start: 2.5, End: 5.25,
				FontFamily: "Noto Sans CJK SC", FontSize: 38, Bold: false, Italic: false,
				Color: "#FFFFFF", Opacity: 1.0, OutlineColor: "#000000", OutlineWidth: 2.5, Shadow: 1.0,
				BGEnabled: false, Align: "center", PosX: 50, PosY: 88, FadeInMS: 200, FadeOutMS: 200,
			},
			{
				ID: "s1", Kind: "title", Text: "毕业设计 {主标题}", Start: 0.0, End: 2.0,
				FontFamily: "Noto Serif CJK SC", FontSize: 56, Bold: true, Italic: true,
				Color: "#FF0000", Opacity: 1.0, BGEnabled: true, BGColor: "#0000FF", BGOpacity: 0.5,
				Align: "left", PosX: 10, PosY: 20, FadeInMS: 300, FadeOutMS: 150,
			},
			{ID: "bad", Text: "无效时间", Start: 3.0, End: 2.0},
		},
	}

	srt := BuildSRT(ep)
	if !strings.Contains(srt, "1\n00:00:00,000 --> 00:00:02,000\n毕业设计 {主标题}") {
		t.Fatalf("SRT 第一条内容异常:\n%s", srt)
	}
	if !strings.Contains(srt, "2\n00:00:02,500 --> 00:00:05,250\n第二句字幕\n换行测试") {
		t.Fatalf("SRT 第二条内容异常:\n%s", srt)
	}
	if strings.Contains(srt, "无效时间") {
		t.Fatalf("SRT 不应包含结束时间早于开始时间的条目")
	}

	ass := BuildASS(ep)
	for _, want := range []string{
		"PlayResX: 1280",
		"PlayResY: 720",
		"Style: Default,",
		"Style: Boxed,",
		`,1,`,
		`,3,`,
		`\fnNoto Serif CJK SC\fs56\b1\i1\c&H0000FF&\1a&H00&`,
		`\3c&HFF0000&\3a&H80&`,
		`\an4\pos(128.0,144.0)`,
		`\fad(300,150)`,
		`毕业设计 \{主标题\}`,
		`第二句字幕\N换行测试`,
		`\an5\pos(640.0,633.6)`,
	} {
		if !strings.Contains(ass, want) {
			t.Errorf("ASS 缺少预期片段 %q\n完整 ASS:\n%s", want, ass)
		}
	}
}
