package tasks

import (
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	StageQueued    = "queued"
	StageEncoding  = "encoding"
	StageDiffusing = "diffusing"
	StageDecoding  = "decoding"
	StageDone      = "done"
	StageFailed    = "failed"
	StageCancelled = "cancelled"

	maxLogTailBytes = 64 * 1024
)

var (
	ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
	tqdmRe       = regexp.MustCompile(`(\d{1,3})%\|[^|\r\n]*\|\s*(\d+)/(\d+)\s*\[([0-9:]+)<([0-9:?]+),\s*([0-9.?]+\s*(?:s/it|it/s))`)
)

// tqdmSample holds the latest parsed tqdm progress line from engine logs.
type tqdmSample struct {
	Percent        int
	Step           int
	TotalSteps     int
	ElapsedSeconds int
	HasElapsed     bool
	ETASeconds     int
	HasETA         bool
	StepRate       string
	Found          bool
}

// readLogTail reads at most maxLogTailBytes from [offset, EOF] in path.
// If the log file was truncated/rotated (size < offset), effectiveOffset resets to 0.
func readLogTail(path string, offset int64) (data []byte, effectiveOffset int64, err error) {
	if path == "" {
		return nil, offset, os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, offset, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, offset, err
	}
	size := fi.Size()
	effectiveOffset = offset
	if size < effectiveOffset {
		effectiveOffset = 0
	}
	if size <= effectiveOffset {
		return nil, effectiveOffset, nil
	}

	readStart := effectiveOffset
	if size-readStart > maxLogTailBytes {
		readStart = size - maxLogTailBytes
	}
	buf := make([]byte, size-readStart)
	n, err := f.ReadAt(buf, readStart)
	if err != nil && err != io.EOF {
		return nil, effectiveOffset, err
	}
	return buf[:n], effectiveOffset, nil
}

// parseLatestTqdm scans raw log bytes split by \r and \n and extracts the latest tqdm progress entry.
func parseLatestTqdm(raw []byte) tqdmSample {
	if len(raw) == 0 {
		return tqdmSample{ETASeconds: -1}
	}
	cleaned := ansiEscapeRe.ReplaceAllString(string(raw), "")
	parts := strings.FieldsFunc(cleaned, func(r rune) bool {
		return r == '\r' || r == '\n'
	})

	latest := tqdmSample{ETASeconds: -1}
	for _, seg := range parts {
		matches := tqdmRe.FindAllStringSubmatch(seg, -1)
		for _, m := range matches {
			pct, err1 := strconv.Atoi(m[1])
			step, err2 := strconv.Atoi(m[2])
			total, err3 := strconv.Atoi(m[3])
			if err1 != nil || err2 != nil || err3 != nil || total <= 0 {
				continue
			}
			el, hasEl := parseClockSeconds(m[4])
			eta, hasETA := parseClockSeconds(m[5])
			latest = tqdmSample{
				Percent:        pct,
				Step:           step,
				TotalSteps:     total,
				ElapsedSeconds: el,
				HasElapsed:     hasEl,
				ETASeconds:     eta,
				HasETA:         hasETA,
				StepRate:       formatStepRate(m[6]),
				Found:          true,
			}
		}
	}
	return latest
}

func parseClockSeconds(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "?") {
		return -1, false
	}
	parts := strings.Split(s, ":")
	switch len(parts) {
	case 2:
		m, err1 := strconv.Atoi(parts[0])
		sec, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil || m < 0 || sec < 0 {
			return -1, false
		}
		return m*60 + sec, true
	case 3:
		h, err1 := strconv.Atoi(parts[0])
		m, err2 := strconv.Atoi(parts[1])
		sec, err3 := strconv.Atoi(parts[2])
		if err1 != nil || err2 != nil || err3 != nil || h < 0 || m < 0 || sec < 0 {
			return -1, false
		}
		return h*3600 + m*60 + sec, true
	default:
		return -1, false
	}
}

func formatStepRate(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), " ", "")
	if s == "" || strings.Contains(s, "?") {
		return ""
	}
	if strings.HasSuffix(s, "s/it") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(s, "s/it"), 64)
		if err != nil || v <= 0 {
			return ""
		}
		if v >= 10 {
			return fmt.Sprintf("%.1fs/步", v)
		}
		return fmt.Sprintf("%.2fs/步", v)
	}
	if strings.HasSuffix(s, "it/s") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(s, "it/s"), 64)
		if err != nil || v <= 0 {
			return ""
		}
		return fmt.Sprintf("%.2f步/秒", v)
	}
	return ""
}

type logObservation struct {
	attempted   bool
	readable    bool
	newOffset   int64
	sample      tqdmSample
	musicSample musicLogSample
}

func observeTaskLog(path string, offset int64) logObservation {
	if path == "" {
		return logObservation{attempted: true, readable: false, newOffset: offset}
	}
	raw, effOffset, err := readLogTail(path, offset)
	if err != nil {
		return logObservation{attempted: true, readable: false, newOffset: offset}
	}
	return logObservation{
		attempted:   true,
		readable:    true,
		newOffset:   effOffset,
		sample:      parseLatestTqdm(raw),
		musicSample: parseLatestMusicLog(raw),
	}
}

func applyProgressLocked(t *Task, now time.Time, obs logObservation, queuePos int) {
	if t.FinishedAt == nil {
		if t.Status == StatusQueued || t.StartedAt == nil {
			t.ElapsedMS = 0
			t.ElapsedSeconds = 0
		} else {
			d := now.Sub(*t.StartedAt)
			if d < 0 {
				d = 0
			}
			t.ElapsedMS = d.Milliseconds()
			t.ElapsedSeconds = int(d.Seconds())
		}
	} else {
		if t.ElapsedMS < 0 {
			t.ElapsedMS = 0
		}
		t.ElapsedSeconds = int(t.ElapsedMS / 1000)
	}

	switch t.Status {
	case StatusQueued:
		t.Stage = StageQueued
		t.QueuePosition = queuePos
		t.Progress = 0
		t.ETASeconds = -1
		if queuePos > 0 {
			t.StageLabel = fmt.Sprintf("排队中（前方第 %d 位）", queuePos)
			t.ProgressDetail = fmt.Sprintf("前方有 %d 个任务正在处理或排队", queuePos)
		} else {
			t.StageLabel = "排队中"
			t.ProgressDetail = "正在等待调度执行"
		}

	case StatusRunning:
		t.QueuePosition = 0
		applyRunningProgressLocked(t, now, obs)

	case StatusSucceeded:
		t.Stage = StageDone
		t.StageLabel = "已完成"
		t.Progress = 100
		t.ETASeconds = 0
		t.QueuePosition = 0
		if obs.attempted && obs.readable && obs.sample.Found {
			t.TotalSteps = obs.sample.TotalSteps
			if obs.sample.StepRate != "" {
				t.StepRate = obs.sample.StepRate
			}
		}
		if t.TotalSteps > 0 {
			t.Step = t.TotalSteps
		}
		parts := []string{"已完成"}
		if t.TotalSteps > 0 {
			parts = append(parts, fmt.Sprintf("共 %d 步", t.TotalSteps))
		}
		if t.StepRate != "" {
			parts = append(parts, t.StepRate)
		}
		parts = append(parts, "总耗时 "+formatChineseDuration(t.ElapsedSeconds))
		t.ProgressDetail = strings.Join(parts, " · ")

	case StatusFailed:
		t.Stage = StageFailed
		t.StageLabel = "执行失败"
		t.ETASeconds = -1
		t.QueuePosition = 0
		t.ProgressDetail = "执行失败 · 已耗时 " + formatChineseDuration(t.ElapsedSeconds)

	case StatusCanceled:
		t.Stage = StageCancelled
		t.StageLabel = "已取消"
		t.ETASeconds = -1
		t.QueuePosition = 0
		t.ProgressDetail = "任务已取消 · 已耗时 " + formatChineseDuration(t.ElapsedSeconds)
	}
}

func applyRunningProgressLocked(t *Task, now time.Time, obs logObservation) {
	if t.customStage != "" {
		t.Stage = t.customStage
		t.StageLabel = t.customLabel
		t.Progress = t.customProgress
		if t.customETASec >= 0 {
			since := 0
			if !t.customStageAt.IsZero() {
				if d := int(now.Sub(t.customStageAt).Seconds()); d > 0 {
					since = d
				}
			}
			rem := t.customETASec - since
			if rem < 0 {
				rem = 0
			}
			t.ETASeconds = rem
		} else {
			t.ETASeconds = -1
		}
		if t.customDetail != "" {
			t.ProgressDetail = t.customDetail
		} else {
			t.ProgressDetail = t.customLabel + " · 已耗时 " + formatChineseDuration(t.ElapsedSeconds)
		}
		return
	}
	if obs.attempted && obs.readable && obs.newOffset != t.logOffset {
		t.logOffset = obs.newOffset
	}
	if t.Kind == "music" {
		applyMusicRunningProgressLocked(t, now, obs)
		return
	}
	if !obs.attempted || !obs.readable || !obs.sample.Found {
		if t.Kind == "z_image" {
			applyZImageSmoothProgressLocked(t, now)
			return
		}
		t.Stage = StageEncoding
		t.Progress = 5
		t.ETASeconds = -1
		if obs.attempted && !obs.readable {
			t.StageLabel = "推理计算中"
			t.ProgressDetail = "推理计算中 · 已耗时 " + formatChineseDuration(t.ElapsedSeconds)
		} else {
			t.StageLabel = "提示词编码与权重准备中"
			t.ProgressDetail = "提示词编码与权重准备中 · 已耗时 " + formatChineseDuration(t.ElapsedSeconds)
		}
		return
	}

	s := obs.sample
	t.Step = s.Step
	t.TotalSteps = s.TotalSteps
	if s.StepRate != "" {
		t.StepRate = s.StepRate
	}
	stepKey := fmt.Sprintf("%d/%d", s.Step, s.TotalSteps)
	stepChanged := stepKey != t.lastStepKey
	if stepChanged {
		t.lastStepKey = stepKey
		t.lastStepAt = now
		t.lastRawETA = s.ETASeconds
		t.lastHasETA = s.HasETA
	}
	if t.Kind == "video" || t.Kind == "recast" {
		applyVideoRunningProgressLocked(t, now, s, stepChanged)
		return
	}

	if s.Step >= s.TotalSteps {
		t.Stage = StageDecoding
		t.StageLabel = "VAE 解码与文件封装中"
		t.Progress = 95
		t.ETASeconds = -1
		parts := []string{fmt.Sprintf("第 %d / %d 步已完成", s.TotalSteps, s.TotalSteps)}
		if t.StepRate != "" {
			parts = append(parts, t.StepRate)
		}
		parts = append(parts, "正在解码与文件封装")
		t.ProgressDetail = strings.Join(parts, " · ")
		return
	}

	t.Stage = StageDiffusing
	t.StageLabel = "扩散去噪推理中"
	if s.Step == 0 {
		t.Progress = 8
		t.ETASeconds = -1
		t.ProgressDetail = fmt.Sprintf("第 0 / %d 步 · 正在计算首步耗时…", s.TotalSteps)
		return
	}

	p := 8 + (s.Step*84)/s.TotalSteps
	if p < 9 {
		p = 9
	} else if p > 94 {
		p = 94
	}
	t.Progress = p

	if t.lastHasETA && t.lastRawETA >= 0 {
		since := int(now.Sub(t.lastStepAt).Seconds())
		if since < 0 {
			since = 0
		}
		eta := t.lastRawETA - since
		if eta < 0 {
			eta = 0
		}
		t.ETASeconds = eta
	} else {
		t.ETASeconds = -1
	}

	parts := []string{fmt.Sprintf("第 %d / %d 步", t.Step, t.TotalSteps)}
	if t.StepRate != "" {
		parts = append(parts, t.StepRate)
	}
	if t.ETASeconds > 0 {
		parts = append(parts, "预计剩余 "+formatChineseDuration(t.ETASeconds))
	} else if t.ETASeconds == 0 {
		parts = append(parts, "即将完成当前步")
	}
	t.ProgressDetail = strings.Join(parts, " · ")
}

func estimateVideoDecodeTailSec(t *Task) int {
	dur := 5.0
	if t.Params != nil {
		switch v := t.Params["duration"].(type) {
		case float64:
			if v > 0 {
				dur = v
			}
		case int:
			if v > 0 {
				dur = float64(v)
			}
		case string:
			if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && parsed > 0 {
				dur = parsed
			}
		}
	}
	tail := int(math.Round(3.0 + dur*2.6))
	if tail < 12 {
		return 12
	}
	if tail > 45 {
		return 45
	}
	return tail
}

func applyVideoRunningProgressLocked(t *Task, now time.Time, s tqdmSample, stepChanged bool) {
	if t.diffuseStartedAt.IsZero() {
		t.diffuseStartedAt = now
	}
	denoiseElapsed := int(now.Sub(t.diffuseStartedAt).Seconds())
	if s.HasElapsed {
		denoiseElapsed = s.ElapsedSeconds
	}
	if denoiseElapsed < 0 {
		denoiseElapsed = 0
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
		t.prevStep = s.Step
		t.prevStepElapsed = denoiseElapsed
	}

	currentDisplayed := 0
	if t.etaAnchorSet {
		sinceAnchor := int(now.Sub(t.etaAnchorAt).Seconds())
		if sinceAnchor < 0 {
			sinceAnchor = 0
		}
		currentDisplayed = t.etaAnchor - sinceAnchor
		if currentDisplayed < 0 {
			currentDisplayed = 0
		}
	}

	tailSec := estimateVideoDecodeTailSec(t)
	if s.Step >= s.TotalSteps {
		t.Stage = StageDecoding
		t.StageLabel = "VAE 解码与音视频封装中"
		if t.decodingStartedAt.IsZero() {
			t.decodingStartedAt = now
			decInit := tailSec
			if t.etaAnchorSet && currentDisplayed > 0 && currentDisplayed < decInit {
				decInit = currentDisplayed
			}
			t.etaAnchor = decInit
			t.etaAnchorAt = now
			t.etaAnchorSet = true
		}
		decElapsed := int(now.Sub(t.decodingStartedAt).Seconds())
		if decElapsed < 0 {
			decElapsed = 0
		}
		rem := t.etaAnchor - int(now.Sub(t.etaAnchorAt).Seconds())
		if rem < 0 {
			rem = 0
		}
		t.ETASeconds = rem
		pct := 88 + (decElapsed*10)/tailSec
		if pct > 98 {
			pct = 98
		}
		t.Progress = pct
		if s.Step >= 2 && denoiseElapsed > 0 && t.heavyStepSec > (float64(denoiseElapsed)/float64(s.Step))*1.5 {
			t.StepRate = fmt.Sprintf("%.1fs/步", float64(denoiseElapsed)/float64(s.Step))
		}
		parts := []string{fmt.Sprintf("第 %d / %d 步已完成", s.TotalSteps, s.TotalSteps)}
		if t.StepRate != "" {
			parts = append(parts, t.StepRate)
		}
		if rem > 0 {
			parts = append(parts, "预计剩余 "+formatChineseDuration(rem))
		} else {
			parts = append(parts, "即将完成")
		}
		t.ProgressDetail = strings.Join(parts, " · ")
		return
	}

	t.Stage = StageDiffusing
	t.StageLabel = "扩散去噪推理中"
	if s.Step == 0 {
		t.Progress = 8
		t.ETASeconds = -1
		t.ProgressDetail = fmt.Sprintf("第 0 / %d 步 · 正在计算首步耗时…", s.TotalSteps)
		return
	}

	p := 8 + (s.Step*80)/s.TotalSteps
	if p < 9 {
		p = 9
	} else if p > 88 {
		p = 88
	}
	t.Progress = p

	avgSec := float64(denoiseElapsed) / float64(s.Step)
	isPulsed := s.TotalSteps >= 8 && avgSec > 0 && t.heavyStepSec > avgSec*1.5
	if isPulsed && s.Step >= 2 {
		t.StepRate = fmt.Sprintf("%.1fs/步", avgSec)
	}

	if stepChanged {
		remaining := s.TotalSteps - s.Step
		if avgSec <= 0 && s.HasETA && s.ETASeconds > 0 && remaining > 0 {
			avgSec = float64(s.ETASeconds) / float64(remaining)
		}
		var estDenoise float64
		if s.Step == 1 && s.TotalSteps >= 8 {
			estDenoise = avgSec * float64(remaining) * 0.55
		} else {
			estDenoise = avgSec * float64(remaining)
			if isPulsed {
				estDenoise += 0.5 * t.heavyStepSec
				if remaining <= 4 {
					minHeavyLeft := (remaining + 1) / 2
					if minHeavyLeft < 1 {
						minHeavyLeft = 1
					}
					minRem := float64(minHeavyLeft) * t.heavyStepSec * 0.90
					if minRem > estDenoise {
						estDenoise = minRem
					}
				}
			}
		}
		candidateETA := int(math.Round(estDenoise)) + tailSec
		if !t.etaAnchorSet {
			t.etaAnchor = candidateETA
			t.etaAnchorAt = now
			t.etaAnchorSet = true
		} else if candidateETA >= currentDisplayed {
			t.etaAnchor = currentDisplayed
			t.etaAnchorAt = now
		} else {
			damp := 0.5
			if isPulsed {
				damp = 0.25
			}
			drop := int(math.Round(float64(currentDisplayed-candidateETA) * damp))
			nextETA := currentDisplayed - drop
			if nextETA < candidateETA {
				nextETA = candidateETA
			}
			t.etaAnchor = nextETA
			t.etaAnchorAt = now
		}
	}

	eta := -1
	if t.etaAnchorSet {
		since := int(now.Sub(t.etaAnchorAt).Seconds())
		if since < 0 {
			since = 0
		}
		eta = t.etaAnchor - since
		if eta < 0 {
			eta = 0
		}
	}
	t.ETASeconds = eta

	parts := []string{fmt.Sprintf("第 %d / %d 步", t.Step, t.TotalSteps)}
	if t.StepRate != "" {
		parts = append(parts, t.StepRate)
	}
	if eta > 0 {
		parts = append(parts, "预计剩余 "+formatChineseDuration(eta))
	} else if eta == 0 {
		parts = append(parts, "当前步深度计算中")
	}
	t.ProgressDetail = strings.Join(parts, " · ")
}

func applyZImageSmoothProgressLocked(t *Task, now time.Time) {
	estSec := 4.5
	steps := 9
	if t.Params != nil {
		switch v := t.Params["num_inference_steps"].(type) {
		case int:
			if v > 0 {
				steps = v
			}
		case float64:
			if v > 0 {
				steps = int(v)
			}
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
				steps = n
			}
		}
	}
	if steps > 9 {
		estSec = float64(steps) * 0.48
	}
	ref := t.CreatedAt
	if t.StartedAt != nil {
		ref = *t.StartedAt
	}
	runSec := now.Sub(ref).Seconds()
	if runSec < 0 {
		runSec = 0
	}
	pct := 12 + int((runSec/estSec)*78)
	if pct < 12 {
		pct = 12
	} else if pct > 92 {
		pct = 92
	}
	rem := int(estSec - runSec + 0.5)
	if rem < 0 {
		rem = 0
	}
	t.Stage = StageDiffusing
	t.StageLabel = fmt.Sprintf("Z-Image-Turbo 极速扩散渲染中（预计 ~%.0f 秒）", estSec)
	t.Progress = pct
	t.TotalSteps = steps
	t.ETASeconds = rem
	t.ProgressDetail = fmt.Sprintf("Z-Image-Turbo 极速扩散渲染中（%d 步） · 已耗时 %.1f 秒", steps, runSec)
}

func formatChineseDuration(sec int) string {
	if sec < 0 {
		sec = 0
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	if h > 0 {
		return fmt.Sprintf("%d小时%d分%d秒", h, m, s)
	}
	if m > 0 {
		return fmt.Sprintf("%d分%d秒", m, s)
	}
	return fmt.Sprintf("%d秒", s)
}
