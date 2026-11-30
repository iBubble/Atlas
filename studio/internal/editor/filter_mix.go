package editor

import (
	"fmt"
	"math"
	"strings"

	"srvor-studio/internal/storage"
)

func normalizeCanvas(ep storage.EditorProject) (int, int, int) {
	w, h, fps := ep.Width, ep.Height, ep.FPS
	if w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 720
	}
	if fps <= 0 {
		fps = 24
	}
	return w, h, fps
}

func computeBoundaries(clips []preparedClip) []clipBoundary {
	n := len(clips)
	if n <= 1 {
		return nil
	}
	out := make([]clipBoundary, n-1)
	for i := 0; i < n-1; i++ {
		kind := clips[i].Transition
		td := clips[i].TransitionDuration
		maxTD := math.Min(clips[i].EffectiveDuration, clips[i+1].EffectiveDuration) * 0.45
		if kind == "none" || maxTD <= 0.05 || td <= 0.05 {
			out[i] = clipBoundary{Kind: "none", Duration: 0}
			continue
		}
		if td > maxTD {
			td = maxTD
		}
		out[i] = clipBoundary{Kind: kind, Duration: td}
	}
	return out
}

func buildClipChains(idx int, c preparedClip, bounds []clipBoundary, totalClips, w, h, fps int, includeAudio bool) (string, string) {
	v := fmt.Sprintf("[%d:v]trim=start=%.4f:end=%.4f,setpts=(PTS-STARTPTS)/%.4f,fps=%d,scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:black,setsar=1,format=yuv420p",
		idx, c.TrimStart, c.TrimEnd, c.Speed, fps, w, h, w, h)

	var a string
	if includeAudio {
		if c.HasAudio && c.Volume > 0 {
			a = fmt.Sprintf("[%d:a]atrim=start=%.4f:end=%.4f,asetpts=PTS-STARTPTS", idx, c.TrimStart, c.TrimEnd)
			if at := BuildAtempoChain(c.Speed); at != "" {
				a += "," + at
			}
			a += fmt.Sprintf(",volume=%.4f,aresample=48000:async=1,aformat=sample_fmts=fltp:sample_rates=48000:channel_layouts=stereo", c.Volume)
		} else {
			a = fmt.Sprintf("anullsrc=r=48000:cl=stereo,atrim=duration=%.4f,asetpts=PTS-STARTPTS", c.EffectiveDuration)
		}
	}

	if idx > 0 && idx-1 < len(bounds) {
		if fc, ok := fadeColorForKind(bounds[idx-1].Kind); ok {
			half := bounds[idx-1].Duration * 0.5
			v += fmt.Sprintf(",fade=t=in:st=0:d=%.4f:color=%s", half, fc)
			if includeAudio {
				a += fmt.Sprintf(",afade=t=in:st=0:d=%.4f", half)
			}
		}
	}
	if idx < totalClips-1 && idx < len(bounds) {
		if fc, ok := fadeColorForKind(bounds[idx].Kind); ok {
			half := bounds[idx].Duration * 0.5
			st := math.Max(0, c.EffectiveDuration-half)
			v += fmt.Sprintf(",fade=t=out:st=%.4f:d=%.4f:color=%s", st, half, fc)
			if includeAudio {
				a += fmt.Sprintf(",afade=t=out:st=%.4f:d=%.4f", st, half)
			}
		}
	}

	if includeAudio {
		return v + fmt.Sprintf("[v%d]", idx), a + fmt.Sprintf("[a%d]", idx)
	}
	return v + fmt.Sprintf("[v%d]", idx), ""
}

func fadeColorForKind(kind string) (string, bool) {
	switch kind {
	case "fade_black":
		return "black", true
	case "fade_white":
		return "white", true
	default:
		return "", false
	}
}

func buildMixedAudio(
	ep storage.EditorProject,
	inputArgs []string,
	nextIdx int,
	totalDur float64,
	hasAudibleClips bool,
	aBase string,
	bgmPath string,
	voicePath string,
) ([]string, []string, string) {
	hasBGM := strings.TrimSpace(bgmPath) != ""
	hasVoice := strings.TrimSpace(voicePath) != ""
	if !hasBGM && !hasVoice {
		return inputArgs, nil, aBase
	}

	filters := make([]string, 0, 4)
	active := make([]string, 0, 3)
	if hasAudibleClips && aBase != "" {
		active = append(active, aBase)
	}

	if hasBGM {
		inputArgs = append(inputArgs, "-stream_loop", "-1", "-i", bgmPath)
		bgmVol := 0.3
		bgmFade := false
		if ep.BGM != nil {
			bgmVol = clampRange(ep.BGM.Volume, 0, 3.0)
			bgmFade = ep.BGM.FadeOut
		}
		if hasVoice {
			bgmVol *= 0.55 // 有旁白时 BGM 自动避让
		}
		bgmChain := fmt.Sprintf("[%d:a]atrim=duration=%.4f,asetpts=PTS-STARTPTS,volume=%.4f,aresample=48000:async=1,aformat=sample_fmts=fltp:sample_rates=48000:channel_layouts=stereo",
			nextIdx, totalDur, bgmVol)
		if bgmFade && totalDur > 0.2 {
			fd := math.Min(1.5, totalDur*0.5)
			st := math.Max(0, totalDur-fd)
			bgmChain += fmt.Sprintf(",afade=t=out:st=%.4f:d=%.4f", st, fd)
		}
		bgmChain += "[abgm]"
		filters = append(filters, bgmChain)
		active = append(active, "[abgm]")
		nextIdx++
	}

	if hasVoice {
		inputArgs = append(inputArgs, "-i", voicePath)
		voVol := 1.0
		voDelay := 0.0
		if ep.Voiceover != nil {
			voVol = clampRange(ep.Voiceover.Volume, 0, 3.0)
			if ep.Voiceover.DelaySec > 0 {
				voDelay = ep.Voiceover.DelaySec
			}
		}
		voChain := fmt.Sprintf("[%d:a]aresample=48000:async=1,aformat=sample_fmts=fltp:sample_rates=48000:channel_layouts=stereo", nextIdx)
		if voDelay > 0.001 {
			ms := int(math.Round(voDelay * 1000.0))
			voChain += fmt.Sprintf(",adelay=%d|%d", ms, ms)
		}
		voChain += fmt.Sprintf(",atrim=duration=%.4f,asetpts=PTS-STARTPTS,volume=%.4f[avoice]", totalDur, voVol)
		filters = append(filters, voChain)
		active = append(active, "[avoice]")
	}

	if len(active) == 1 {
		return inputArgs, filters, active[0]
	}
	gain := 1.9
	if len(active) >= 3 {
		gain = 2.7
	}
	filters = append(filters, fmt.Sprintf("%samix=inputs=%d:duration=first:dropout_transition=2,volume=%.2f[aout]",
		strings.Join(active, ""), len(active), gain))
	return inputArgs, filters, "[aout]"
}
