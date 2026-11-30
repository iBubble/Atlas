package tasks

import (
	"fmt"
	"strings"
	"time"
)

func applyQwenEditRunningProgressLocked(t *Task, now time.Time, s tqdmSample) {
	runElapsed := runningElapsedSec(t, now)
	if s.Step >= s.TotalSteps {
		t.Stage, t.StageLabel = stageDecoding, "图像解码与封装中"
		t.Progress = 95
		t.StageETASeconds, t.ETASeconds = 2, 2
		t.EstimatedTotalSeconds = runElapsed + 2
		t.ProgressDetail = fmt.Sprintf("第 %d / %d 步已完成 · 正在解码保存", s.TotalSteps, s.TotalSteps)
		return
	}

	t.Stage, t.StageLabel = stageDiffusing, "图像重绘推理中"
	basePct := 12 + (s.Step*78)/s.TotalSteps
	nextPct := 12 + ((s.Step+1)*78)/s.TotalSteps
	intra := 0
	if !t.lastStepAt.IsZero() && nextPct > basePct+1 {
		frac := min(0.85, max(0.0, now.Sub(t.lastStepAt).Seconds()/1.8))
		intra = int(frac * float64(nextPct-basePct))
	}
	t.Progress = min(90, max(12, basePct+intra))

	stageRem := -1
	if t.lastHasETA && t.lastRawETA >= 0 {
		stageRem = max(0, t.lastRawETA-int(now.Sub(t.lastStepAt).Seconds()))
	} else if s.Step > 0 {
		avg := max(1.0, float64(runElapsed)/float64(s.Step))
		stageRem = max(1, int(avg*float64(s.TotalSteps-s.Step)))
	}
	t.StageETASeconds = stageRem
	if stageRem >= 0 {
		t.ETASeconds = stageRem + 3
		t.EstimatedTotalSeconds = runElapsed + t.ETASeconds
	} else {
		t.ETASeconds = max(5, estimateTaskTotalSec(t)-runElapsed)
		t.EstimatedTotalSeconds = runElapsed + t.ETASeconds
	}
	parts := []string{fmt.Sprintf("第 %d / %d 步", t.Step, s.TotalSteps)}
	if t.StepRate != "" {
		parts = append(parts, t.StepRate)
	}
	t.ProgressDetail = strings.Join(parts, " · ")
}

func applyZImageSmoothProgressLocked(t *Task, now time.Time) {
	estSec := float64(estimateTaskTotalSec(t))
	steps := max(9, paramInt(t.Params, "steps")+paramInt(t.Params, "num_inference_steps"))
	runSec := max(0.0, now.Sub(refStart(t)).Seconds())
	pct := min(94, max(12, 12+int((runSec/estSec)*80)))
	rem := max(1, int(estSec-runSec+0.5))

	t.Stage, t.StageLabel = stageDiffusing, "Z-Image-Turbo 极速生图中"
	t.Progress, t.TotalSteps = pct, steps
	t.StageETASeconds, t.ETASeconds = rem, rem
	t.EstimatedTotalSeconds = int(runSec) + rem
	t.ProgressDetail = fmt.Sprintf("Z-Image-Turbo 极速生图中（%d 步）", steps)
}

func refStart(t *Task) time.Time {
	if t.StartedAt != nil {
		return *t.StartedAt
	}
	return t.CreatedAt
}

func formatChineseDuration(sec int) string {
	sec = max(0, sec)
	h, m, s := sec/3600, (sec%3600)/60, sec%60
	if h > 0 {
		return fmt.Sprintf("%d小时%d分%d秒", h, m, s)
	}
	if m > 0 {
		return fmt.Sprintf("%d分%d秒", m, s)
	}
	return fmt.Sprintf("%d秒", s)
}
