package editor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// RenderOptions 定义离线视频合成与烧录所需的外部工具与并发参数。
type RenderOptions struct {
	FFmpegBin  string
	FFprobeBin string
	FontDir    string // 可选字体目录
	Threads    int    // 默认 8
}

// MediaProbe 描述通过 ffprobe 提取的媒体流基础元数据。
type MediaProbe struct {
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	Duration float64 `json:"duration"`
	HasAudio bool    `json:"has_audio"`
	HasVideo bool    `json:"has_video"`
}

type ffprobeOutput struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Duration  string `json:"duration"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

// ProbeMedia 调用 ffprobe 探测媒体文件的分辨率、时长与音视频流存在性。
func ProbeMedia(ctx context.Context, ffprobeBin, filePath string) (MediaProbe, error) {
	if strings.TrimSpace(filePath) == "" {
		return MediaProbe{}, errors.New("媒体文件路径不能为空")
	}
	if _, err := os.Stat(filePath); err != nil {
		return MediaProbe{}, fmt.Errorf("媒体文件不可访问: %w", err)
	}
	bin := strings.TrimSpace(ffprobeBin)
	if bin == "" {
		bin = "/usr/bin/ffprobe"
	}
	cmd := exec.CommandContext(
		ctx, bin,
		"-v", "error",
		"-show_entries", "format=duration:stream=codec_type,width,height,duration",
		"-of", "json",
		filePath,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return MediaProbe{}, fmt.Errorf("ffprobe 探测失败: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return parseFFprobeJSON(stdout.Bytes())
}

func parseFFprobeJSON(data []byte) (MediaProbe, error) {
	var parsed ffprobeOutput
	if err := json.Unmarshal(data, &parsed); err != nil {
		return MediaProbe{}, fmt.Errorf("解析 ffprobe 输出失败: %w", err)
	}
	var out MediaProbe
	var maxStreamDur float64
	for _, st := range parsed.Streams {
		switch st.CodecType {
		case "video":
			out.HasVideo = true
			if st.Width > 0 && st.Height > 0 {
				out.Width = st.Width
				out.Height = st.Height
			}
		case "audio":
			out.HasAudio = true
		}
		if d, err := strconv.ParseFloat(strings.TrimSpace(st.Duration), 64); err == nil && d > maxStreamDur {
			maxStreamDur = d
		}
	}
	if d, err := strconv.ParseFloat(strings.TrimSpace(parsed.Format.Duration), 64); err == nil && d > 0 {
		out.Duration = d
	} else {
		out.Duration = maxStreamDur
	}
	return out, nil
}
