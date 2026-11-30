package editor

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"srvor-studio/internal/storage"
)

func TestBuildFilterGraphTransitionsAndNoXfade(t *testing.T) {
	ep := storage.EditorProject{
		Width: 1280, Height: 720, FPS: 24,
		BGM: &storage.BGMConfig{URL: "bgm.mp3", Volume: 0.25, FadeOut: true},
	}

	makeClips := func(trans string) []preparedClip {
		return []preparedClip{
			{Path: "/tmp/a.mp4", HasAudio: true, TrimStart: 0, TrimEnd: 5, RawDuration: 5, Speed: 1.0, EffectiveDuration: 5, Volume: 1.0, Transition: trans, TransitionDuration: 0.8},
			{Path: "/tmp/b.mp4", HasAudio: false, TrimStart: 1, TrimEnd: 7, RawDuration: 6, Speed: 1.5, EffectiveDuration: 4, Volume: 1.0, Transition: "none"},
		}
	}

	// 1. none
	fgNone, err := BuildFilterGraph(ep, makeClips("none"), "/tmp/bgm.mp3", "ass=subtitles.ass")
	if err != nil {
		t.Fatalf("none 滤镜构建失败: %v", err)
	}
	if strings.Contains(fgNone.FilterComplex, "xfade") {
		t.Fatalf("严禁出现 xfade: %s", fgNone.FilterComplex)
	}
	for _, want := range []string{"concat=n=2:v=1:a=1", "anullsrc=r=48000:cl=stereo", "amix=inputs=2:duration=first:dropout_transition=2", "afade=t=out", "ass=subtitles.ass"} {
		if !strings.Contains(fgNone.FilterComplex, want) {
			t.Errorf("none 滤镜缺少 %q: %s", want, fgNone.FilterComplex)
		}
	}
	if math.Abs(fgNone.TotalDuration-9.0) > 1e-4 {
		t.Errorf("none 总时长应为 9.0, 实际 %.4f", fgNone.TotalDuration)
	}

	// 2. fade_black
	fgFade, err := BuildFilterGraph(ep, makeClips("fade_black"), "", "")
	if err != nil {
		t.Fatalf("fade_black 滤镜构建失败: %v", err)
	}
	if strings.Contains(fgFade.FilterComplex, "xfade") {
		t.Fatalf("严禁出现 xfade: %s", fgFade.FilterComplex)
	}
	for _, want := range []string{"fade=t=out:st=4.6000:d=0.4000", "fade=t=in:st=0:d=0.4000", "afade=t=out:st=4.6000:d=0.4000", "afade=t=in:st=0:d=0.4000"} {
		if !strings.Contains(fgFade.FilterComplex, want) {
			t.Errorf("fade_black 滤镜缺少 %q: %s", want, fgFade.FilterComplex)
		}
	}

	// 3. crossfade
	fgCross, err := BuildFilterGraph(ep, makeClips("crossfade"), "/tmp/bgm.mp3", "ass=subtitles.ass")
	if err != nil {
		t.Fatalf("crossfade 滤镜构建失败: %v", err)
	}
	if strings.Contains(fgCross.FilterComplex, "xfade") {
		t.Fatalf("严禁出现 xfade: %s", fgCross.FilterComplex)
	}
	for _, want := range []string{"format=yuva420p,fade=t=in:st=0:d=0.8000:alpha=1,setpts=PTS-STARTPTS+4.2000/TB", "overlay=eof_action=pass", "acrossfade=d=0.8000"} {
		if !strings.Contains(fgCross.FilterComplex, want) {
			t.Errorf("crossfade 滤镜缺少 %q: %s", want, fgCross.FilterComplex)
		}
	}
	if math.Abs(fgCross.TotalDuration-8.2) > 1e-4 {
		t.Errorf("crossfade 总时长应为 8.2, 实际 %.4f", fgCross.TotalDuration)
	}
}

func TestResolveMediaPathSandbox(t *testing.T) {
	dir := t.TempDir()
	vidDir := filepath.Join(dir, "videos")
	if err := os.MkdirAll(vidDir, 0o755); err != nil {
		t.Fatal(err)
	}
	validFile := filepath.Join(vidDir, "clip1.mp4")
	if err := os.WriteFile(validFile, []byte("mp4data"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(filepath.Dir(dir), "secret.mp4")
	_ = os.WriteFile(outsideFile, []byte("secret"), 0o644)
	defer os.Remove(outsideFile)

	if got, ok := resolveMediaPath(dir, "/media/projects/p1/videos/clip1.mp4", "clip1.mp4"); !ok || got != validFile {
		t.Fatalf("预期解析成功 %s, 实际 got=%q ok=%v", validFile, got, ok)
	}
	if _, ok := resolveMediaPath(dir, "../secret.mp4", "../secret.mp4"); ok {
		t.Fatal("路径穿越请求应被沙箱拦截")
	}
}

func TestProbeAndRenderProjectWithMockBin(t *testing.T) {
	binDir := t.TempDir()
	projDir := filepath.Join(t.TempDir(), "proj_demo")
	if err := os.MkdirAll(filepath.Join(projDir, "videos"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(projDir, "bgm"), 0o755); err != nil {
		t.Fatal(err)
	}
	clip1 := filepath.Join(projDir, "videos", "v1.mp4")
	clip2 := filepath.Join(projDir, "videos", "v2.mp4")
	bgm := filepath.Join(projDir, "bgm", "theme.mp3")
	for _, p := range []string{clip1, clip2, bgm} {
		if err := os.WriteFile(p, []byte("dummy-media"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mockProbe := filepath.Join(binDir, "ffprobe")
	probeScript := `#!/bin/sh
last=""
for a in "$@"; do last="$a"; done
case "$last" in
  *v2.mp4) echo '{"streams":[{"codec_type":"video","width":1920,"height":1080,"duration":"4.0"}],"format":{"duration":"4.0"}}' ;;
  *) echo '{"streams":[{"codec_type":"video","width":1280,"height":720,"duration":"5.0"},{"codec_type":"audio","duration":"5.0"}],"format":{"duration":"5.0"}}' ;;
esac
`
	if err := os.WriteFile(mockProbe, []byte(probeScript), 0o755); err != nil {
		t.Fatal(err)
	}

	mockFFmpeg := filepath.Join(binDir, "ffmpeg")
	ffmpegScript := `#!/bin/sh
args="$*"
echo "$args" > "$(pwd)/captured_args.txt"
if [ ! -f "$(pwd)/subtitles.ass" ]; then echo "missing subtitles.ass" >&2; exit 2; fi
out=""
for a in "$@"; do out="$a"; done
echo "out_time_us=4200000"
echo "progress=end"
printf "MOCKMP4DATA" > "$out"
`
	if err := os.WriteFile(mockFFmpeg, []byte(ffmpegScript), 0o755); err != nil {
		t.Fatal(err)
	}

	p, err := ProbeMedia(context.Background(), mockProbe, clip1)
	if err != nil {
		t.Fatalf("ProbeMedia 失败: %v", err)
	}
	if !p.HasVideo || !p.HasAudio || p.Width != 1280 || p.Height != 720 || math.Abs(p.Duration-5.0) > 1e-4 {
		t.Fatalf("ProbeMedia 返回结果不符: %+v", p)
	}

	ep := storage.EditorProject{
		Width: 1280, Height: 720, FPS: 24,
		Clips: []storage.EditorClip{
			{ID: "c1", Title: "片头", VideoURL: "/media/projects/proj_demo/videos/v1.mp4", Enabled: true, Speed: 1, Volume: 1, Transition: "crossfade", TransitionDuration: 0.6},
			{ID: "c2", Title: "禁用片段", VideoURL: "/media/projects/proj_demo/videos/v2.mp4", Enabled: false},
			{ID: "c3", Title: "细节", VideoURL: "/media/projects/proj_demo/videos/v2.mp4", Enabled: true, Speed: 1, Volume: 1, Transition: "none"},
		},
		Subtitles: []storage.SubtitleItem{
			{ID: "sub1", Kind: "caption", Text: "空间布局解析", Start: 0.5, End: 3.5, FontFamily: "Noto Sans CJK SC", FontSize: 36, Color: "#FFFFFF", Opacity: 1, Align: "center", PosX: 50, PosY: 88},
		},
		BGM: &storage.BGMConfig{URL: "/media/projects/proj_demo/bgm/theme.mp3", Volume: 0.3, FadeOut: true},
	}

	var pcts []int
	rec, err := RenderProject(context.Background(), RenderOptions{FFmpegBin: mockFFmpeg, FFprobeBin: mockProbe, Threads: 4}, projDir, ep, func(pct int, detail string) {
		pcts = append(pcts, pct)
	})
	if err != nil {
		t.Fatalf("RenderProject 失败: %v", err)
	}
	if rec.SizeBytes <= 0 || !strings.HasSuffix(rec.URL, ".mp4") || !strings.HasSuffix(rec.SRTURL, ".srt") || !strings.HasSuffix(rec.ASSURL, ".ass") {
		t.Fatalf("ExportRecord 元数据异常: %+v", rec)
	}
	if len(pcts) < 2 || pcts[len(pcts)-1] != 100 {
		t.Fatalf("进度回调异常: %v", pcts)
	}
	for _, f := range []string{rec.Filename, strings.TrimSuffix(rec.Filename, ".mp4") + ".srt", strings.TrimSuffix(rec.Filename, ".mp4") + ".ass"} {
		if _, err := os.Stat(filepath.Join(projDir, "exports", f)); err != nil {
			t.Errorf("导出文件缺失 %s: %v", f, err)
		}
	}
}
