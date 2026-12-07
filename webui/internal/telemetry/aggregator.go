package telemetry

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"srvor-webui/internal/npu5"
	"srvor-webui/internal/tasks"
)

func buildHardwareView(ht npu5.HostTelemetry) HardwareView {
	hw := HardwareView{
		Available: ht.Available,
		Error:     ht.Error,
		Cards:     []CardView{},
		CPU:       ht.CPU,
		Memory:    ht.Memory,
	}
	if !ht.Available || len(ht.NPUs) == 0 {
		return hw
	}
	sorted := make([]npu5.NPUCardInfo, len(ht.NPUs))
	copy(sorted, ht.NPUs)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })

	var srvorCards, prodCards []npu5.NPUCardInfo
	for _, c := range sorted {
		if c.ID >= 4 && c.ID <= 7 {
			srvorCards = append(srvorCards, c)
			hbmPct := 0.0
			if c.HBMTotalMB > 0 {
				hbmPct = round1(clamp100(float64(c.HBMUsedMB) * 100.0 / float64(c.HBMTotalMB)))
			}
			hw.Cards = append(hw.Cards, CardView{
				ID: c.ID, Role: srvorCardRole(c.ID, ht.NPU5Mode), Name: c.Name, BusID: c.BusID,
				Health: c.Health, PowerW: c.PowerW, TempC: c.TempC, AICorePct: c.AICorePct,
				HBMUsedMB: c.HBMUsedMB, HBMTotalMB: c.HBMTotalMB, HBMPct: hbmPct,
				ProcessCount: c.ProcessCount,
			})
		} else if c.ID >= 0 && c.ID <= 3 {
			prodCards = append(prodCards, c)
		}
	}
	hw.Srvor = summarizeCards(srvorCards)
	hw.ProdRef = summarizeCards(prodCards)
	hw.HostAll = summarizeCards(sorted)
	return hw
}

func srvorCardRole(id int, npu5Mode string) string {
	switch id {
	case 4:
		return "Qwen3.8-27B"
	case 5:
		switch npu5Mode {
		case "switching":
			return "模式热切中"
		case npu5.ModeH3Image4K:
			return "MiniMax-H3-Image 4K"
		default:
			return "Z-Image / Qwen-Edit"
		}
	case 6:
		return "MiniMax-H3 (2P-0)"
	case 7:
		return "MiniMax-H3 (2P-1)+YuE2"
	default:
		return fmt.Sprintf("NPU %d", id)
	}
}

func summarizeCards(cards []npu5.NPUCardInfo) PowerTempSummary {
	sum := PowerTempSummary{CardCount: len(cards)}
	if len(cards) == 0 {
		return sum
	}
	var tempSum, aiSum float64
	var tempCnt, aiCnt int
	for _, c := range cards {
		if c.PowerW != nil {
			sum.PowerW += *c.PowerW
		}
		if c.TempC != nil {
			t := *c.TempC
			tempSum += t
			if tempCnt == 0 || t > sum.TempMaxC {
				sum.TempMaxC = t
			}
			tempCnt++
		}
		if c.AICorePct != nil {
			a := *c.AICorePct
			aiSum += a
			if aiCnt == 0 || a > sum.AICoreMaxPct {
				sum.AICoreMaxPct = a
			}
			aiCnt++
		}
		sum.HBMUsedMB += c.HBMUsedMB
		sum.HBMTotalMB += c.HBMTotalMB
	}
	sum.PowerW = round1(sum.PowerW)
	sum.TempMaxC = round1(sum.TempMaxC)
	if tempCnt > 0 {
		sum.TempAvgC = round1(tempSum / float64(tempCnt))
	}
	if aiCnt > 0 {
		sum.AICoreAvgPct = round1(aiSum / float64(aiCnt))
		sum.AICoreMaxPct = round1(sum.AICoreMaxPct)
	}
	if sum.HBMTotalMB > 0 {
		sum.HBMPct = round1(clamp100(float64(sum.HBMUsedMB) * 100.0 / float64(sum.HBMTotalMB)))
	}
	return sum
}

// normalizeOmniDiffusionMetric 矫正 vLLM-Omni 扩散模型将单并发执行中的异步请求统计为 waiting 的指标口径。
func normalizeOmniDiffusionMetric(m EngineMetric) EngineMetric {
	if m.Available && m.Running == 0 && m.Waiting > 0 {
		m.Running = 1
		m.Waiting--
	}
	return m
}

func buildConcurrencyView(hw HardwareView, ts tasks.QueueStats, metrics map[string]EngineMetric, chatInf int64, gwInf map[string]int64) ConcurrencyView {
	normMetrics := make(map[string]EngineMetric, len(metrics))
	for k, v := range metrics {
		switch k {
		case "video", "z_image", "qwen_edit", "image":
			normMetrics[k] = normalizeOmniDiffusionMetric(v)
		default:
			normMetrics[k] = v
		}
	}

	llmM := normMetrics["llm"]
	llmRun := maxInt(llmM.Running, int(chatInf+gwInf["llm"]))
	llmQueue := llmM.Waiting
	llmDetail := fmt.Sprintf("推理 %d · 排队 %d", llmRun, llmQueue)
	if llmM.HasKVCache {
		llmDetail += fmt.Sprintf(" · KV %.0f%%", llmM.KVCachePct)
	}
	llmLoad := PipelineLoad{
		ID: "llm", Label: "多模态对话", Hardware: "NPU 4 · Qwen3.8",
		Running: llmRun, Queued: llmQueue, Capacity: 24, KVCachePct: llmM.KVCachePct, Detail: llmDetail,
	}

	g5 := ts.Groups["npu5"]
	m5Run := normMetrics["z_image"].Running + normMetrics["qwen_edit"].Running + normMetrics["image"].Running
	m5Wait := normMetrics["z_image"].Waiting + normMetrics["qwen_edit"].Waiting + normMetrics["image"].Waiting
	npu5Run := maxInt(g5.Running, maxInt(m5Run, int(gwInf["t2i"]+gwInf["i2i"]+gwInf["image"])))
	npu5Queue := maxInt(g5.Queued, m5Wait)
	npu5Kinds := mergeKinds(g5.RunningKinds, g5.QueuedKinds)
	npu5Load := PipelineLoad{
		ID: "npu5", Label: "图像流水线", Hardware: "NPU 5 · 串行互斥",
		Running: npu5Run, Queued: npu5Queue, Capacity: maxInt(1, g5.Limit),
		ActiveKinds: npu5Kinds, Detail: formatTaskDetail(npu5Run, npu5Queue, npu5Kinds),
	}

	g67 := ts.Groups["npu67"]
	vidM := normMetrics["video"]
	musM := normMetrics["music"]
	gMus, gVC := ts.Groups["music"], ts.Groups["voiceclone"]
	mergedNPU67 := gMus.Limit == 0

	var npu67Run, npu67Queue int
	var npu67Kinds []string
	var npu67Load, audLoad PipelineLoad
	var musRun, musQueue int

	if mergedNPU67 {
		musRun = maxInt(musM.Running, int(gwInf["music"]))
		musQueue = musM.Waiting
		npu67Run = maxInt(g67.Running, maxInt(maxInt(vidM.Running, int(gwInf["video"])), musRun))
		npu67Queue = maxInt(g67.Queued, vidM.Waiting+musQueue)
		npu67Kinds = mergeKinds(g67.RunningKinds, g67.QueuedKinds)
		npu67Load = PipelineLoad{
			ID: "npu67", Label: "音视频 / 音乐（互斥）", Hardware: "NPU 6–7 · 串行互斥",
			Running: npu67Run, Queued: npu67Queue, Capacity: maxInt(1, g67.Limit),
			ActiveKinds: npu67Kinds, Detail: formatTaskDetail(npu67Run, npu67Queue, npu67Kinds),
		}
		audCap := maxInt(1, gVC.Limit)
		audKinds := mergeKinds(gVC.RunningKinds, gVC.QueuedKinds)
		audLoad = PipelineLoad{
			ID: "audio", Label: "声纹克隆", Hardware: "CPU 32核",
			Running: gVC.Running, Queued: gVC.Queued, Capacity: audCap,
			ActiveKinds: audKinds, Detail: formatTaskDetail(gVC.Running, gVC.Queued, audKinds),
		}
	} else {
		npu67Run = maxInt(g67.Running, maxInt(vidM.Running, int(gwInf["video"])))
		npu67Queue = maxInt(g67.Queued, vidM.Waiting)
		npu67Kinds = mergeKinds(g67.RunningKinds, g67.QueuedKinds)
		npu67Load = PipelineLoad{
			ID: "npu67", Label: "音视频 / MTV", Hardware: "NPU 6–7 · 2P并行",
			Running: npu67Run, Queued: npu67Queue, Capacity: maxInt(1, g67.Limit),
			ActiveKinds: npu67Kinds, Detail: formatTaskDetail(npu67Run, npu67Queue, npu67Kinds),
		}
		musRun = maxInt(gMus.Running, maxInt(musM.Running, int(gwInf["music"])))
		musQueue = maxInt(gMus.Queued, musM.Waiting)
		audRun := musRun + gVC.Running
		audQueue := musQueue + gVC.Queued
		audCap := maxInt(1, gMus.Limit) + maxInt(1, gVC.Limit)
		audKinds := mergeKinds(gMus.RunningKinds, gMus.QueuedKinds, gVC.RunningKinds, gVC.QueuedKinds)
		audLoad = PipelineLoad{
			ID: "audio", Label: "音乐 / 声纹克隆", Hardware: "NPU 7 & CPU",
			Running: audRun, Queued: audQueue, Capacity: audCap,
			ActiveKinds: audKinds, Detail: formatTaskDetail(audRun, audQueue, audKinds),
		}
	}

	pipes := []PipelineLoad{llmLoad, npu5Load, npu67Load, audLoad}
	totalRun := llmRun + npu5Run + npu67Run + audLoad.Running
	totalQueue := llmQueue + npu5Queue + npu67Queue + audLoad.Queued

	occSum := 0.0
	for _, p := range pipes {
		occSum += clamp100(float64(p.Running) / float64(maxInt(1, p.Capacity)) * 100.0)
	}
	pipeOcc := occSum / float64(len(pipes))
	base := 0.45*hw.Srvor.AICoreAvgPct + 0.35*pipeOcc + 0.20*hw.CPU.UsedPct
	queueBonus := math.Min(35.0, float64(totalQueue)*15.0)
	kvBonus := math.Max(0.0, llmM.KVCachePct-50.0) * 0.30
	scoreVal := base + queueBonus + kvBonus
	if totalQueue > 0 && scoreVal < 45.0 {
		scoreVal = 45.0
	}
	if totalRun == 0 && totalQueue == 0 && hw.Srvor.AICoreAvgPct < 5.0 && scoreVal > 19.0 {
		scoreVal = 19.0
	}
	score := int(math.Round(clamp100(scoreVal)))
	level, label := pressureLevel(score)
	activeTasks := ts.Tasks
	if activeTasks == nil {
		activeTasks = []tasks.ActiveTaskSummary{}
	}
	bySvc := buildServiceQueues(activeTasks, ts, normMetrics, llmRun, llmQueue, npu5Run, npu5Queue, npu67Run, npu67Queue, musRun, musQueue, mergedNPU67, gwInf)
	return ConcurrencyView{
		Score: score, Level: level, Label: label, Running: totalRun, Queued: totalQueue,
		Pipelines: pipes, ActiveTasks: activeTasks, ByService: bySvc,
	}
}

func buildServiceQueues(
	activeTasks []tasks.ActiveTaskSummary,
	ts tasks.QueueStats,
	metrics map[string]EngineMetric,
	llmRun, llmQueue, npu5Run, npu5Queue, npu67Run, npu67Queue, musRun, musQueue int,
	mergedNPU67 bool,
	gwInf map[string]int64,
) map[string]ServiceQueueSummary {
	bySvc := make(map[string]ServiceQueueSummary, 6)
	bySvc["llm"] = ServiceQueueSummary{
		ServiceID: "llm", Group: "llm",
		Running: llmRun, Queued: llmQueue,
		ExternalRunning: llmRun, ExternalQueued: llmQueue,
		GroupRunning: llmRun, GroupQueued: llmQueue,
		Tasks: []tasks.ActiveTaskSummary{},
	}

	g5 := ts.Groups["npu5"]
	npu5Specs := []struct{ svcID, gwKey string }{
		{"z_image", "t2i"},
		{"qwen_edit", "i2i"},
		{"image", "image"},
	}
	for _, sp := range npu5Specs {
		list, tRun, tQueue := filterTasksByKinds(activeTasks, sp.svcID)
		extRun := maxInt(0, maxInt(metrics[sp.svcID].Running, int(gwInf[sp.gwKey]))-tRun)
		extQueue := maxInt(0, metrics[sp.svcID].Waiting-tQueue)
		var busyOther []string
		for _, rk := range g5.RunningKinds {
			if rk != sp.svcID {
				busyOther = append(busyOther, kindLabelCN(rk))
			}
		}
		bySvc[sp.svcID] = ServiceQueueSummary{
			ServiceID: sp.svcID, Group: "npu5",
			Running: tRun + extRun, Queued: tQueue + extQueue,
			ExternalRunning: extRun, ExternalQueued: extQueue,
			GroupRunning: npu5Run, GroupQueued: npu5Queue,
			GroupBusyBy: strings.Join(busyOther, "、"),
			Tasks:       list,
		}
	}

	vidList, vidRun, vidQueue := filterTasksByKinds(activeTasks, "video", "recast", "mtv")
	vidExtRun := maxInt(0, maxInt(metrics["video"].Running, int(gwInf["video"]))-vidRun)
	vidExtQueue := maxInt(0, metrics["video"].Waiting-vidQueue)
	var vidBusy []string
	for _, rk := range ts.Groups["npu67"].RunningKinds {
		if mergedNPU67 && rk == "music" {
			vidBusy = append(vidBusy, kindLabelCN(rk))
		} else if !mergedNPU67 || rk != "music" {
			vidBusy = append(vidBusy, kindLabelCN(rk))
		}
	}
	if mergedNPU67 && len(vidBusy) == 0 && metrics["music"].Running > 0 {
		vidBusy = append(vidBusy, "音乐创作")
	}
	bySvc["video"] = ServiceQueueSummary{
		ServiceID: "video", Group: "npu67",
		Running: vidRun + vidExtRun, Queued: vidQueue + vidExtQueue,
		ExternalRunning: vidExtRun, ExternalQueued: vidExtQueue,
		GroupRunning: npu67Run, GroupQueued: npu67Queue,
		GroupBusyBy: strings.Join(vidBusy, "、"),
		Tasks:       vidList,
	}

	musList, musTaskRun, musTaskQueue := filterTasksByKinds(activeTasks, "music")
	musExtRun := maxInt(0, musRun-musTaskRun)
	musExtQueue := maxInt(0, musQueue-musTaskQueue)
	musGroup := "music"
	musGroupRun, musGroupQueue := musRun, musQueue
	var musBusy []string
	if mergedNPU67 {
		musGroup = "npu67"
		musGroupRun, musGroupQueue = npu67Run, npu67Queue
		for _, rk := range ts.Groups["npu67"].RunningKinds {
			if rk != "music" {
				musBusy = append(musBusy, kindLabelCN(rk))
			}
		}
		if len(musBusy) == 0 && vidExtRun > 0 {
			musBusy = append(musBusy, "音视频")
		}
	}
	bySvc["music"] = ServiceQueueSummary{
		ServiceID: "music", Group: musGroup,
		Running: musTaskRun + musExtRun, Queued: musTaskQueue + musExtQueue,
		ExternalRunning: musExtRun, ExternalQueued: musExtQueue,
		GroupRunning: musGroupRun, GroupQueued: musGroupQueue,
		GroupBusyBy: strings.Join(musBusy, "、"),
		Tasks:       musList,
	}
	return bySvc
}

func filterTasksByKinds(all []tasks.ActiveTaskSummary, kinds ...string) ([]tasks.ActiveTaskSummary, int, int) {
	want := make(map[string]struct{}, len(kinds))
	for _, k := range kinds {
		want[k] = struct{}{}
	}
	out := make([]tasks.ActiveTaskSummary, 0)
	runCnt, queueCnt := 0, 0
	for _, t := range all {
		if _, ok := want[t.Kind]; !ok {
			continue
		}
		out = append(out, t)
		if t.Status == tasks.StatusRunning {
			runCnt++
		} else if t.Status == tasks.StatusQueued {
			queueCnt++
		}
	}
	return out, runCnt, queueCnt
}

func kindLabelCN(kind string) string {
	switch kind {
	case "z_image":
		return "文生图"
	case "qwen_edit":
		return "图生图"
	case "image":
		return "4K 精绘"
	case "video":
		return "音视频"
	case "recast":
		return "白模换角"
	case "mtv":
		return "AI MTV"
	case "music":
		return "音乐创作"
	case "voiceclone":
		return "声音克隆"
	default:
		return kind
	}
}
