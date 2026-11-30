package editor

import (
	"math"
)

type bgmStyleSpec struct {
	Chords      [][]float64 // 4 组和弦频率 (Hz)
	ArpNotes    []float64   // 旋律音阶频率 (Hz)
	BeatSec     float64     // 拨弦/钢琴间隔秒数
	PadGain     float64
	MelGain     float64
	FilterAlpha float64
}

func getBGMStyleSpec(style string) bgmStyleSpec {
	switch style {
	case "guofeng_bamboo":
		// D 大调五声音阶 (D, E, F#, A, B) + 温暖古风和弦
		return bgmStyleSpec{
			Chords: [][]float64{
				{146.83, 220.00, 293.66, 369.99}, // D3, A3, D4, F#4
				{123.47, 185.00, 246.94, 329.63}, // B2, F#3, B3, E4
				{196.00, 246.94, 293.66, 369.99}, // G3, B3, D4, F#4
				{110.00, 164.81, 220.00, 293.66}, // A2, E3, A3, D4
			},
			ArpNotes:    []float64{293.66, 329.63, 369.99, 440.00, 493.88, 587.33, 659.25, 739.99},
			BeatSec:     0.65,
			PadGain:     0.28,
			MelGain:     0.42,
			FilterAlpha: 0.22,
		}
	case "nature_park":
		// Fmaj7 -> Cmaj7 -> Dm9 -> Bbmaj7 舒缓自然
		return bgmStyleSpec{
			Chords: [][]float64{
				{174.61, 220.00, 261.63, 329.63},
				{130.81, 196.00, 246.94, 329.63},
				{146.83, 220.00, 261.63, 329.63},
				{116.54, 174.61, 220.00, 293.66},
			},
			ArpNotes:    []float64{349.23, 392.00, 440.00, 523.25, 587.33, 659.25},
			BeatSec:     0.72,
			PadGain:     0.32,
			MelGain:     0.36,
			FilterAlpha: 0.20,
		}
	case "cinematic_epic":
		// Dm9 -> Bbmaj7 -> Gm7 -> A7sus4 宏大氛围
		return bgmStyleSpec{
			Chords: [][]float64{
				{73.42, 146.83, 220.00, 329.63},
				{58.27, 116.54, 174.61, 293.66},
				{98.00, 146.83, 233.08, 293.66},
				{110.00, 164.81, 220.00, 293.66},
			},
			ArpNotes:    []float64{293.66, 349.23, 440.00, 523.25, 587.33},
			BeatSec:     0.88,
			PadGain:     0.40,
			MelGain:     0.28,
			FilterAlpha: 0.18,
		}
	default: // modern_arch
		// Cmaj9 -> Am9 -> Fmaj7 -> G6 极简钢琴
		return bgmStyleSpec{
			Chords: [][]float64{
				{130.81, 196.00, 246.94, 293.66},
				{110.00, 164.81, 246.94, 261.63},
				{174.61, 220.00, 261.63, 329.63},
				{196.00, 246.94, 293.66, 329.63},
			},
			ArpNotes:    []float64{261.63, 293.66, 329.63, 392.00, 440.00, 523.25, 587.33},
			BeatSec:     0.75,
			PadGain:     0.30,
			MelGain:     0.38,
			FilterAlpha: 0.24,
		}
	}
}

func synthesizeBGM(style string, durationSec float64, sampleRate int) ([]float64, []float64) {
	spec := getBGMStyleSpec(style)
	total := int(math.Round(durationSec * float64(sampleRate)))
	if total < sampleRate {
		total = sampleRate
	}
	left := make([]float64, total)
	right := make([]float64, total)

	const chordDur = 4.0
	srF := float64(sampleRate)
	melPattern := []int{0, 2, 4, 3, 5, 4, 2, 1}
	beatSamples := int(spec.BeatSec * srF)
	if beatSamples < 1 {
		beatSamples = sampleRate / 2
	}

	// 1. 合成温暖立体声 Pad + 柔和五声/大七和弦泛音旋律
	for i := 0; i < total; i++ {
		t := float64(i) / srF
		chordPos := t / chordDur
		cIdx := int(chordPos) % len(spec.Chords)
		localChordT := t - math.Floor(chordPos)*chordDur
		chordEnv := smoothChordEnv(localChordT, chordDur)
		lfo := 0.88 + 0.12*math.Sin(2*math.Pi*0.18*t)

		var pL, pR float64
		for k, f := range spec.Chords[cIdx] {
			detune := 0.32 * float64(k%2*2-1)
			pL += math.Sin(2*math.Pi*(f+detune)*t) + 0.16*math.Sin(2*math.Pi*2*(f+detune)*t)
			pR += math.Sin(2*math.Pi*(f-detune)*t) + 0.16*math.Sin(2*math.Pi*2*(f-detune)*t)
		}
		normPad := spec.PadGain * chordEnv * lfo / float64(len(spec.Chords[cIdx]))
		lVal := pL * normPad
		rVal := pR * normPad

		// 柔和旋律拨弦
		bIdx := i / beatSamples
		bOffset := float64(i%beatSamples) / srF
		nIdx := melPattern[bIdx%len(melPattern)] % len(spec.ArpNotes)
		freq := spec.ArpNotes[nIdx]
		env := 0.0
		if bOffset < 0.025 {
			env = bOffset / 0.025
		} else {
			env = math.Exp(-(bOffset - 0.025) * 2.1)
		}
		tone := (math.Sin(2*math.Pi*freq*t) + 0.18*math.Sin(2*math.Pi*2*freq*t) + 0.05*math.Sin(2*math.Pi*3*freq*t)) * env * spec.MelGain
		pan := 0.5 + 0.25*math.Sin(float64(bIdx)*0.9)
		left[i] = lVal + tone*(1.0-pan*0.5)
		right[i] = rVal + tone*(0.5+pan*0.5)
	}

	applyLowPassAndReverb(left, right, spec.FilterAlpha, sampleRate)
	applyFadesAndNormalize(left, right, durationSec, sampleRate)
	return left, right
}
