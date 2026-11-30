package editor

import (
	"fmt"
	"strings"
)

func buildSegments(clips []preparedClip, bounds []clipBoundary, includeAudio bool) ([]filterSegment, []string) {
	segs := make([]filterSegment, 0, len(clips))
	filters := make([]string, 0, len(clips))

	start := 0
	for start < len(clips) {
		end := start
		for end < len(clips)-1 && !isOverlapTransition(bounds[end].Kind) {
			end++
		}
		inKind := ""
		inCross := 0.0
		if start > 0 && isOverlapTransition(bounds[start-1].Kind) {
			inKind = bounds[start-1].Kind
			inCross = bounds[start-1].Duration
		}

		segDur := 0.0
		for k := start; k <= end; k++ {
			segDur += clips[k].EffectiveDuration
		}

		if start == end {
			aLbl := ""
			if includeAudio {
				aLbl = fmt.Sprintf("[a%d]", start)
			}
			segs = append(segs, filterSegment{
				VLabel:   fmt.Sprintf("[v%d]", start),
				ALabel:   aLbl,
				Duration: segDur,
				InKind:   inKind,
				InCross:  inCross,
			})
		} else {
			var concatIn strings.Builder
			for k := start; k <= end; k++ {
				if includeAudio {
					fmt.Fprintf(&concatIn, "[v%d][a%d]", k, k)
				} else {
					fmt.Fprintf(&concatIn, "[v%d]", k)
				}
			}
			segIdx := len(segs)
			sv := fmt.Sprintf("[sv%d]", segIdx)
			sa := ""
			if includeAudio {
				sa = fmt.Sprintf("[sa%d]", segIdx)
				filters = append(filters, fmt.Sprintf("%sconcat=n=%d:v=1:a=1%s%s", concatIn.String(), end-start+1, sv, sa))
			} else {
				filters = append(filters, fmt.Sprintf("%sconcat=n=%d:v=1:a=0%s", concatIn.String(), end-start+1, sv))
			}
			segs = append(segs, filterSegment{
				VLabel:   sv,
				ALabel:   sa,
				Duration: segDur,
				InKind:   inKind,
				InCross:  inCross,
			})
		}
		start = end + 1
	}
	return segs, filters
}

func joinSegments(segs []filterSegment, w, h, fps int, includeAudio bool) (string, string, float64, []string) {
	if len(segs) == 1 {
		return segs[0].VLabel, segs[0].ALabel, segs[0].Duration, nil
	}

	offsets := make([]float64, len(segs))
	curEnd := segs[0].Duration
	for i := 1; i < len(segs); i++ {
		offsets[i] = curEnd - segs[i].InCross
		curEnd = offsets[i] + segs[i].Duration
	}
	totalDur := curEnd

	filters := make([]string, 0, len(segs)*3)
	filters = append(filters, fmt.Sprintf("color=c=black:s=%dx%d:r=%d:d=%.4f[vcanvas]", w, h, fps, totalDur))
	filters = append(filters, fmt.Sprintf("[vcanvas]%soverlay=eof_action=pass[ov0]", segs[0].VLabel))

	prevV := "[ov0]"
	prevA := segs[0].ALabel
	for i := 1; i < len(segs); i++ {
		prepFlt, ovFlt, nextV := buildOverlapTransitionFilters(i, segs[i], prevV, offsets[i])
		filters = append(filters, prepFlt, ovFlt)
		prevV = nextV

		if includeAudio {
			acLbl := fmt.Sprintf("[ac%d]", i)
			filters = append(filters, fmt.Sprintf("%s%sacrossfade=d=%.4f:c1=tri:c2=tri%s",
				prevA, segs[i].ALabel, segs[i].InCross, acLbl))
			prevA = acLbl
		}
	}

	filters = append(filters, fmt.Sprintf("%sformat=yuv420p[vbase]", prevV))
	return "[vbase]", prevA, totalDur, filters
}

func buildOverlapTransitionFilters(idx int, seg filterSegment, prevV string, off float64) (string, string, string) {
	fadeLbl := fmt.Sprintf("[svf%d]", idx)
	ovLbl := fmt.Sprintf("[ov%d]", idx)
	d := seg.InCross

	switch seg.InKind {
	case "blur_fade":
		prep := fmt.Sprintf("%sgblur=sigma=12:enable='lte(t\\,%.4f)',format=yuva420p,fade=t=in:st=0:d=%.4f:alpha=1,setpts=PTS-STARTPTS+%.4f/TB%s",
			seg.VLabel, d*0.65, d, off, fadeLbl)
		ov := fmt.Sprintf("%s%soverlay=eof_action=pass%s", prevV, fadeLbl, ovLbl)
		return prep, ov, ovLbl
	case "slide_left", "slide_right", "slide_up", "slide_down":
		prep := fmt.Sprintf("%ssetpts=PTS-STARTPTS+%.4f/TB%s", seg.VLabel, off, fadeLbl)
		ov := buildSlideOverlayFilter(seg.InKind, prevV, fadeLbl, ovLbl, off, d)
		return prep, ov, ovLbl
	default: // crossfade
		prep := fmt.Sprintf("%sformat=yuva420p,fade=t=in:st=0:d=%.4f:alpha=1,setpts=PTS-STARTPTS+%.4f/TB%s",
			seg.VLabel, d, off, fadeLbl)
		ov := fmt.Sprintf("%s%soverlay=eof_action=pass%s", prevV, fadeLbl, ovLbl)
		return prep, ov, ovLbl
	}
}

func buildSlideOverlayFilter(kind, prevV, fadeLbl, ovLbl string, off, d float64) string {
	axis, dim, sign := "x", "W", ""
	switch kind {
	case "slide_right":
		sign = "-"
	case "slide_up":
		axis, dim, sign = "y", "H", ""
	case "slide_down":
		axis, dim, sign = "y", "H", "-"
	}
	expr := fmt.Sprintf("if(lt(t-%.4f\\,%.4f)\\,%s%s*pow(1-(t-%.4f)/%.4f\\,2)\\,0)",
		off, d, sign, dim, off, d)
	if axis == "x" {
		return fmt.Sprintf("%s%soverlay=x='%s':y=0:eof_action=pass%s", prevV, fadeLbl, expr, ovLbl)
	}
	return fmt.Sprintf("%s%soverlay=x=0:y='%s':eof_action=pass%s", prevV, fadeLbl, expr, ovLbl)
}
