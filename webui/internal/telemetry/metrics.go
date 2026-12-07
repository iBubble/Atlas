package telemetry

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

func probeAllMetrics(ctx context.Context, client *http.Client, endpoints []Endpoint) map[string]EngineMetric {
	out := make(map[string]EngineMetric, len(endpoints))
	if len(endpoints) == 0 {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, ep := range endpoints {
		ep := ep
		wg.Add(1)
		go func() {
			defer wg.Done()
			m := probeOneMetric(ctx, client, ep)
			mu.Lock()
			out[ep.ID] = m
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

func probeOneMetric(ctx context.Context, client *http.Client, ep Endpoint) EngineMetric {
	m := EngineMetric{ID: ep.ID}
	base := strings.TrimRight(strings.TrimSpace(ep.BaseURL), "/")
	if base == "" {
		return m
	}
	if ep.ID == "music" {
		return probeMusicStatusMetric(ctx, client, base)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/metrics", nil)
	if err != nil {
		return m
	}
	resp, err := client.Do(req)
	if err != nil {
		return m
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return m
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return m
	}
	return parsePrometheusMetrics(ep.ID, string(raw))
}

func probeMusicStatusMetric(ctx context.Context, client *http.Client, base string) EngineMetric {
	m := EngineMetric{ID: "music"}
	reqCtx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/v1/status", nil)
	if err != nil {
		return m
	}
	resp, err := client.Do(req)
	if err != nil {
		return m
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return m
	}
	var st struct {
		OK           bool `json:"ok"`
		Busy         bool `json:"busy"`
		NPU7Active   bool `json:"npu7_active"`
		RunningCount int  `json:"running_count"`
		QueuedCount  int  `json:"queued_count"`
		SyncWaiters  int  `json:"sync_waiters"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&st); err != nil {
		return m
	}
	m.Available = true
	if st.NPU7Active || st.Busy || st.RunningCount > 0 {
		m.Running = max(1, st.RunningCount)
	}
	m.Waiting = max(0, st.QueuedCount+st.SyncWaiters)
	return m
}

// parsePrometheusMetrics 解析 vLLM / vLLM-Omni 暴露的运行队列、排队数与 KV Cache 占用率指标。
func parsePrometheusMetrics(id, raw string) EngineMetric {
	m := EngineMetric{ID: id, Available: true}
	var vllmRun, omniRun float64
	var vllmWait, omniWait, stageWait float64
	var kvSum float64
	var kvCount int

	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, val, ok := parsePromSampleLine(line)
		if !ok {
			continue
		}
		switch name {
		case "vllm:num_requests_running":
			vllmRun += val
		case "vllm_omni:num_requests_running":
			omniRun += val
		case "vllm:num_requests_waiting":
			vllmWait += val
		case "vllm_omni:num_requests_waiting":
			omniWait += val
		case "vllm_omni:stage_waiting_requests":
			stageWait += val
		case "vllm:kv_cache_usage_perc":
			kvSum += val
			kvCount++
		}
	}

	m.Running = int(math.Round(math.Max(vllmRun, omniRun)))
	m.StageWaiting = int(math.Round(stageWait))
	m.Waiting = int(math.Round(math.Max(math.Max(vllmWait, omniWait), stageWait)))
	if kvCount > 0 {
		m.HasKVCache = true
		m.KVCachePct = round1(clamp100((kvSum / float64(kvCount)) * 100.0))
	}
	return m
}

func parsePromSampleLine(line string) (string, float64, bool) {
	var name, rest string
	if idx := strings.IndexByte(line, '{'); idx >= 0 {
		name = strings.TrimSpace(line[:idx])
		end := strings.IndexByte(line[idx:], '}')
		if end < 0 {
			return "", 0, false
		}
		rest = strings.TrimSpace(line[idx+end+1:])
	} else {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return "", 0, false
		}
		name = fields[0]
		rest = fields[1]
	}
	valFields := strings.Fields(rest)
	if len(valFields) == 0 || name == "" {
		return "", 0, false
	}
	val, err := strconv.ParseFloat(valFields[0], 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return "", 0, false
	}
	return name, val, true
}
