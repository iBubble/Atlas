package editor

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const bgmSampleRate = 48000

// SelectBGMStyle 根据项目标题、主题、设计理念与风格关键词智能匹配配乐风格。
func SelectBGMStyle(title, theme, concept, styleBible string) string {
	text := strings.ToLower(strings.Join([]string{title, theme, concept, styleBible}, " "))
	scores := map[string]int{
		"guofeng_bamboo": countKeywordHits(text, []string{"古风", "竹", "黔", "民族", "水墨", "庭院", "园林", "东方", "非遗", "传统", "国风"}),
		"nature_park":    countKeywordHits(text, []string{"公园", "生态", "森林", "滨水", "绿地", "湿地", "自然", "景观"}),
		"modern_arch":    countKeywordHits(text, []string{"建筑", "商业", "现代", "校园", "极简", "社区", "展馆", "空间"}),
		"cinematic_epic": countKeywordHits(text, []string{"城市", "规划", "未来", "宏大", "科技", "鸟瞰", "数字"}),
	}
	order := []string{"guofeng_bamboo", "nature_park", "modern_arch", "cinematic_epic"}
	bestStyle := "modern_arch"
	bestScore := 0
	for _, st := range order {
		if scores[st] > bestScore {
			bestScore = scores[st]
			bestStyle = st
		}
	}
	return bestStyle
}

func countKeywordHits(text string, keywords []string) int {
	hits := 0
	for _, kw := range keywords {
		if strings.Contains(text, kw) {
			hits++
		}
	}
	return hits
}

// BGMStyleLabel 返回配乐风格对应的中文展示名称。
func BGMStyleLabel(style string) string {
	switch normalizeBGMStyle(style) {
	case "guofeng_bamboo":
		return "东方雅韵·竹韵轻音"
	case "nature_park":
		return "生态景观·自然舒缓"
	case "cinematic_epic":
		return "宏大鸟瞰·电影氛围"
	default:
		return "现代建筑·极简钢琴"
	}
}

func normalizeBGMStyle(style string) string {
	switch strings.ToLower(strings.TrimSpace(style)) {
	case "guofeng_bamboo", "nature_park", "modern_arch", "cinematic_epic":
		return strings.ToLower(strings.TrimSpace(style))
	default:
		return "modern_arch"
	}
}

// GenerateAutoBGM 纯 Go DSP 合成 48kHz 立体声氛围配乐，优先通过 FFmpeg 转码为 192k AAC (.m4a)，不可用时保留 WAV。
func GenerateAutoBGM(ctx context.Context, ffmpegBin, projectDir, style string, durationSec float64) (relPath, filename, resolvedStyle, label string, err error) {
	if strings.TrimSpace(projectDir) == "" {
		return "", "", "", "", errors.New("项目目录不能为空")
	}
	resolvedStyle = normalizeBGMStyle(style)
	label = BGMStyleLabel(resolvedStyle)
	if durationSec <= 0 || math.IsNaN(durationSec) {
		durationSec = 24.0
	}
	durationSec = clampRange(durationSec, 4.0, 300.0)

	audioDir := filepath.Join(projectDir, "audio")
	if err := os.MkdirAll(audioDir, 0o755); err != nil {
		return "", "", "", "", fmt.Errorf("创建音频目录失败: %w", err)
	}

	var idBytes [3]byte
	_, _ = rand.Read(idBytes[:])
	baseName := fmt.Sprintf("auto_bgm_%s_%s", resolvedStyle, hex.EncodeToString(idBytes[:]))
	wavName := baseName + ".wav"
	wavPath := filepath.Join(audioDir, wavName)

	left, right := synthesizeBGM(resolvedStyle, durationSec, bgmSampleRate)
	if err := writeStereoWAV16(wavPath, left, right, bgmSampleRate); err != nil {
		return "", "", "", "", err
	}

	bin := strings.TrimSpace(ffmpegBin)
	if bin == "" {
		bin = "/usr/bin/ffmpeg"
	}
	m4aName := baseName + ".m4a"
	m4aPath := filepath.Join(audioDir, m4aName)
	if info, statErr := os.Stat(bin); statErr == nil && !info.IsDir() {
		cmd := exec.CommandContext(ctx, bin,
			"-y", "-hide_banner", "-loglevel", "error",
			"-i", wavPath, "-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart", m4aPath)
		if cmd.Run() == nil {
			if mInfo, mErr := os.Stat(m4aPath); mErr == nil && mInfo.Size() > 0 {
				_ = os.Remove(wavPath)
				return "audio/" + m4aName, m4aName, resolvedStyle, label, nil
			}
		}
		_ = os.Remove(m4aPath)
	}

	return "audio/" + wavName, wavName, resolvedStyle, label, nil
}

func writeStereoWAV16(path string, left, right []float64, sampleRate int) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("创建 WAV 配乐文件失败: %w", err)
	}
	defer f.Close()

	numSamples := len(left)
	dataSize := uint32(numSamples * 4)
	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 36+dataSize)
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(hdr[22:24], 2) // Stereo
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(sampleRate*4))
	binary.LittleEndian.PutUint16(hdr[32:34], 4)
	binary.LittleEndian.PutUint16(hdr[34:36], 16)
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataSize)
	if _, err := f.Write(hdr[:]); err != nil {
		return fmt.Errorf("写入 WAV 头失败: %w", err)
	}

	pcm := make([]byte, numSamples*4)
	for i := 0; i < numSamples; i++ {
		l := int16(math.Round(clampRange(left[i], -1.0, 1.0) * 32767.0))
		r := int16(math.Round(clampRange(right[i], -1.0, 1.0) * 32767.0))
		binary.LittleEndian.PutUint16(pcm[i*4:i*4+2], uint16(l))
		binary.LittleEndian.PutUint16(pcm[i*4+2:i*4+4], uint16(r))
	}
	if _, err := f.Write(pcm); err != nil {
		return fmt.Errorf("写入 WAV 采样数据失败: %w", err)
	}
	return nil
}
