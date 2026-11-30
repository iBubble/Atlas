package editor

import (
	"math"
)

func smoothChordEnv(localT, chordDur float64) float64 {
	const edge = 0.45
	if localT < edge {
		return 0.55 + 0.45*(localT/edge)
	}
	if localT > chordDur-edge {
		return 0.55 + 0.45*((chordDur-localT)/edge)
	}
	return 1.0
}

func applyLowPassAndReverb(left, right []float64, alpha float64, sampleRate int) {
	var lpL, lpR float64
	for i := range left {
		lpL += alpha * (left[i] - lpL)
		lpR += alpha * (right[i] - lpR)
		left[i] = lpL
		right[i] = lpR
	}

	d1 := int(0.19 * float64(sampleRate))
	d2 := int(0.37 * float64(sampleRate))
	for i := 0; i < len(left); i++ {
		if i >= d1 {
			left[i] += 0.22 * right[i-d1]
			right[i] += 0.22 * left[i-d1]
		}
		if i >= d2 {
			left[i] += 0.12 * left[i-d2]
			right[i] += 0.12 * right[i-d2]
		}
	}
}

func applyFadesAndNormalize(left, right []float64, durationSec float64, sampleRate int) {
	fadeInSec := math.Min(1.5, durationSec*0.35)
	fadeOutSec := math.Min(2.0, durationSec*0.40)
	fadeInN := int(fadeInSec * float64(sampleRate))
	fadeOutN := int(fadeOutSec * float64(sampleRate))
	total := len(left)

	for i := 0; i < total; i++ {
		g := 1.0
		if fadeInN > 0 && i < fadeInN {
			g *= float64(i) / float64(fadeInN)
		}
		if fadeOutN > 0 && i >= total-fadeOutN {
			rem := total - 1 - i
			if rem < 0 {
				rem = 0
			}
			g *= float64(rem) / float64(fadeOutN)
		}
		left[i] *= g
		right[i] *= g
	}

	maxAbs := 0.0
	for i := 0; i < total; i++ {
		if a := math.Abs(left[i]); a > maxAbs {
			maxAbs = a
		}
		if a := math.Abs(right[i]); a > maxAbs {
			maxAbs = a
		}
	}
	targetPeak := math.Pow(10.0, -6.0/20.0) // -6 dBFS
	if maxAbs > 1e-9 {
		scale := targetPeak / maxAbs
		for i := 0; i < total; i++ {
			left[i] = clampRange(left[i]*scale, -0.98, 0.98)
			right[i] = clampRange(right[i]*scale, -0.98, 0.98)
		}
	}
}
