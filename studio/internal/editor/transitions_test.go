package editor

import (
	"math"
	"strings"
	"testing"

	"srvor-studio/internal/storage"
)

func TestNineTransitionsFilterGraphAndNoXfade(t *testing.T) {
	ep := storage.EditorProject{Width: 1280, Height: 720, FPS: 24}

	cases := []struct {
		kind      string
		overlap   bool
		wantDur   float64
		wantParts []string
	}{
		{
			kind: "none", overlap: false, wantDur: 9.0,
			wantParts: []string{"concat=n=2:v=1:a=1"},
		},
		{
			kind: "fade_black", overlap: false, wantDur: 9.0,
			wantParts: []string{"fade=t=out:st=4.6000:d=0.4000:color=black", "fade=t=in:st=0:d=0.4000:color=black", "afade=t=out:st=4.6000:d=0.4000"},
		},
		{
			kind: "fade_white", overlap: false, wantDur: 9.0,
			wantParts: []string{"fade=t=out:st=4.6000:d=0.4000:color=white", "fade=t=in:st=0:d=0.4000:color=white", "afade=t=in:st=0:d=0.4000"},
		},
		{
			kind: "crossfade", overlap: true, wantDur: 8.2,
			wantParts: []string{"format=yuva420p,fade=t=in:st=0:d=0.8000:alpha=1,setpts=PTS-STARTPTS+4.2000/TB", "overlay=eof_action=pass", "acrossfade=d=0.8000"},
		},
		{
			kind: "blur_fade", overlap: true, wantDur: 8.2,
			wantParts: []string{"gblur=sigma=12:enable='lte(t\\,0.5200)',format=yuva420p,fade=t=in:st=0:d=0.8000:alpha=1,setpts=PTS-STARTPTS+4.2000/TB", "overlay=eof_action=pass", "acrossfade=d=0.8000"},
		},
		{
			kind: "slide_left", overlap: true, wantDur: 8.2,
			wantParts: []string{"setpts=PTS-STARTPTS+4.2000/TB", "overlay=x='if(lt(t-4.2000\\,0.8000)\\,W*pow(1-(t-4.2000)/0.8000\\,2)\\,0)':y=0:eof_action=pass", "acrossfade=d=0.8000"},
		},
		{
			kind: "slide_right", overlap: true, wantDur: 8.2,
			wantParts: []string{"overlay=x='if(lt(t-4.2000\\,0.8000)\\,-W*pow(1-(t-4.2000)/0.8000\\,2)\\,0)':y=0:eof_action=pass"},
		},
		{
			kind: "slide_up", overlap: true, wantDur: 8.2,
			wantParts: []string{"overlay=x=0:y='if(lt(t-4.2000\\,0.8000)\\,H*pow(1-(t-4.2000)/0.8000\\,2)\\,0)':eof_action=pass"},
		},
		{
			kind: "slide_down", overlap: true, wantDur: 8.2,
			wantParts: []string{"overlay=x=0:y='if(lt(t-4.2000\\,0.8000)\\,-H*pow(1-(t-4.2000)/0.8000\\,2)\\,0)':eof_action=pass"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			if got := normalizeTransition(tc.kind); got != tc.kind {
				t.Fatalf("normalizeTransition(%q) = %q", tc.kind, got)
			}
			if got := isOverlapTransition(tc.kind); got != tc.overlap {
				t.Fatalf("isOverlapTransition(%q) = %v, want %v", tc.kind, got, tc.overlap)
			}
			clips := []preparedClip{
				{Path: "/tmp/a.mp4", HasAudio: true, TrimStart: 0, TrimEnd: 5, RawDuration: 5, Speed: 1, EffectiveDuration: 5, Volume: 1, Transition: tc.kind, TransitionDuration: 0.8},
				{Path: "/tmp/b.mp4", HasAudio: false, TrimStart: 0, TrimEnd: 4, RawDuration: 4, Speed: 1, EffectiveDuration: 4, Volume: 1, Transition: "none"},
			}
			fg, err := BuildFilterGraphWithAudio(ep, clips, "", "", "")
			if err != nil {
				t.Fatalf("BuildFilterGraphWithAudio 失败: %v", err)
			}
			if strings.Contains(fg.FilterComplex, "xfade") {
				t.Fatalf("严禁包含 xfade: %s", fg.FilterComplex)
			}
			if math.Abs(fg.TotalDuration-tc.wantDur) > 1e-4 {
				t.Fatalf("总时长 = %.4f, want %.4f", fg.TotalDuration, tc.wantDur)
			}
			for _, part := range tc.wantParts {
				if !strings.Contains(fg.FilterComplex, part) {
					t.Errorf("滤镜图缺少 %q\n实际: %s", part, fg.FilterComplex)
				}
			}
		})
	}
}

func TestOverlapClampingAndSilentSlideWithBGM(t *testing.T) {
	ep := storage.EditorProject{
		Width: 1280, Height: 720, FPS: 24,
		BGM: &storage.BGMConfig{URL: "bgm.m4a", Volume: 0.35, FadeOut: true},
	}
	clips := []preparedClip{
		{Path: "/tmp/a.mp4", HasAudio: false, TrimStart: 0, TrimEnd: 2, RawDuration: 2, Speed: 1, EffectiveDuration: 2, Volume: 0, Transition: "fade_white", TransitionDuration: 0.6},
		{Path: "/tmp/b.mp4", HasAudio: false, TrimStart: 0, TrimEnd: 2, RawDuration: 2, Speed: 1, EffectiveDuration: 2, Volume: 0, Transition: "slide_left", TransitionDuration: 5.0},
		{Path: "/tmp/c.mp4", HasAudio: false, TrimStart: 0, TrimEnd: 4, RawDuration: 4, Speed: 1, EffectiveDuration: 4, Volume: 0, Transition: "none"},
	}
	fg, err := BuildFilterGraphWithAudio(ep, clips, "/tmp/bgm.m4a", "", "")
	if err != nil {
		t.Fatalf("混合转场滤镜构建失败: %v", err)
	}
	// slide_left 时长应被限幅到 min(2, 4)*0.45 = 0.9s，总时长 = (2+2) + 4 - 0.9 = 7.1s
	if math.Abs(fg.TotalDuration-7.1) > 1e-4 {
		t.Fatalf("限幅后总时长应为 7.1, 实际 %.4f", fg.TotalDuration)
	}
	if strings.Contains(fg.FilterComplex, "acrossfade") || strings.Contains(fg.FilterComplex, "xfade") {
		t.Fatalf("无声片段+BGM 不应包含 acrossfade 或 xfade: %s", fg.FilterComplex)
	}
	if !strings.Contains(fg.FilterComplex, "concat=n=2:v=1:a=0") {
		t.Fatalf("前两段无声 fade_white 应先合为视频段: %s", fg.FilterComplex)
	}
}
