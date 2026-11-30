package editor

import (
	"fmt"
	"math"
	"strings"

	"srvor-studio/internal/storage"
)

// preparedClip 保存已完成探测、区间裁剪与转场边界计算的视频片段参数。
type preparedClip struct {
	Path               string
	HasAudio           bool
	TrimStart          float64
	TrimEnd            float64
	RawDuration        float64
	Speed              float64
	EffectiveDuration  float64
	Volume             float64
	Transition         string // "none" | "fade_black" | "crossfade"
	TransitionDuration float64
}

// FilterGraphResult 保存构建完成的 FFmpeg 多路输入参数、滤镜图及输出映射标签。
type FilterGraphResult struct {
	InputArgs     []string
	FilterComplex string
	VideoMap      string
	AudioMap      string
	TotalDuration float64
}

func prepareClip(path string, probe MediaProbe, c storage.EditorClip) (preparedClip, error) {
	if !probe.HasVideo {
		return preparedClip{}, fmt.Errorf("片段 %s 缺少视频流", path)
	}
	srcDur := probe.Duration
	if srcDur <= 0 {
		srcDur = c.Duration
	}
	if srcDur <= 0 {
		return preparedClip{}, fmt.Errorf("片段 %s 无法确定有效时长", path)
	}

	trimStart := math.Max(0, c.TrimStart)
	if trimStart >= srcDur {
		trimStart = 0
	}
	trimEnd := c.TrimEnd
	if trimEnd <= trimStart {
		trimStart = 0
		trimEnd = srcDur
	} else if trimEnd > srcDur {
		trimEnd = srcDur
	}
	rawDur := trimEnd - trimStart
	if rawDur <= 0.05 {
		return preparedClip{}, fmt.Errorf("片段 %s 裁剪后时长过短 (%.3fs)", path, rawDur)
	}

	speed := c.Speed
	if speed <= 0 {
		speed = 1.0
	}
	speed = clampRange(speed, 0.5, 2.0)

	vol := c.Volume
	if vol < 0 {
		vol = 0
	} else if vol > 3.0 {
		vol = 3.0
	}

	trans := normalizeTransition(c.Transition)
	td := c.TransitionDuration
	if trans != "none" && td <= 0 {
		td = 0.6
	}

	return preparedClip{
		Path:               path,
		HasAudio:           probe.HasAudio,
		TrimStart:          trimStart,
		TrimEnd:            trimEnd,
		RawDuration:        rawDur,
		Speed:              speed,
		EffectiveDuration:  rawDur / speed,
		Volume:             vol,
		Transition:         trans,
		TransitionDuration: td,
	}, nil
}

func normalizeTransition(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "crossfade", "fade_black", "fade_white", "blur_fade",
		"slide_left", "slide_right", "slide_up", "slide_down":
		return strings.ToLower(strings.TrimSpace(t))
	default:
		return "none"
	}
}

func isOverlapTransition(kind string) bool {
	switch kind {
	case "crossfade", "blur_fade", "slide_left", "slide_right", "slide_up", "slide_down":
		return true
	default:
		return false
	}
}

// BuildAtempoChain 生成支持任意正倍速（重点覆盖 0.5~2.0）的 FFmpeg atempo 级联滤镜串。
func BuildAtempoChain(speed float64) string {
	if speed <= 0 {
		speed = 1.0
	}
	if math.Abs(speed-1.0) < 1e-4 {
		return ""
	}
	parts := make([]string, 0, 4)
	s := speed
	for s > 2.0 {
		parts = append(parts, "atempo=2.0")
		s /= 2.0
	}
	for s < 0.5 {
		parts = append(parts, "atempo=0.5")
		s /= 0.5
	}
	parts = append(parts, fmt.Sprintf("atempo=%.4f", s))
	return strings.Join(parts, ",")
}
