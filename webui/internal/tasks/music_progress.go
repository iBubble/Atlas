package tasks

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	musicLogStartRe  = regexp.MustCompile(`^\[(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}),\d+\]\s+\[INFO\]\s+\[([^\]]+)\]\s+开始音乐生成\b(.*)$`)
	musicLogWaitRe   = regexp.MustCompile(`^\[(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}),\d+\]\s+\[INFO\]\s+\[([^\]]+)\]\s+检测到 NPU 7 正在执行 MiniMax-H3 视频任务`)
	musicLogTokRe    = regexp.MustCompile(`^\[(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}),\d+\]\s+\[INFO\]\s+\[([^\]]+)\]\s+阶段=(\w+)\s+已生成\s+(\d+)\s+tokens`)
	musicLogSt1Re    = regexp.MustCompile(`^\[(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}),\d+\]\s+\[INFO\]\s+\[([^\]]+)\]\s+Stage1 ABC 完成 \((\d+) tokens\),\s*开始 Stage2 Semantic`)
	musicLogSt2Re    = regexp.MustCompile(`^\[(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}),\d+\]\s+\[INFO\]\s+\[([^\]]+)\]\s+Stage2 Semantic 完成 \((\d+) tokens\),\s*开始 Stage3 NAR`)
	musicLogSt3Re    = regexp.MustCompile(`^\[(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}),\d+\]\s+\[INFO\]\s+\[([^\]]+)\]\s+Stage3 NAR 完成 .*, 开始 Stage4 VAE 解码`)
	musicLogDoneRe   = regexp.MustCompile(`^\[(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}),\d+\]\s+\[INFO\]\s+\[([^\]]+)\]\s+音乐生成完成\b`)
)

type musicLogSample struct {
	Found         bool
	ReqID         string
	Stage         string // abc | semantic | nar | vae | done
	ABCTokens     int
	ABCStart      time.Time
	ABCLast       time.Time
	SemanticToks  int
	SemanticStart time.Time
	SemanticLast  time.Time
	StageStart    time.Time
}

func parseMusicLogTimestamp(raw string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(raw), time.Local)
	if err != nil {
		return time.Time{}
	}
	return t
}

func parseLatestMusicLog(raw []byte) musicLogSample {
	if len(raw) == 0 {
		return musicLogSample{}
	}
	var cur musicLogSample
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		if m := musicLogWaitRe.FindStringSubmatch(ln); m != nil {
			ts := parseMusicLogTimestamp(m[1])
			cur = musicLogSample{
				Found:      true,
				ReqID:      m[2],
				Stage:      "waiting_npu",
				StageStart: ts,
			}
			continue
		}
		if m := musicLogStartRe.FindStringSubmatch(ln); m != nil {
			ts := parseMusicLogTimestamp(m[1])
			cur = musicLogSample{
				Found:      true,
				ReqID:      m[2],
				Stage:      "abc",
				ABCStart:   ts,
				StageStart: ts,
			}
			if strings.Contains(m[3], "has_abc=True") || strings.Contains(m[3], "cot=off") {
				cur.Stage = "semantic"
				cur.SemanticStart = ts
			}
			continue
		}
		if m := musicLogTokRe.FindStringSubmatch(ln); m != nil {
			ts := parseMusicLogTimestamp(m[1])
			phase := strings.ToLower(m[3])
			cnt, _ := strconv.Atoi(m[4])
			if !cur.Found || (cur.ReqID != "" && cur.ReqID != m[2]) {
				cur = musicLogSample{Found: true, ReqID: m[2], Stage: phase, StageStart: ts}
			}
			switch phase {
			case "abc":
				cur.Stage = "abc"
				if cur.ABCStart.IsZero() {
					cur.ABCStart = ts
				}
				cur.ABCTokens = cnt
				cur.ABCLast = ts
			case "semantic":
				cur.Stage = "semantic"
				if cur.SemanticStart.IsZero() {
					cur.SemanticStart = ts
				}
				cur.SemanticToks = cnt
				cur.SemanticLast = ts
			}
			continue
		}
		if m := musicLogSt1Re.FindStringSubmatch(ln); m != nil {
			ts := parseMusicLogTimestamp(m[1])
			cnt, _ := strconv.Atoi(m[3])
			if !cur.Found || cur.ReqID != m[2] {
				cur = musicLogSample{Found: true, ReqID: m[2]}
			}
			cur.ABCTokens = cnt
			cur.Stage = "semantic"
			cur.SemanticStart = ts
			cur.StageStart = ts
			continue
		}
		if m := musicLogSt2Re.FindStringSubmatch(ln); m != nil {
			ts := parseMusicLogTimestamp(m[1])
			cnt, _ := strconv.Atoi(m[3])
			if !cur.Found || cur.ReqID != m[2] {
				cur = musicLogSample{Found: true, ReqID: m[2]}
			}
			cur.SemanticToks = cnt
			cur.Stage = "nar"
			cur.StageStart = ts
			continue
		}
		if m := musicLogSt3Re.FindStringSubmatch(ln); m != nil {
			ts := parseMusicLogTimestamp(m[1])
			if !cur.Found || cur.ReqID != m[2] {
				cur = musicLogSample{Found: true, ReqID: m[2]}
			}
			cur.Stage = "vae"
			cur.StageStart = ts
			continue
		}
		if m := musicLogDoneRe.FindStringSubmatch(ln); m != nil {
			ts := parseMusicLogTimestamp(m[1])
			if !cur.Found || cur.ReqID != m[2] {
				cur = musicLogSample{Found: true, ReqID: m[2]}
			}
			cur.Stage = "done"
			cur.StageStart = ts
		}
	}
	return cur
}

func estimateMusicParams(t *Task) (abcEstSec int, semTarget int, explicitMax bool, semRate float64, tailSec int) {
	abcEstSec = 85
	semTarget = 3000
	semRate = 5.9
	tailSec = 25
	if t == nil || t.Params == nil {
		return
	}
	cot, _ := t.Params["cot"].(string)
	hasABC, _ := t.Params["has_abc"].(bool)
	if hasABC || strings.EqualFold(strings.TrimSpace(cot), "off") {
		abcEstSec = 0
	} else if strings.EqualFold(strings.TrimSpace(cot), "melody") {
		abcEstSec = 50
	}

	if maxTok := parseIntParam(t.Params["max_new_tokens"]); maxTok > 0 {
		if maxTok < 64 {
			maxTok = 64
		} else if maxTok > 8800 {
			maxTok = 8800
		}
		return abcEstSec, maxTok, true, semRate, tailSec
	}

	lyrics, _ := t.Params["lyrics"].(string)
	if units := countLyricUnits(lyrics); units > 0 {
		estAudioSec := 45.0 + float64(units)*0.65
		if estAudioSec < 75.0 {
			estAudioSec = 75.0
		} else if estAudioSec > 210.0 {
			estAudioSec = 210.0
		}
		semTarget = int(math.Round(estAudioSec * 25.0))
	}
	return
}

func estimateMusicTotalSec(t *Task) int {
	abcSec, semTarget, _, semRate, tailSec := estimateMusicParams(t)
	return abcSec + int(math.Round(float64(semTarget)/semRate)) + tailSec
}

func countLyricUnits(lyrics string) int {
	units := 0
	for _, line := range strings.Split(strings.ReplaceAll(lyrics, "\r\n", "\n"), "\n") {
		ln := strings.TrimSpace(line)
		if ln == "" || (strings.HasPrefix(ln, "[") && strings.HasSuffix(ln, "]")) {
			continue
		}
		asciiWords := false
		for _, r := range ln {
			if r > 127 {
				units++
				asciiWords = false
			} else if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
				if !asciiWords {
					units += 2
					asciiWords = true
				}
			} else {
				asciiWords = false
			}
		}
	}
	return units
}

func parseIntParam(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	}
	return 0
}

func updateMusicETAAnchor(t *Task, now time.Time, candidate int, hasProgress bool) int {
	if candidate < 0 {
		candidate = 0
	}
	curDisp := -1
	if t.etaAnchorSet {
		since := int(now.Sub(t.etaAnchorAt).Seconds())
		if since < 0 {
			since = 0
		}
		curDisp = t.etaAnchor - since
		if curDisp < 0 {
			curDisp = 0
		}
	}
	if !t.etaAnchorSet {
		t.etaAnchor = candidate
		t.etaAnchorAt = now
		t.etaAnchorSet = true
		return candidate
	}
	if hasProgress {
		if candidate > curDisp+30 {
			// 目标扩展或阶段切换重估时温和上调，避免卡在 0
			t.etaAnchor = curDisp + int(math.Round(float64(candidate-curDisp)*0.5))
			t.etaAnchorAt = now
		} else if candidate < curDisp {
			drop := int(math.Round(float64(curDisp-candidate) * 0.6))
			next := curDisp - drop
			if next < candidate {
				next = candidate
			}
			t.etaAnchor = next
			t.etaAnchorAt = now
		}
	}
	since := int(now.Sub(t.etaAnchorAt).Seconds())
	if since < 0 {
		since = 0
	}
	rem := t.etaAnchor - since
	if rem < 0 {
		rem = 0
	}
	return rem
}

func applyMusicRunningProgressLocked(t *Task, now time.Time, obs logObservation) {
	ref := t.CreatedAt
	if t.StartedAt != nil {
		ref = *t.StartedAt
	}
	runSec := int(now.Sub(ref).Seconds())
	if runSec < 0 {
		runSec = 0
	}

	abcEstSec, semTarget, explicitMax, semRate, tailSec := estimateMusicParams(t)
	ms := obs.musicSample
	if !obs.attempted || !obs.readable || !ms.Found {
		totalEst := estimateMusicTotalSec(t)
		rem := totalEst - runSec
		if rem < 0 {
			rem = 0
		}
		rem = updateMusicETAAnchor(t, now, rem, false)
		pct := 10 + (runSec*80)/max(1, totalEst)
		if pct < 10 {
			pct = 10
		} else if pct > 92 {
			pct = 92
		}
		t.Stage = StageDiffusing
		t.StageLabel = "YuE2-3B 音乐编曲与 48kHz 音频合成中"
		t.Progress = pct
		t.ETASeconds = rem
		if rem > 0 {
			t.ProgressDetail = fmt.Sprintf("YuE2-3B 音乐创作推理中 · 已耗时 %s · 预计剩余 %s", formatChineseDuration(runSec), formatChineseDuration(rem))
		} else {
			t.ProgressDetail = "YuE2-3B 音乐创作收尾中 · 已耗时 " + formatChineseDuration(runSec)
		}
		return
	}

	stepKey := fmt.Sprintf("music:%s:%d:%d", ms.Stage, ms.ABCTokens, ms.SemanticToks)
	progressed := stepKey != t.lastStepKey
	if progressed {
		if !strings.HasPrefix(t.lastStepKey, "music:"+ms.Stage+":") {
			t.decodingStartedAt = now
		}
		t.lastStepKey = stepKey
		t.lastStepAt = now
	}
	stageElapsed := 0
	if !t.decodingStartedAt.IsZero() {
		if d := int(now.Sub(t.decodingStartedAt).Seconds()); d > 0 {
			stageElapsed = d
		}
	}

	switch ms.Stage {
	case "waiting_npu":
		totalEst := estimateMusicTotalSec(t)
		t.Stage = StageEncoding
		t.StageLabel = "等待 NPU 7 视频任务完成（完成后全速启动）"
		t.Progress = 6
		t.ETASeconds = totalEst
		t.ProgressDetail = "检测到 MiniMax-H3 视频任务正在占用 NPU 6–7，完成后将立即启动全速音乐推理…"

	case "abc":
		abcRate := 11.4
		if ms.ABCTokens >= 250 && !ms.ABCStart.IsZero() && ms.ABCLast.After(ms.ABCStart) {
			if dt := ms.ABCLast.Sub(ms.ABCStart).Seconds(); dt > 1 {
				abcRate = clampFloat(float64(ms.ABCTokens)/dt, 6.0, 22.0)
				t.StepRate = fmt.Sprintf("%.1f tok/s", abcRate)
			}
		}
		abcTotalTok := 920
		if abcEstSec <= 55 {
			abcTotalTok = 550
		}
		if ms.ABCTokens >= int(float64(abcTotalTok)*0.88) {
			abcTotalTok = ms.ABCTokens + 160
		}
		abcRem := int(math.Round(float64(max(0, abcTotalTok-ms.ABCTokens)) / abcRate))
		candETA := abcRem + int(math.Round(float64(semTarget)/semRate)) + tailSec
		rem := updateMusicETAAnchor(t, now, candETA, progressed)

		pct := 8 + (ms.ABCTokens*12)/max(1, abcTotalTok)
		if pct > 20 {
			pct = 20
		}
		t.Stage = StageDiffusing
		t.StageLabel = fmt.Sprintf("Stage 1 · ABC 乐谱规划中（已生成 %d tokens）", ms.ABCTokens)
		t.Progress = pct
		t.Step = ms.ABCTokens
		t.TotalSteps = abcTotalTok
		t.ETASeconds = rem
		stageRem := min(abcRem, rem)
		if stageRem > 0 {
			t.ProgressDetail = fmt.Sprintf("Stage 1 乐谱规划 · 已用 %s · 本阶段约剩 %s", formatChineseDuration(runSec), formatChineseDuration(stageRem))
		} else {
			t.ProgressDetail = fmt.Sprintf("Stage 1 乐谱规划 · 已用 %s · 即将进入 Stage 2", formatChineseDuration(runSec))
		}

	case "semantic":
		if ms.SemanticToks >= 250 && !ms.SemanticStart.IsZero() && ms.SemanticLast.After(ms.SemanticStart) {
			if dt := ms.SemanticLast.Sub(ms.SemanticStart).Seconds(); dt > 1 {
				semRate = clampFloat(float64(ms.SemanticToks)/dt, 3.0, 15.0)
				t.StepRate = fmt.Sprintf("%.1f tok/s", semRate)
			}
		}
		effTarget := semTarget
		if !explicitMax && ms.SemanticToks >= int(float64(effTarget)*0.88) {
			effTarget = min(8800, ms.SemanticToks+600)
		}
		semRem := int(math.Round(float64(max(0, effTarget-ms.SemanticToks)) / semRate))
		candETA := semRem + tailSec
		rem := updateMusicETAAnchor(t, now, candETA, progressed)

		pct := 20 + (ms.SemanticToks*68)/max(1, effTarget)
		if pct < 20 {
			pct = 20
		} else if pct > 88 {
			pct = 88
		}
		t.Stage = StageDiffusing
		t.StageLabel = fmt.Sprintf("Stage 2 · 声学编曲合成中（%d / ~%d tokens）", ms.SemanticToks, effTarget)
		t.Progress = pct
		t.Step = ms.SemanticToks
		t.TotalSteps = effTarget
		t.ETASeconds = rem
		stageRem := max(0, rem-tailSec)
		if rem <= tailSec && semRem > 0 {
			stageRem = rem
		}
		stageRem = min(semRem, stageRem)
		if stageRem > 0 {
			t.ProgressDetail = fmt.Sprintf("Stage 2 声学合成 %d/%d tokens · 本阶段约剩 %s", ms.SemanticToks, effTarget, formatChineseDuration(stageRem))
		} else {
			t.ProgressDetail = fmt.Sprintf("Stage 2 声学合成 %d tokens · 即将进入 Stage 3", ms.SemanticToks)
		}

	case "nar":
		candETA := max(0, 17-stageElapsed) + 8
		rem := updateMusicETAAnchor(t, now, candETA, progressed)
		pct := 88 + min(6, (stageElapsed*6)/17)
		t.Stage = StageDecoding
		t.StageLabel = "Stage 3 · NAR 流匹配声学渲染中"
		t.Progress = pct
		t.ETASeconds = rem
		stageRem := min(max(0, 17-stageElapsed), rem)
		if stageRem > 0 {
			t.ProgressDetail = fmt.Sprintf("Stage 3 声学流匹配渲染 · 本阶段约剩 %s", formatChineseDuration(stageRem))
		} else {
			t.ProgressDetail = "Stage 3 声学流匹配渲染 · 即将进入 Stage 4"
		}

	default:
		candETA := max(0, 8-stageElapsed)
		rem := updateMusicETAAnchor(t, now, candETA, progressed)
		pct := 94 + min(5, (stageElapsed*5)/8)
		t.Stage = StageDecoding
		t.StageLabel = "Stage 4 · 48kHz 立体声 VAE 解码封装中"
		t.Progress = pct
		t.ETASeconds = rem
		if rem > 0 {
			t.ProgressDetail = fmt.Sprintf("Stage 4 音频解码封装 · 本阶段约剩 %s", formatChineseDuration(rem))
		} else {
			t.ProgressDetail = "Stage 4 音频解码封装 · 即将完成"
		}
	}
}

func applyMusicQueueETAsLocked(allTasks map[string]*Task) {
	var runningMusic *Task
	var runningOtherNPU67 *Task
	queued := make([]*Task, 0, 4)
	for _, t := range allTasks {
		if t.Kind == "music" {
			if t.Status == StatusRunning {
				runningMusic = t
			} else if t.Status == StatusQueued {
				queued = append(queued, t)
			}
			continue
		}
		if (t.Kind == "video" || t.Kind == "recast" || t.Kind == "mtv") && t.Status == StatusRunning {
			runningOtherNPU67 = t
		}
	}
	if len(queued) == 0 {
		return
	}
	sort.Slice(queued, func(i, j int) bool {
		if !queued[i].CreatedAt.Equal(queued[j].CreatedAt) {
			return queued[i].CreatedAt.Before(queued[j].CreatedAt)
		}
		return queued[i].ID < queued[j].ID
	})

	aheadRem := 0
	blockedByVideo := false
	if runningMusic != nil {
		if runningMusic.ETASeconds >= 0 {
			aheadRem = runningMusic.ETASeconds
		} else {
			aheadRem = max(15, estimateMusicTotalSec(runningMusic)-runningMusic.ElapsedSeconds)
		}
	} else if runningOtherNPU67 != nil {
		blockedByVideo = true
		if runningOtherNPU67.ETASeconds >= 0 {
			aheadRem = runningOtherNPU67.ETASeconds
		} else {
			aheadRem = 120
		}
	}
	for idx, q := range queued {
		waitSec := aheadRem
		ownSec := estimateMusicTotalSec(q)
		q.ETASeconds = waitSec + ownSec
		if idx == 0 && blockedByVideo {
			q.ProgressDetail = fmt.Sprintf("前方有音视频任务占用 NPU 6–7（约剩 %s），完成后自动开始",
				formatChineseDuration(max(5, waitSec)))
		} else if q.QueuePosition > 0 && waitSec > 0 {
			q.ProgressDetail = fmt.Sprintf("前方第 %d 位 · 预计约 %s 后开始 · 总剩余约 %s",
				q.QueuePosition, formatChineseDuration(waitSec), formatChineseDuration(q.ETASeconds))
		} else {
			q.ProgressDetail = fmt.Sprintf("预计总剩余约 %s", formatChineseDuration(q.ETASeconds))
		}
		aheadRem += ownSec
	}
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
