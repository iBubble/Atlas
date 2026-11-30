package tasks

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const (
	stageQueued    = "queued"
	stageEncoding  = "encoding"
	stageDiffusing = "diffusing"
	stageDecoding  = "decoding"
	stageDone      = "done"
	stageFailed    = "failed"
	stageCancelled = "cancelled"
	maxLogTail     = 64 * 1024
)

var (
	ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
	tqdmRe       = regexp.MustCompile(`(\d{1,3})%\|[^|\r\n]*\|\s*(\d+)/(\d+)\s*\[([0-9:]+)<([0-9:?]+),\s*([0-9.?]+\s*(?:s/it|it/s))`)
)

type tqdmSample struct {
	Percent, Step, TotalSteps  int
	ElapsedSeconds, ETASeconds int
	HasElapsed, HasETA, Found  bool
	StepRate                   string
}

type logObservation struct {
	attempted, readable bool
	newOffset           int64
	sample              tqdmSample
}

func resolveExpectedTqdmTotal(kind string, params map[string]any) int {
	steps := paramInt(params, "steps")
	if steps <= 0 {
		steps = paramInt(params, "num_inference_steps")
	}
	switch kind {
	case "video":
		if steps > 1 {
			return steps - 1
		}
	case "qwen_edit":
		if steps > 0 {
			return steps
		}
	}
	return 0
}

func observeTaskLog(path string, offset int64, expectedTotal int) logObservation {
	if path == "" {
		return logObservation{attempted: true, newOffset: offset}
	}
	f, err := os.Open(path)
	if err != nil {
		return logObservation{attempted: true, newOffset: offset}
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return logObservation{attempted: true, newOffset: offset}
	}
	size, eff := fi.Size(), offset
	if size < eff {
		eff = 0
	}
	if size <= eff {
		return logObservation{attempted: true, readable: true, newOffset: size}
	}
	start := eff
	if size-start > maxLogTail {
		start = size - maxLogTail
	}
	buf := make([]byte, size-start)
	n, err := f.ReadAt(buf, start)
	if err != nil && err != io.EOF {
		return logObservation{attempted: true, newOffset: eff}
	}
	return logObservation{
		attempted: true,
		readable:  true,
		newOffset: size,
		sample:    parseLatestTqdm(buf[:n], expectedTotal),
	}
}

func parseLatestTqdm(raw []byte, expectedTotal int) tqdmSample {
	if len(raw) == 0 {
		return tqdmSample{ETASeconds: -1}
	}
	cleaned := ansiEscapeRe.ReplaceAllString(string(raw), "")
	parts := strings.FieldsFunc(cleaned, func(r rune) bool { return r == '\r' || r == '\n' })
	latest := tqdmSample{ETASeconds: -1}
	for _, seg := range parts {
		for _, m := range tqdmRe.FindAllStringSubmatch(seg, -1) {
			pct, err1 := strconv.Atoi(m[1])
			step, err2 := strconv.Atoi(m[2])
			total, err3 := strconv.Atoi(m[3])
			if err1 != nil || err2 != nil || err3 != nil || total <= 0 {
				continue
			}
			if expectedTotal > 0 && total != expectedTotal {
				continue
			}
			el, hasEl := parseClockSeconds(m[4])
			eta, hasETA := parseClockSeconds(m[5])
			latest = tqdmSample{
				Percent: pct, Step: step, TotalSteps: total,
				ElapsedSeconds: el, HasElapsed: hasEl,
				ETASeconds: eta, HasETA: hasETA,
				StepRate: formatStepRate(m[6]), Found: true,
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
		m, e1 := strconv.Atoi(parts[0])
		sec, e2 := strconv.Atoi(parts[1])
		if e1 != nil || e2 != nil || m < 0 || sec < 0 {
			return -1, false
		}
		return m*60 + sec, true
	case 3:
		h, e1 := strconv.Atoi(parts[0])
		m, e2 := strconv.Atoi(parts[1])
		sec, e3 := strconv.Atoi(parts[2])
		if e1 != nil || e2 != nil || e3 != nil || h < 0 || m < 0 || sec < 0 {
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
		if v, err := strconv.ParseFloat(strings.TrimSuffix(s, "s/it"), 64); err == nil && v > 0 {
			return fmt.Sprintf("%.2fs/步", v)
		}
	}
	if strings.HasSuffix(s, "it/s") {
		if v, err := strconv.ParseFloat(strings.TrimSuffix(s, "it/s"), 64); err == nil && v > 0 {
			return fmt.Sprintf("%.2f步/秒", v)
		}
	}
	return ""
}
