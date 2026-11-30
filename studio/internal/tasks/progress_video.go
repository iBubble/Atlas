package tasks

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

func runningElapsedSec(t *Task, now time.Time) int {
	ref := t.CreatedAt
	if t.StartedAt != nil {
		ref = *t.StartedAt
	}
	return max(0, int(now.Sub(ref).Seconds()))
}

func estimateTaskTotalSec(t *Task) int {
	switch t.Kind {
	case "z_image":
		steps := max(9, paramInt(t.Params, "steps")+paramInt(t.Params, "num_inference_steps"))
		if steps <= 9 {
			return 5
		}
		return max(5, int(math.Round(float64(steps)*0.55)))
	case "qwen_edit":
		steps := paramInt(t.Params, "steps")
		if steps <= 0 {
			steps = paramInt(t.Params, "num_inference_steps")
		}
		if steps <= 0 {
			steps = 20
		}
		return max(12, int(math.Round(float64(steps)*1.8)))
	case "video":
		dur := paramFloat(t.Params, "duration", 5.0)
		steps := paramInt(t.Params, "steps")
		turbo, _ := t.Params["turbo_mode"].(string)
		if turbo == "fl2v_4step" || (steps > 0 && steps <= 6) {
			return int(math.Round(50 + dur*4.0))
		}
		return int(math.Round(120 + dur*24.0))
	case "analyze":
		pages := max(1, paramInt(t.Params, "page_count"))
		return min(150, max(25, pages*7))
	case "export":
		return 15
	default:
		return 20
	}
}

func estimateVideoDecodeTailSec(t *Task) int {
	dur := paramFloat(t.Params, "duration", 5.0)
	return min(45, max(12, int(math.Round(3.0+dur*2.6))))
}

func applyVideoRunningProgressLocked(t *Task, now time.Time, s tqdmSample, stepChanged bool) {
	if t.diffuseStartedAt.IsZero() {
		t.diffuseStartedAt = now
	}
	denoiseElapsed := max(0, int(now.Sub(t.diffuseStartedAt).Seconds()))
	if s.HasElapsed {
		denoiseElapsed = max(denoiseElapsed, s.ElapsedSeconds)
	}
	if s.Step > t.prevStep {
		var dt float64
		if t.prevStep == 0 && s.Step == 1 {
			dt = float64(denoiseElapsed)
		} else if s.Step-t.prevStep == 1 && denoiseElapsed >= t.prevStepElapsed {
			dt = float64(denoiseElapsed - t.prevStepElapsed)
		}
		if dt > t.heavyStepSec {
			t.heavyStepSec = dt
		}
		t.prevStep, t.prevStepElapsed = s.Step, denoiseElapsed
	}

	runElapsed := runningElapsedSec(t, now)
	tailSec := estimateVideoDecodeTailSec(t)
	if s.Step >= s.TotalSteps {
		t.Stage, t.StageLabel = stageDecoding, "VAE 解码与封装中"
		if t.decodingStartedAt.IsZero() {
			t.decodingStartedAt = now
			t.etaAnchor, t.etaAnchorAt, t.etaAnchorSet = tailSec, now, true
		}
		decElapsed := max(0, int(now.Sub(t.decodingStartedAt).Seconds()))
		rem := max(1, t.etaAnchor-int(now.Sub(t.etaAnchorAt).Seconds()))
		t.StageETASeconds, t.ETASeconds = rem, rem
		t.EstimatedTotalSeconds = runElapsed + rem
		t.Progress = min(99, 88+(decElapsed*11)/tailSec)
		t.ProgressDetail = fmt.Sprintf("第 %d / %d 步已完成 · VAE 解码中", s.TotalSteps, s.TotalSteps)
		return
	}

	t.Stage, t.StageLabel = stageDiffusing, "扩散去噪推理中"
	if s.Step == 0 {
		est := estimateTaskTotalSec(t)
		t.Progress = 10
		t.ETASeconds = max(20, est-runElapsed)
		t.StageETASeconds = max(10, t.ETASeconds-tailSec)
		t.EstimatedTotalSeconds = runElapsed + t.ETASeconds
		t.ProgressDetail = fmt.Sprintf("第 0 / %d 步 · 正在计算首步耗时", s.TotalSteps)
		return
	}

	avgSec := float64(denoiseElapsed) / float64(s.Step)
	remSteps := s.TotalSteps - s.Step
	if stepChanged {
		if avgSec <= 0 && s.HasETA && s.ETASeconds > 0 && remSteps > 0 {
			avgSec = float64(s.ETASeconds) / float64(remSteps)
		}
		estDenoise := avgSec * float64(remSteps)
		if s.TotalSteps >= 8 && avgSec > 0 && t.heavyStepSec > avgSec*1.5 {
			estDenoise += 0.5 * t.heavyStepSec
		}
		cand := int(math.Round(estDenoise)) + tailSec
		if !t.etaAnchorSet {
			t.etaAnchor, t.etaAnchorAt, t.etaAnchorSet = cand, now, true
		} else {
			curDisp := max(0, t.etaAnchor-int(now.Sub(t.etaAnchorAt).Seconds()))
			if cand >= curDisp {
				t.etaAnchor, t.etaAnchorAt = curDisp, now
			} else {
				drop := int(math.Round(float64(curDisp-cand) * 0.5))
				t.etaAnchor, t.etaAnchorAt = max(cand, curDisp-drop), now
			}
		}
	}

	basePct := 10 + (s.Step*78)/s.TotalSteps
	nextPct := 10 + ((s.Step+1)*78)/s.TotalSteps
	intra := 0
	if stepDur := max(2.0, avgSec); !t.lastStepAt.IsZero() && nextPct > basePct+1 {
		frac := min(0.85, max(0.0, now.Sub(t.lastStepAt).Seconds()/stepDur))
		intra = int(frac * float64(nextPct-basePct))
	}
	t.Progress = min(88, max(11, basePct+intra))

	eta := max(1, t.etaAnchor-int(now.Sub(t.etaAnchorAt).Seconds()))
	t.ETASeconds = eta
	t.StageETASeconds = max(0, eta-tailSec)
	t.EstimatedTotalSeconds = runElapsed + eta

	parts := []string{fmt.Sprintf("第 %d / %d 步", t.Step, t.TotalSteps)}
	if t.StepRate != "" {
		parts = append(parts, t.StepRate)
	}
	t.ProgressDetail = strings.Join(parts, " · ")
}

func paramFloat(params map[string]any, key string, def float64) float64 {
	if params == nil {
		return def
	}
	switch v := params[key].(type) {
	case float64:
		if v > 0 {
			return v
		}
	case int:
		if v > 0 {
			return float64(v)
		}
	case string:
		if p, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && p > 0 {
			return p
		}
	}
	return def
}
