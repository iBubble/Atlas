package telemetry

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"srvor-webui/internal/npu5"
	"srvor-webui/internal/tasks"
)

type stubHost struct {
	mu    sync.Mutex
	calls int64
	tel   npu5.HostTelemetry
}

func (s *stubHost) GetTelemetry(_ context.Context) npu5.HostTelemetry {
	atomic.AddInt64(&s.calls, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tel
}

type stubTasks struct{ stats tasks.QueueStats }

func (s *stubTasks) SnapshotStats() tasks.QueueStats { return s.stats }

type stubCounter int64

func (c stubCounter) Inflight() int64 { return int64(c) }

func fPtr(v float64) *float64 { return &v }

func TestParsePrometheusMetrics(t *testing.T) {
	llmRaw := "# HELP vllm:num_requests_running\nvllm:num_requests_running{engine=\"0\",model_name=\"qwen3.8-27b\"} 3.0\nvllm:num_requests_waiting{engine=\"0\"} 1.0\nvllm:kv_cache_usage_perc{engine=\"0\"} 0.425\n"
	m := parsePrometheusMetrics("llm", llmRaw)
	if !m.Available || m.Running != 3 || m.Waiting != 1 || !m.HasKVCache || m.KVCachePct != 42.5 {
		t.Fatalf("unexpected llm metric: %+v", m)
	}
	omniRaw := "vllm_omni:num_requests_running{model_name=\"MiniMax-H3\"} 1.0\nvllm_omni:num_requests_waiting{model_name=\"MiniMax-H3\"} 2.0\nvllm_omni:stage_waiting_requests{stage=\"0\"} 0.0\n"
	om := parsePrometheusMetrics("video", omniRaw)
	if !om.Available || om.Running != 1 || om.Waiting != 2 {
		t.Fatalf("unexpected omni metric: %+v", om)
	}
}

func TestCollectorAggregationDeduplicationAndLevels(t *testing.T) {
	vidSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/metrics" {
			_, _ = w.Write([]byte("vllm_omni:num_requests_running{m=\"h3\"} 1.0\nvllm_omni:num_requests_waiting{m=\"h3\"} 1.0\n"))
			return
		}
		http.NotFound(w, r)
	}))
	defer vidSrv.Close()

	host := &stubHost{
		tel: npu5.HostTelemetry{
			Available: true, CollectedAt: "2026-12-06T07:00:00Z", AgeSeconds: 0.5, NPU5Mode: npu5.ModeH3Image4K,
			NPUs: []npu5.NPUCardInfo{
				{ID: 0, PowerW: fPtr(90), TempC: fPtr(32), AICorePct: fPtr(0), HBMUsedMB: 60000, HBMTotalMB: 65536},
				{ID: 4, PowerW: fPtr(95), TempC: fPtr(39), AICorePct: fPtr(0), HBMUsedMB: 58000, HBMTotalMB: 65536},
				{ID: 5, PowerW: fPtr(92), TempC: fPtr(38), AICorePct: fPtr(0), HBMUsedMB: 50000, HBMTotalMB: 65536},
				{ID: 6, PowerW: fPtr(350), TempC: fPtr(68), AICorePct: fPtr(99), HBMUsedMB: 24000, HBMTotalMB: 65536},
				{ID: 7, PowerW: fPtr(350), TempC: fPtr(69), AICorePct: fPtr(100), HBMUsedMB: 36000, HBMTotalMB: 65536},
			},
			CPU: npu5.HostCPUInfo{Cores: 192, UsedPct: 15}, Memory: npu5.HostMemoryInfo{TotalGB: 1006, UsedGB: 850, UsedPct: 84.5},
		},
	}
	tStats := &stubTasks{stats: tasks.QueueStats{
		Running: 1, Queued: 1,
		Groups: map[string]tasks.GroupStats{
			"npu5":       {Group: "npu5", Limit: 1},
			"npu67":      {Group: "npu67", Limit: 1, Running: 1, Queued: 1, RunningKinds: []string{"mtv"}, QueuedKinds: []string{"video"}},
			"music":      {Group: "music", Limit: 1},
			"voiceclone": {Group: "voiceclone", Limit: 1},
		},
		Tasks: []tasks.ActiveTaskSummary{
			{ID: "mtv_1", Kind: "mtv", KindLabel: "AI MTV", Group: "npu67", Status: tasks.StatusRunning, Progress: 44, StageLabel: "渲染中", Route: "/music"},
			{ID: "vid_2", Kind: "video", KindLabel: "音视频", Group: "npu67", Status: tasks.StatusQueued, QueuePosition: 1, StageLabel: "排队中（前方第 1 位）", Route: "/video"},
		},
	}}
	col := NewCollector(host, tStats, stubCounter(0), map[string]InflightCounter{"video": stubCounter(1)}, []Endpoint{{ID: "video", BaseURL: vidSrv.URL}})
	snap := col.Collect(context.Background(), true)

	if snap.Hardware.Srvor.PowerW != 887.0 || snap.Hardware.Srvor.TempMaxC != 69.0 || snap.Hardware.ProdRef.PowerW != 90.0 {
		t.Fatalf("unexpected power/temp split: srvor=%+v prod=%+v", snap.Hardware.Srvor, snap.Hardware.ProdRef)
	}
	if snap.Hardware.Cards[1].Role != "MiniMax-H3-Image 4K" {
		t.Fatalf("expected 4K role for NPU5, got %q", snap.Hardware.Cards[1].Role)
	}
	// NPU67 running/queued must deduplicate task+metrics+gateway to 1 running / 1 queued
	if snap.Concurrency.Running != 1 || snap.Concurrency.Queued != 1 {
		t.Fatalf("expected deduplicated running=1 queued=1, got %+v", snap.Concurrency)
	}
	if len(snap.Concurrency.ActiveTasks) != 2 || snap.Concurrency.ByService["video"].Running != 1 || snap.Concurrency.ByService["video"].Queued != 1 || len(snap.Concurrency.ByService["video"].Tasks) != 2 {
		t.Fatalf("unexpected active tasks / video service summary: %+v", snap.Concurrency)
	}
	// NPU5 同组占用提示验证：z_image 占用时 qwen_edit 可感知 GroupBusyBy
	tStats.stats.Groups["npu5"] = tasks.GroupStats{Group: "npu5", Limit: 1, Running: 1, RunningKinds: []string{"z_image"}}
	tStats.stats.Tasks = append(tStats.stats.Tasks, tasks.ActiveTaskSummary{ID: "z_1", Kind: "z_image", KindLabel: "文生图", Group: "npu5", Status: tasks.StatusRunning})
	snap5 := col.Collect(context.Background(), true)
	if snap5.Concurrency.ByService["qwen_edit"].GroupRunning != 1 || snap5.Concurrency.ByService["qwen_edit"].GroupBusyBy != "文生图" {
		t.Fatalf("expected npu5 shared group busy hint on qwen_edit, got %+v", snap5.Concurrency.ByService["qwen_edit"])
	}
	if snap.Concurrency.Score < 45 || (snap.Concurrency.Level != "moderate" && snap.Concurrency.Level != "high") {
		t.Fatalf("unexpected pressure score/level: %+v", snap.Concurrency)
	}
	// Critical overload test
	host.mu.Lock()
	host.tel.CPU.UsedPct = 95
	for i := range host.tel.NPUs {
		host.tel.NPUs[i].AICorePct = fPtr(98)
	}
	host.mu.Unlock()
	tStats.stats.Groups["npu5"] = tasks.GroupStats{Group: "npu5", Limit: 1, Running: 1, Queued: 2}
	crit := col.Collect(context.Background(), true)
	if crit.Concurrency.Score < 80 || crit.Concurrency.Level != "critical" {
		t.Fatalf("expected critical level >=80, got %+v", crit.Concurrency)
	}
}

func TestCollectorCacheForceDegradationAndRace(t *testing.T) {
	host := &stubHost{tel: npu5.HostTelemetry{Available: false, Error: "offline"}}
	col := NewCollector(host, &stubTasks{}, stubCounter(2), nil, nil)

	rec1 := httptest.NewRecorder()
	col.HandleTelemetry(rec1, httptest.NewRequest(http.MethodGet, "/api/telemetry", nil))
	if rec1.Code != http.StatusOK || rec1.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected response: code=%d cc=%q", rec1.Code, rec1.Header().Get("Cache-Control"))
	}
	var s1 Snapshot
	_ = json.Unmarshal(rec1.Body.Bytes(), &s1)
	if s1.Hardware.Available || s1.Concurrency.Running != 2 {
		t.Fatalf("expected graceful degradation + chat inflight 2, got %+v", s1)
	}
	// Cached hit should not increment host.calls
	col.Collect(context.Background(), false)
	if atomic.LoadInt64(&host.calls) != 1 {
		t.Fatalf("expected cache hit with 1 host call, got %d", host.calls)
	}
	// Concurrent force=1 calls under -race
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			col.Collect(context.Background(), true)
		}()
	}
	wg.Wait()
	if atomic.LoadInt64(&host.calls) != 7 {
		t.Fatalf("expected 7 host calls after 6 forced collects, got %d", host.calls)
	}
}

func TestOmniDiffusionWaitingPromotedToRunning(t *testing.T) {
	var waitingCnt atomic.Int32
	waitingCnt.Store(1)
	vidSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/metrics":
			_, _ = w.Write([]byte("vllm_omni:num_requests_running{m=\"h3\"} 0.0\n" +
				"vllm_omni:num_requests_waiting{m=\"h3\"} " + string('0'+byte(waitingCnt.Load())) + ".0\n" +
				"vllm_omni:stage_waiting_requests{m=\"h3\",stage=\"0\"} 0.0\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer vidSrv.Close()

	host := &stubHost{tel: npu5.HostTelemetry{Available: true, NPUs: []npu5.NPUCardInfo{{ID: 6}, {ID: 7}}}}
	tStats := &stubTasks{stats: tasks.QueueStats{
		Groups: map[string]tasks.GroupStats{
			"npu5": {Group: "npu5", Limit: 1}, "npu67": {Group: "npu67", Limit: 1},
			"music": {Group: "music", Limit: 1}, "voiceclone": {Group: "voiceclone", Limit: 1},
		},
	}}
	col := NewCollector(host, tStats, stubCounter(0), nil, []Endpoint{{ID: "video", BaseURL: vidSrv.URL}})

	// 1. 外部 1 个异步视频任务 (running=0, waiting=1) -> 归一化为 running=1, queued=0
	s1 := col.Collect(context.Background(), true)
	v1 := s1.Concurrency.ByService["video"]
	if s1.Concurrency.Running != 1 || s1.Concurrency.Queued != 0 || v1.ExternalRunning != 1 || v1.ExternalQueued != 0 {
		t.Fatalf("expected 1 waiting omni job promoted to running, got conc=%+v vid=%+v", s1.Concurrency, v1)
	}

	// 2. 外部 3 个异步视频任务 (running=0, waiting=3) -> 归一化为 running=1, queued=2
	waitingCnt.Store(3)
	s2 := col.Collect(context.Background(), true)
	v2 := s2.Concurrency.ByService["video"]
	if s2.Concurrency.Running != 1 || s2.Concurrency.Queued != 2 || v2.ExternalRunning != 1 || v2.ExternalQueued != 2 {
		t.Fatalf("expected 3 waiting omni jobs -> 1 running + 2 queued, got conc=%+v vid=%+v", s2.Concurrency, v2)
	}

	// 3. WebUI 自身正在跑 1 个视频任务且上游上报 (running=0, waiting=1) -> 正确去重为 running=1, queued=0
	waitingCnt.Store(1)
	tStats.stats.Running = 1
	tStats.stats.Groups["npu67"] = tasks.GroupStats{Group: "npu67", Limit: 1, Running: 1, RunningKinds: []string{"video"}}
	tStats.stats.Tasks = []tasks.ActiveTaskSummary{{ID: "v1", Kind: "video", Group: "npu67", Status: tasks.StatusRunning}}
	s3 := col.Collect(context.Background(), true)
	v3 := s3.Concurrency.ByService["video"]
	if s3.Concurrency.Running != 1 || s3.Concurrency.Queued != 0 || v3.ExternalRunning != 0 || v3.ExternalQueued != 0 {
		t.Fatalf("expected WebUI active task deduplicated against promoted metric, got conc=%+v vid=%+v", s3.Concurrency, v3)
	}
}


func TestNPU67MergedMusicAndVideoMutexTelemetry(t *testing.T) {
	musSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/status" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"busy":true,"npu7_active":true,"running_count":1,"queued_count":2}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer musSrv.Close()

	host := &stubHost{tel: npu5.HostTelemetry{Available: true, NPUs: []npu5.NPUCardInfo{{ID: 6}, {ID: 7}}}}
	tStats := &stubTasks{stats: tasks.QueueStats{
		Groups: map[string]tasks.GroupStats{
			"npu5":       {Group: "npu5", Limit: 1},
			"npu67":      {Group: "npu67", Limit: 1, Running: 1, RunningKinds: []string{"music"}},
			"voiceclone": {Group: "voiceclone", Limit: 1},
		},
		Tasks: []tasks.ActiveTaskSummary{{ID: "mus_1", Kind: "music", Group: "npu67", Status: tasks.StatusRunning}},
	}}
	col := NewCollector(host, tStats, stubCounter(0), nil, []Endpoint{{ID: "music", BaseURL: musSrv.URL}})
	snap := col.Collect(context.Background(), true)

	if snap.Concurrency.ByService["music"].Group != "npu67" || snap.Concurrency.ByService["video"].Group != "npu67" {
		t.Fatalf("expected both video and music in npu67, got vid=%+v mus=%+v", snap.Concurrency.ByService["video"], snap.Concurrency.ByService["music"])
	}
	if snap.Concurrency.ByService["video"].GroupBusyBy != "音乐创作" || snap.Concurrency.ByService["video"].GroupRunning != 1 {
		t.Fatalf("expected video GroupBusyBy=音乐创作, got %+v", snap.Concurrency.ByService["video"])
	}
	if snap.Concurrency.Running != 1 {
		t.Fatalf("expected deduplicated running=1, got %d", snap.Concurrency.Running)
	}
}
