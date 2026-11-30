package editor

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"srvor-studio/internal/storage"
)

func TestStripAudioTrackWithMockFFmpeg(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "raw.mp4")
	outPath := filepath.Join(dir, "clean", "mute.mp4")
	if err := os.WriteFile(inPath, []byte("raw-video-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	mockFFmpeg := filepath.Join(dir, "ffmpeg")
	script := `#!/bin/sh
echo "$*" > "` + filepath.Join(dir, "strip_args.txt") + `"
out=""
for a in "$@"; do out="$a"; done
printf "STRIPPED_MP4" > "$out"
`
	if err := os.WriteFile(mockFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := StripAudioTrack(context.Background(), mockFFmpeg, inPath, outPath); err != nil {
		t.Fatalf("StripAudioTrack 失败: %v", err)
	}
	argsBytes, _ := os.ReadFile(filepath.Join(dir, "strip_args.txt"))
	args := string(argsBytes)
	for _, want := range []string{"-c:v copy", "-an", "-movflags +faststart"} {
		if !strings.Contains(args, want) {
			t.Errorf("StripAudioTrack 缺少参数 %q: %s", want, args)
		}
	}
	if err := StripAudioTrack(context.Background(), mockFFmpeg, filepath.Join(dir, "missing.mp4"), outPath); err == nil {
		t.Fatal("缺失输入文件时应返回错误")
	}
}

func TestSelectBGMStyleAndLabels(t *testing.T) {
	cases := []struct {
		title, theme, concept, bible string
		wantStyle, wantLabel         string
	}{
		{"竹韵黔心", "非遗竹编", "东方庭院意境", "水墨", "guofeng_bamboo", "东方雅韵·竹韵轻音"},
		{"滨水生态公园", "湿地景观", "森林绿地恢复", "", "nature_park", "生态景观·自然舒缓"},
		{"现代商业综合体", "校园建筑", "极简空间", "", "modern_arch", "现代建筑·极简钢琴"},
		{"未来城市规划", "科技新城", "宏大鸟瞰", "", "cinematic_epic", "宏大鸟瞰·电影氛围"},
		{"未分类作业", "", "", "", "modern_arch", "现代建筑·极简钢琴"},
	}
	for _, tc := range cases {
		st := SelectBGMStyle(tc.title, tc.theme, tc.concept, tc.bible)
		if st != tc.wantStyle {
			t.Errorf("SelectBGMStyle(%q) = %q, want %q", tc.title, st, tc.wantStyle)
		}
		if lbl := BGMStyleLabel(st); lbl != tc.wantLabel {
			t.Errorf("BGMStyleLabel(%q) = %q, want %q", st, lbl, tc.wantLabel)
		}
	}
}

func TestGenerateAutoBGMWAVHeaderAndNoClipping(t *testing.T) {
	projDir := t.TempDir()
	rel, fn, st, lbl, err := GenerateAutoBGM(context.Background(), "/nonexistent/ffmpeg", projDir, "guofeng_bamboo", 5.0)
	if err != nil {
		t.Fatalf("GenerateAutoBGM(WAV) 失败: %v", err)
	}
	if st != "guofeng_bamboo" || lbl != "东方雅韵·竹韵轻音" || !strings.HasPrefix(rel, "audio/auto_bgm_guofeng_bamboo_") || !strings.HasSuffix(fn, ".wav") {
		t.Fatalf("GenerateAutoBGM 返回值异常: rel=%q fn=%q st=%q lbl=%q", rel, fn, st, lbl)
	}

	wavBytes, err := os.ReadFile(filepath.Join(projDir, rel))
	if err != nil {
		t.Fatal(err)
	}
	if len(wavBytes) < 44+48000*5*4 {
		t.Fatalf("WAV 字节长度不足: %d", len(wavBytes))
	}
	if string(wavBytes[0:4]) != "RIFF" || string(wavBytes[8:12]) != "WAVE" || string(wavBytes[12:16]) != "fmt " || string(wavBytes[36:40]) != "data" {
		t.Fatalf("WAV 文件头非法")
	}
	if sr := binary.LittleEndian.Uint32(wavBytes[24:28]); sr != 48000 {
		t.Fatalf("采样率应为 48000, 实际 %d", sr)
	}
	if ch := binary.LittleEndian.Uint16(wavBytes[22:24]); ch != 2 {
		t.Fatalf("声道数应为 2, 实际 %d", ch)
	}

	var maxSample int16
	for off := 44; off+1 < len(wavBytes); off += 2 {
		s := int16(binary.LittleEndian.Uint16(wavBytes[off : off+2]))
		if s == -32768 || s == 32767 {
			t.Fatalf("音频发生削波: %d", s)
		}
		if s < 0 {
			s = -s
		}
		if s > maxSample {
			maxSample = s
		}
	}
	peakNorm := float64(maxSample) / 32767.0
	if peakNorm < 0.40 || peakNorm > 0.56 {
		t.Fatalf("归一化峰值应接近 -6dBFS (~0.501), 实际 %.4f", peakNorm)
	}
}

func TestThreeWayAudioSmartMixing(t *testing.T) {
	silentClips := []preparedClip{
		{Path: "/tmp/v1.mp4", HasAudio: false, TrimStart: 0, TrimEnd: 5, RawDuration: 5, Speed: 1, EffectiveDuration: 5, Volume: 0, Transition: "none"},
		{Path: "/tmp/v2.mp4", HasAudio: true, TrimStart: 0, TrimEnd: 5, RawDuration: 5, Speed: 1, EffectiveDuration: 5, Volume: 0, Transition: "none"},
	}

	// 1. 静音片段 + 仅 BGM：不得喂入 amix，也不得产生 anullsrc
	epBGMOnly := storage.EditorProject{
		Width: 1280, Height: 720, FPS: 24,
		BGM: &storage.BGMConfig{URL: "bgm.m4a", Volume: 0.4, FadeOut: true},
	}
	fgBGM, err := BuildFilterGraphWithAudio(epBGMOnly, silentClips, "/tmp/bgm.m4a", "", "")
	if err != nil {
		t.Fatalf("静音+BGM 滤镜失败: %v", err)
	}
	if strings.Contains(fgBGM.FilterComplex, "amix") || strings.Contains(fgBGM.FilterComplex, "anullsrc") {
		t.Fatalf("静音片段+仅BGM不应使用 amix 或 anullsrc: %s", fgBGM.FilterComplex)
	}
	if fgBGM.AudioMap != "[abgm]" {
		t.Fatalf("AudioMap 应为 [abgm], 实际 %s", fgBGM.AudioMap)
	}

	// 2. 静音片段 + BGM + 旁白：BGM 避让 *0.55，旁白 adelay，amix inputs=2 + volume=1.90
	epBGMVoice := storage.EditorProject{
		Width: 1280, Height: 720, FPS: 24,
		BGM:       &storage.BGMConfig{URL: "bgm.m4a", Volume: 0.4, FadeOut: true},
		Voiceover: &storage.VoiceoverConfig{URL: "vo.mp3", Volume: 1.2, DelaySec: 1.5, Enabled: true},
	}
	fgBV, err := BuildFilterGraphWithAudio(epBGMVoice, silentClips, "/tmp/bgm.m4a", "/tmp/vo.mp3", "")
	if err != nil {
		t.Fatalf("静音+BGM+旁白 滤镜失败: %v", err)
	}
	if strings.Contains(fgBV.FilterComplex, "normalize=0") || strings.Contains(fgBV.FilterComplex, "xfade") {
		t.Fatalf("严禁使用 FFmpeg 4.2.4 不支持的 normalize=0 或 xfade: %s", fgBV.FilterComplex)
	}
	for _, want := range []string{"volume=0.2200", "adelay=1500|1500", "volume=1.2000", "amix=inputs=2:duration=first:dropout_transition=2,volume=1.90[aout]"} {
		if !strings.Contains(fgBV.FilterComplex, want) {
			t.Errorf("BGM+旁白混音缺少 %q: %s", want, fgBV.FilterComplex)
		}
	}

	// 3. 三路有声片段 + BGM + 旁白：amix inputs=3 + volume=2.70
	audibleClips := []preparedClip{
		{Path: "/tmp/v1.mp4", HasAudio: true, TrimStart: 0, TrimEnd: 5, RawDuration: 5, Speed: 1, EffectiveDuration: 5, Volume: 1.0, Transition: "none"},
	}
	fg3, err := BuildFilterGraphWithAudio(epBGMVoice, audibleClips, "/tmp/bgm.m4a", "/tmp/vo.mp3", "")
	if err != nil {
		t.Fatalf("三路混音滤镜失败: %v", err)
	}
	if !strings.Contains(fg3.FilterComplex, "amix=inputs=3:duration=first:dropout_transition=2,volume=2.70[aout]") {
		t.Fatalf("三路混音应使用 inputs=3 与补偿增益: %s", fg3.FilterComplex)
	}
}

func TestGenerateAutoBGMM4ATranscodeAndRenderVoiceover(t *testing.T) {
	binDir := t.TempDir()
	projDir := filepath.Join(t.TempDir(), "proj_vo")
	for _, sub := range []string{"videos", "audio"} {
		if err := os.MkdirAll(filepath.Join(projDir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	clip := filepath.Join(projDir, "videos", "v1.mp4")
	vo := filepath.Join(projDir, "audio", "vo.wav")
	for _, p := range []string{clip, vo} {
		if err := os.WriteFile(p, []byte("media"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mockProbe := filepath.Join(binDir, "ffprobe")
	_ = os.WriteFile(mockProbe, []byte("#!/bin/sh\necho '{\"streams\":[{\"codec_type\":\"video\",\"width\":1280,\"height\":720,\"duration\":\"5.0\"}],\"format\":{\"duration\":\"5.0\"}}'\n"), 0o755)
	mockFFmpeg := filepath.Join(binDir, "ffmpeg")
	_ = os.WriteFile(mockFFmpeg, []byte("#!/bin/sh\nout=\"\"; for a in \"$@\"; do out=\"$a\"; done\necho \"$*\" > \"$(dirname \"$out\")/last_args.txt\"\necho \"progress=end\"\nprintf \"MOCKOUT\" > \"$out\"\n"), 0o755)

	rel, fn, _, _, err := GenerateAutoBGM(context.Background(), mockFFmpeg, projDir, "modern_arch", 4.0)
	if err != nil {
		t.Fatalf("GenerateAutoBGM(m4a) 失败: %v", err)
	}
	if !strings.HasSuffix(rel, ".m4a") || !strings.HasSuffix(fn, ".m4a") {
		t.Fatalf("有 ffmpeg 时应转码为 .m4a: rel=%q fn=%q", rel, fn)
	}
	if _, statErr := os.Stat(filepath.Join(projDir, strings.TrimSuffix(rel, ".m4a")+".wav")); !os.IsNotExist(statErr) {
		t.Fatalf("转码成功后应清理临时 .wav 文件")
	}

	ep := storage.EditorProject{
		Width: 1280, Height: 720, FPS: 24,
		Clips:     []storage.EditorClip{{ID: "c1", Title: "片段", VideoURL: "/media/projects/proj_vo/videos/v1.mp4", Enabled: true, Speed: 1, Volume: 0}},
		BGM:       &storage.BGMConfig{URL: "/media/projects/proj_vo/" + rel, Filename: fn, Volume: 0.4, FadeOut: true},
		Voiceover: &storage.VoiceoverConfig{URL: "/media/projects/proj_vo/audio/vo.wav", Filename: "vo.wav", Volume: 1.0, DelaySec: 1.0, Enabled: true},
	}
	rec, err := RenderProject(context.Background(), RenderOptions{FFmpegBin: mockFFmpeg, FFprobeBin: mockProbe}, projDir, ep, nil)
	if err != nil {
		t.Fatalf("RenderProject(BGM+Voiceover) 失败: %v", err)
	}
	argsBytes, _ := os.ReadFile(filepath.Join(projDir, "exports", "last_args.txt"))
	args := string(argsBytes)
	for _, want := range []string{"adelay=1000|1000", "volume=0.2200", "amix=inputs=2:duration=first:dropout_transition=2,volume=1.90[aout]"} {
		if !strings.Contains(args, want) {
			t.Errorf("导出命令缺少 %q: %s", want, args)
		}
	}
	if rec.SizeBytes <= 0 {
		t.Fatalf("导出文件大小异常: %+v", rec)
	}
}
