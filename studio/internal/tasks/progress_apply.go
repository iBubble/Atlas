package tasks

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

func applyProgressLocked(t *Task, now time.Time, obs logObservation, qinfo queueInfo) {
	if t.FinishedAt == nil {
		d := max(0, now.Sub(t.CreatedAt))
		t.ElapsedMS = d.Milliseconds()
		t.ElapsedSeconds = int(d.Seconds())
	} else {
		t.ElapsedSeconds = int(max(0, t.ElapsedMS) / 1000)
	}

	switch t.Status {
	case StatusQueued:
		t.Stage, t.QueuePosition, t.Progress = stageQueued, qinfo.position, 0
		t.QueueWaitSeconds = qinfo.waitSec
		own := estimateTaskTotalSec(t)
		t.StageETASeconds = qinfo.waitSec
		t.ETASeconds = qinfo.waitSec + own
		t.EstimatedTotalSeconds = qinfo.waitSec + own
		if qinfo.position > 0 {
			t.StageLabel = fmt.Sprintf("排队中（前方第 %d 位）", qinfo.position)
			t.ProgressDetail = fmt.Sprintf("前方有 %d 个任务正在执行或排队", qinfo.position)
		} else {
			t.StageLabel = "排队中"
			t.ProgressDetail = "正在等待资源调度"
		}
	case StatusRunning:
		t.QueuePosition, t.QueueWaitSeconds = 0, 0
		prevStage := t.Stage
		applyRunningProgressLocked(t, now, obs)
		if t.Stage != prevStage || t.stageStartedAt.IsZero() {
			t.stageStartedAt = now
		}
		if t.Progress < t.maxProgress {
			t.Progress = t.maxProgress
		} else {
			t.maxProgress = t.Progress
		}
	case StatusSucceeded:
		t.Stage, t.StageLabel, t.Progress, t.ETASeconds, t.StageETASeconds, t.QueuePosition = stageDone, "已完成", 100, 0, 0, 0
		t.EstimatedTotalSeconds = t.ElapsedSeconds
		if obs.attempted && obs.readable && obs.sample.Found {
			t.TotalSteps = obs.sample.TotalSteps
		}
		if t.TotalSteps > 0 {
			t.Step = t.TotalSteps
		}
		t.ProgressDetail = "已完成 · 总耗时 " + formatChineseDuration(t.ElapsedSeconds)
	case StatusFailed:
		t.Stage, t.StageLabel, t.ETASeconds, t.StageETASeconds, t.QueuePosition = stageFailed, "执行失败", -1, -1, 0
		t.ProgressDetail = "执行失败 · 已耗时 " + formatChineseDuration(t.ElapsedSeconds)
	case StatusCanceled:
		t.Stage, t.StageLabel, t.ETASeconds, t.StageETASeconds, t.QueuePosition = stageCancelled, "已取消", -1, -1, 0
		t.ProgressDetail = "任务已取消 · 已耗时 " + formatChineseDuration(t.ElapsedSeconds)
	}
	t.Detail = t.ProgressDetail
}

func applyRunningProgressLocked(t *Task, now time.Time, obs logObservation) {
	if t.customStage != "" {
		applyCustomProgressLocked(t, now)
		return
	}
	if obs.attempted && obs.readable && obs.newOffset != t.logOffset {
		t.logOffset = obs.newOffset
	}
	if obs.attempted && obs.readable && obs.sample.Found {
		if !t.seenInitialStep && obs.sample.Step >= 2 && t.StartedAt != nil && now.Sub(*t.StartedAt) < 15*time.Second {
			obs.sample.Found = false
		} else {
			t.seenInitialStep = true
			t.lastSample = obs.sample
			t.hasSample = true
		}
	}

	if !t.hasSample {
		applyPrepProgressLocked(t, now)
		return
	}

	s := t.lastSample
	t.Step, t.TotalSteps = s.Step, s.TotalSteps
	if s.StepRate != "" {
		t.StepRate = s.StepRate
	}
	stepKey := fmt.Sprintf("%d/%d", s.Step, s.TotalSteps)
	stepChanged := stepKey != t.lastStepKey
	if stepChanged {
		t.lastStepKey, t.lastStepAt, t.lastRawETA, t.lastHasETA = stepKey, now, s.ETASeconds, s.HasETA
	}
	if t.Kind == "video" {
		applyVideoRunningProgressLocked(t, now, s, stepChanged)
		return
	}
	applyQwenEditRunningProgressLocked(t, now, s)
}

func applyCustomProgressLocked(t *Task, now time.Time) {
	t.Stage, t.StageLabel = t.customStage, t.customLabel
	runElapsed := runningElapsedSec(t, now)
	estTotal := estimateTaskTotalSec(t)
	pct := t.customProgress
	if !t.customStartedAt.IsZero() && pct > 0 && pct < 95 {
		stSec := int(now.Sub(t.customStartedAt).Seconds())
		// 每 3 秒温和推进 1%，不超过当前阶段上限
		pct = min(min(96, t.customProgress+8), pct+stSec/3)
	}
	t.Progress = pct
	if pct > 5 {
		rem := max(1, int(math.Round(float64(max(1, runElapsed))*float64(100-pct)/float64(pct))))
		if estTotal > runElapsed && rem > estTotal*2 {
			rem = estTotal - runElapsed
		}
		t.ETASeconds = rem
		t.StageETASeconds = rem
		t.EstimatedTotalSeconds = runElapsed + rem
	} else {
		t.ETASeconds = max(5, estTotal-runElapsed)
		t.StageETASeconds = t.ETASeconds
		t.EstimatedTotalSeconds = estTotal
	}
	if t.customDetail != "" {
		t.ProgressDetail = t.customDetail
	} else {
		t.ProgressDetail = t.customLabel
	}
}

func applyPrepProgressLocked(t *Task, now time.Time) {
	if t.Kind == "z_image" {
		applyZImageSmoothProgressLocked(t, now)
		return
	}
	runElapsed := runningElapsedSec(t, now)
	estTotal := estimateTaskTotalSec(t)
	t.Stage = stageEncoding
	if t.Kind == "video" {
		prepTotal := 15
		t.StageLabel = "提示词编码与首帧预处理中"
		t.Progress = min(10, 2+(runElapsed*8)/prepTotal)
		t.StageETASeconds = max(1, prepTotal-runElapsed)
		t.ETASeconds = max(t.StageETASeconds+40, estTotal-runElapsed)
		t.EstimatedTotalSeconds = runElapsed + t.ETASeconds
		t.ProgressDetail = "提示词编码与首帧预处理中"
		return
	}
	prepTotal := 6
	t.StageLabel = "参考图编码与预处理中"
	t.Progress = min(12, 4+(runElapsed*8)/prepTotal)
	t.StageETASeconds = max(1, prepTotal-runElapsed)
	t.ETASeconds = max(t.StageETASeconds+15, estTotal-runElapsed)
	t.EstimatedTotalSeconds = runElapsed + t.ETASeconds
	t.ProgressDetail = "参考图编码与预处理中"
}

func paramInt(params map[string]any, key string) int {
	if params == nil {
		return 0
	}
	switch v := params[key].(type) {
	case int:
		return v
	case float64:
		return int(v)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	}
	return 0
}
