package promptexpand

import (
	"strings"
	"testing"
)

func TestNeedsAutoExpandAndHelpers(t *testing.T) {
	if !NeedsAutoExpand("画一个程序员李锋编码") {
		t.Fatal("Chinese prompt must trigger auto expand")
	}
	if !NeedsAutoExpand("a programmer coding at night") {
		t.Fatal("short English prompt (<25 words) must trigger auto expand")
	}
	longEn := "A photorealistic candid cinematic medium shot of a young software engineer sitting at an ergonomic desk in a softly lit modern office late at night typing rapidly on a mechanical keyboard surrounded by dual glowing code monitors and warm desk lamp lighting"
	if NeedsAutoExpand(longEn) {
		t.Fatal("long English prompt (>=25 words) should pass through without auto expand")
	}

	s := CleanPrompt("<think>reasoning</think>\n```text\nRevised Prompt: \"A clean photorealistic scene.\"\n```")
	if s != "A clean photorealistic scene." {
		t.Fatalf("unexpected cleaned prompt: %q", s)
	}

	sysImg := BuildSystemPrompt("image_t2i", 0)
	if !strings.Contains(sysImg, "photorealistic candid cinematic photograph") || !strings.Contains(sysImg, "150 to 250 words") {
		t.Fatalf("t2i system prompt missing core constraints: %q", sysImg)
	}
	sysEdit := BuildSystemPrompt("image_edit", 2)
	if !strings.Contains(sysEdit, "<Picture 1>") || !strings.Contains(sysEdit, "<Picture 2>") {
		t.Fatalf("edit system prompt missing Picture tokens: %q", sysEdit)
	}
	if seed := RandomSeed(); seed <= 0 {
		t.Fatalf("expected positive seed, got %d", seed)
	}
}

func TestZImageZhModeAndChinesePrefixCleanup(t *testing.T) {
	sysZh := BuildSystemPrompt("z_image_zh", 0)
	for _, want := range []string{"120 至 240 字", "纯中文", "严禁翻译成英文", "Z-Image-Turbo"} {
		if !strings.Contains(sysZh, want) {
			t.Fatalf("z_image_zh system prompt missing %q: %q", want, sysZh)
		}
	}
	if strings.Contains(sysZh, "photorealistic candid cinematic photograph") {
		t.Fatalf("z_image_zh must not fall back to English template")
	}
	if BuildSystemPrompt(" Z_IMAGE_ZH ", 0) != sysZh {
		t.Fatalf("z_image_zh mode normalization failed")
	}

	cases := []struct {
		in   string
		want string
	}{
		{"<think>思考</think>扩写提示词：“一只橘猫在雪地晒太阳。”", "一只橘猫在雪地晒太阳。"},
		{"**优化后提示词：** 冬日暖阳洒在洁白雪地上。", "冬日暖阳洒在洁白雪地上。"},
		{"提示词：清晨西湖断桥薄雾缭绕。", "清晨西湖断桥薄雾缭绕。"},
		{"一只毛色金黄的橘猫慵懒地趴在积雪上。", "一只毛色金黄的橘猫慵懒地趴在积雪上。"},
	}
	for _, tc := range cases {
		if got := CleanPrompt(tc.in); got != tc.want {
			t.Fatalf("CleanPrompt(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
