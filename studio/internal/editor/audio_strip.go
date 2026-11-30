package editor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// StripAudioTrack 使用 FFmpeg 零重编码 (-c:v copy -an) 剥离视频中的音轨，生成纯净无声 MP4。
func StripAudioTrack(ctx context.Context, ffmpegBin, inputPath, outputPath string) error {
	inPath := strings.TrimSpace(inputPath)
	outPath := strings.TrimSpace(outputPath)
	if inPath == "" || outPath == "" {
		return errors.New("去音轨输入与输出路径不能为空")
	}
	info, err := os.Stat(inPath)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return fmt.Errorf("待去音轨输入文件无效: %s", inPath)
	}

	bin := strings.TrimSpace(ffmpegBin)
	if bin == "" {
		bin = "/usr/bin/ffmpeg"
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return fmt.Errorf("创建去音轨输出目录失败: %w", err)
	}

	cmd := exec.CommandContext(
		ctx, bin,
		"-y", "-hide_banner", "-loglevel", "error",
		"-i", inPath,
		"-c:v", "copy",
		"-an",
		"-movflags", "+faststart",
		outPath,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("FFmpeg 剥离音轨失败: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	outInfo, statErr := os.Stat(outPath)
	if statErr != nil || outInfo.Size() == 0 {
		return errors.New("剥离音轨后的输出视频为空")
	}
	return nil
}
