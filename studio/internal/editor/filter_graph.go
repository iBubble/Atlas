package editor

import (
	"errors"
	"fmt"
	"strings"

	"srvor-studio/internal/storage"
)

type clipBoundary struct {
	Kind     string  // "none" | "fade_black" | "fade_white" | "crossfade" | "blur_fade" | "slide_*"
	Duration float64 // 转场时长（fade_black / fade_white 每侧取一半）
}

type filterSegment struct {
	VLabel   string
	ALabel   string
	Duration float64
	InKind   string  // 进入该段的重叠转场类型
	InCross  float64 // 从上一段重叠进入的交叉时长
}

// BuildFilterGraph 构建兼容 FFmpeg 4.2.4 的多片段拼接、转场、BGM 混音与 ASS 烧录滤镜图。
func BuildFilterGraph(ep storage.EditorProject, clips []preparedClip, bgmPath string, assFilter string) (FilterGraphResult, error) {
	return BuildFilterGraphWithAudio(ep, clips, bgmPath, "", assFilter)
}

// BuildFilterGraphWithAudio 构建支持三路音频（片段原声/BGM/旁白）防衰减智能混音的 FFmpeg 4.2.4 滤镜图。
func BuildFilterGraphWithAudio(ep storage.EditorProject, clips []preparedClip, bgmPath, voicePath, assFilter string) (FilterGraphResult, error) {
	if len(clips) == 0 {
		return FilterGraphResult{}, errors.New("没有可用于导出的有效视频片段")
	}
	w, h, fps := normalizeCanvas(ep)
	boundaries := computeBoundaries(clips)
	hasAudibleClips := anyAudibleClip(clips)
	hasBGM := strings.TrimSpace(bgmPath) != ""
	hasVoice := strings.TrimSpace(voicePath) != ""
	includeClipAudio := hasAudibleClips || (!hasBGM && !hasVoice)

	inputArgs := make([]string, 0, len(clips)*2+6)
	for _, c := range clips {
		inputArgs = append(inputArgs, "-i", c.Path)
	}

	filters := make([]string, 0, len(clips)*3+12)
	for i, c := range clips {
		vChain, aChain := buildClipChains(i, c, boundaries, len(clips), w, h, fps, includeClipAudio)
		filters = append(filters, vChain)
		if aChain != "" {
			filters = append(filters, aChain)
		}
	}

	segs, segFilters := buildSegments(clips, boundaries, includeClipAudio)
	filters = append(filters, segFilters...)

	vBase, aBase, totalDur, joinFilters := joinSegments(segs, w, h, fps, includeClipAudio)
	filters = append(filters, joinFilters...)

	nextIdx := len(clips)
	var audioFilters []string
	audioOut := ""
	inputArgs, audioFilters, audioOut = buildMixedAudio(ep, inputArgs, nextIdx, totalDur, hasAudibleClips, aBase, bgmPath, voicePath)
	filters = append(filters, audioFilters...)

	videoOut := vBase
	if strings.TrimSpace(assFilter) != "" {
		filters = append(filters, fmt.Sprintf("%s%s[vout]", vBase, assFilter))
		videoOut = "[vout]"
	}

	return FilterGraphResult{
		InputArgs:     inputArgs,
		FilterComplex: strings.Join(filters, ";"),
		VideoMap:      videoOut,
		AudioMap:      audioOut,
		TotalDuration: totalDur,
	}, nil
}

func anyAudibleClip(clips []preparedClip) bool {
	for _, c := range clips {
		if c.HasAudio && c.Volume > 0 {
			return true
		}
	}
	return false
}
