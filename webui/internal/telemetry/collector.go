package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"srvor-webui/internal/npu5"
	"srvor-webui/internal/tasks"
)

// Collector 聚合宿主机硬件遥测、各引擎 /metrics、任务队列与实时活跃请求数。
type Collector struct {
	host      HostTelemetryProvider
	tasks     TaskStatsProvider
	chat      InflightCounter
	gateways  map[string]InflightCounter
	endpoints []Endpoint
	client    *http.Client
	cacheTTL  time.Duration

	mu       sync.Mutex
	cached   Snapshot
	cachedAt time.Time
}

// NewCollector 初始化遥测聚合器（默认使用 2 秒短缓存与防击穿互斥锁）。
func NewCollector(
	host HostTelemetryProvider,
	taskStats TaskStatsProvider,
	chat InflightCounter,
	gateways map[string]InflightCounter,
	endpoints []Endpoint,
) *Collector {
	gwCopy := make(map[string]InflightCounter, len(gateways))
	for k, v := range gateways {
		if v != nil {
			gwCopy[k] = v
		}
	}
	epCopy := make([]Endpoint, len(endpoints))
	copy(epCopy, endpoints)
	return &Collector{
		host:      host,
		tasks:     taskStats,
		chat:      chat,
		gateways:  gwCopy,
		endpoints: epCopy,
		client:    &http.Client{Timeout: 800 * time.Millisecond},
		cacheTTL:  2 * time.Second,
	}
}

// Collect 采集并返回最新系统遥测快照；在 cacheTTL 窗口内非强制请求直接复用缓存。
func (c *Collector) Collect(ctx context.Context, force bool) Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !force && !c.cachedAt.IsZero() && time.Since(c.cachedAt) < c.cacheTTL {
		return c.cached
	}

	var ht npu5.HostTelemetry
	var metrics map[string]EngineMetric
	var wg sync.WaitGroup

	if c.host != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ht = c.host.GetTelemetry(ctx)
		}()
	} else {
		ht = npu5.HostTelemetry{Available: false, Error: "未配置宿主机遥测服务", NPUs: []npu5.NPUCardInfo{}}
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		metrics = probeAllMetrics(ctx, c.client, c.endpoints)
	}()
	wg.Wait()

	var ts tasks.QueueStats
	if c.tasks != nil {
		ts = c.tasks.SnapshotStats()
	}
	var chatInf int64
	if c.chat != nil {
		chatInf = c.chat.Inflight()
	}
	gwInf := make(map[string]int64, len(c.gateways))
	for k, g := range c.gateways {
		gwInf[k] = g.Inflight()
	}

	hw := buildHardwareView(ht)
	conc := buildConcurrencyView(hw, ts, metrics, chatInf, gwInf)
	collectedAt := ht.CollectedAt
	if collectedAt == "" {
		collectedAt = time.Now().UTC().Format(time.RFC3339)
	}
	snap := Snapshot{
		CollectedAt: collectedAt,
		AgeSeconds:  ht.AgeSeconds,
		Hardware:    hw,
		Concurrency: conc,
	}
	c.cached = snap
	c.cachedAt = time.Now()
	return snap
}

// HandleTelemetry 处理 GET /api/telemetry（受登录态鉴权保护，禁止浏览器缓存）。
func (c *Collector) HandleTelemetry(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "仅支持 GET 方法"})
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("force")))
	force := q == "1" || q == "true"
	snap := c.Collect(r.Context(), force)
	_ = json.NewEncoder(w).Encode(snap)
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func clamp100(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func mergeKinds(lists ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, list := range lists {
		for _, item := range list {
			if item == "" {
				continue
			}
			if _, ok := seen[item]; !ok {
				seen[item] = struct{}{}
				out = append(out, item)
			}
		}
	}
	sort.Strings(out)
	return out
}

func formatTaskDetail(running, queued int, kinds []string) string {
	if running == 0 && queued == 0 {
		return "空闲待命"
	}
	parts := make([]string, 0, 3)
	if running > 0 {
		parts = append(parts, fmt.Sprintf("执行 %d", running))
	}
	if queued > 0 {
		parts = append(parts, fmt.Sprintf("排队 %d", queued))
	}
	if len(kinds) > 0 {
		parts = append(parts, strings.Join(kinds, "/"))
	}
	return strings.Join(parts, " · ")
}

func pressureLevel(score int) (string, string) {
	switch {
	case score < 20:
		return "idle", "空闲"
	case score < 55:
		return "moderate", "适中"
	case score < 80:
		return "high", "较高"
	default:
		return "critical", "高负载"
	}
}
