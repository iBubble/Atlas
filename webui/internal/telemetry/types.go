package telemetry

import (
	"context"

	"srvor-webui/internal/npu5"
	"srvor-webui/internal/tasks"
)

// HostTelemetryProvider 提供宿主机硬件遥测的只读查询接口。
type HostTelemetryProvider interface {
	GetTelemetry(ctx context.Context) npu5.HostTelemetry
}

// TaskStatsProvider 提供任务队列并发与排队实时快照。
type TaskStatsProvider interface {
	SnapshotStats() tasks.QueueStats
}

// InflightCounter 提供实时进行中的 HTTP 代理/网关请求计数。
type InflightCounter interface {
	Inflight() int64
}

// Endpoint 描述支持 /metrics 探测的推理后端服务地址。
type Endpoint struct {
	ID      string
	Name    string
	BaseURL string
}

// EngineMetric 保存单个推理引擎 /metrics 探测与解析结果。
type EngineMetric struct {
	ID           string  `json:"id"`
	Available    bool    `json:"available"`
	Running      int     `json:"running"`
	Waiting      int     `json:"waiting"`
	StageWaiting int     `json:"stage_waiting"`
	KVCachePct   float64 `json:"kv_cache_pct"`
	HasKVCache   bool    `json:"has_kv_cache"`
}

// PowerTempSummary 汇总一组 NPU 卡的功率、温度、AICore 与显存指标。
type PowerTempSummary struct {
	PowerW       float64 `json:"power_w"`
	TempMaxC     float64 `json:"temp_max_c"`
	TempAvgC     float64 `json:"temp_avg_c"`
	AICoreAvgPct float64 `json:"aicore_avg_pct"`
	AICoreMaxPct float64 `json:"aicore_max_pct"`
	HBMUsedMB    int64   `json:"hbm_used_mb"`
	HBMTotalMB   int64   `json:"hbm_total_mb"`
	HBMPct       float64 `json:"hbm_pct"`
	CardCount    int     `json:"card_count"`
}

// CardView 描述单张 SRVOR NPU 卡的展示明细。
type CardView struct {
	ID           int      `json:"id"`
	Role         string   `json:"role"`
	Name         string   `json:"name"`
	BusID        string   `json:"bus_id"`
	Health       string   `json:"health"`
	PowerW       *float64 `json:"power_w"`
	TempC        *float64 `json:"temp_c"`
	AICorePct    *float64 `json:"aicore_pct"`
	HBMUsedMB    int64    `json:"hbm_used_mb"`
	HBMTotalMB   int64    `json:"hbm_total_mb"`
	HBMPct       float64  `json:"hbm_pct"`
	ProcessCount int      `json:"process_count"`
}

// HardwareView 封装 SRVOR 独立栈（NPU 4–7）、现网参考（NPU 0–3）、全机汇总与 CPU/内存状态。
type HardwareView struct {
	Available bool                `json:"available"`
	Error     string              `json:"error,omitempty"`
	Srvor     PowerTempSummary    `json:"srvor"`
	ProdRef   PowerTempSummary    `json:"prod_ref"`
	HostAll   PowerTempSummary    `json:"host_all"`
	Cards     []CardView          `json:"cards"`
	CPU       npu5.HostCPUInfo    `json:"cpu"`
	Memory    npu5.HostMemoryInfo `json:"memory"`
}

// PipelineLoad 描述单条模型推理通道的并发执行与排队状态。
type PipelineLoad struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Hardware    string   `json:"hardware"`
	Running     int      `json:"running"`
	Queued      int      `json:"queued"`
	Capacity    int      `json:"capacity"`
	KVCachePct  float64  `json:"kv_cache_pct,omitempty"`
	ActiveKinds []string `json:"active_kinds,omitempty"`
	Detail      string   `json:"detail"`
}

// ServiceQueueSummary 描述 6 大顶栏模型服务各自的运行、排队与同卡互斥组占用状态。
type ServiceQueueSummary struct {
	ServiceID       string                    `json:"service_id"`
	Group           string                    `json:"group"`
	Running         int                       `json:"running"`
	Queued          int                       `json:"queued"`
	ExternalRunning int                       `json:"external_running"`
	ExternalQueued  int                       `json:"external_queued"`
	GroupRunning    int                       `json:"group_running"`
	GroupQueued     int                       `json:"group_queued"`
	GroupBusyBy     string                    `json:"group_busy_by,omitempty"`
	Tasks           []tasks.ActiveTaskSummary `json:"tasks"`
}

// ConcurrencyView 汇总系统综合并发压力评分、分级、各任务排队明细及分服务队列摘要。
type ConcurrencyView struct {
	Score       int                            `json:"score"`
	Level       string                         `json:"level"`
	Label       string                         `json:"label"`
	Running     int                            `json:"running"`
	Queued      int                            `json:"queued"`
	Pipelines   []PipelineLoad                 `json:"pipelines"`
	ActiveTasks []tasks.ActiveTaskSummary      `json:"active_tasks"`
	ByService   map[string]ServiceQueueSummary `json:"by_service"`
}

// Snapshot 为 GET /api/telemetry 返回的完整遥测响应体。
type Snapshot struct {
	CollectedAt string          `json:"collected_at"`
	AgeSeconds  float64         `json:"age_seconds"`
	Hardware    HardwareView    `json:"hardware"`
	Concurrency ConcurrencyView `json:"concurrency"`
}
