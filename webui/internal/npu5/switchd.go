package npu5

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	ModeDualResident = "dual-resident"
	ModeH3Image4K    = "h3-image-4k"
)

// ServiceInfo mirrors one NPU 5 container service reported by srvor-npu5-switchd.
type ServiceInfo struct {
	Container string `json:"container"`
	Running   bool   `json:"running"`
	Healthy   bool   `json:"healthy"`
	Port      int    `json:"port"`
}

// WeightsReady reports disk weight readiness for NPU 5 models.
type WeightsReady struct {
	ZImage   bool `json:"z_image"`
	QwenEdit bool `json:"qwen_edit"`
	H3Image  bool `json:"h3_image"`
}

// Status describes the current NPU 5 mode, switching progress, and readiness.
type Status struct {
	Available    bool                   `json:"available"`
	ActiveMode   string                 `json:"active_mode"`
	Switching    bool                   `json:"switching"`
	TargetMode   string                 `json:"target_mode"`
	Stage        string                 `json:"stage"`
	StageLabel   string                 `json:"stage_label"`
	LastError    string                 `json:"last_error,omitempty"`
	UpdatedAt    string                 `json:"updated_at,omitempty"`
	Services     map[string]ServiceInfo `json:"services,omitempty"`
	WeightsReady WeightsReady           `json:"weights_ready"`
	Error        string                 `json:"error,omitempty"`
}

// NPUCardInfo 描述单张昇腾 NPU 卡的功耗、温度、AICore 与 HBM 显存只读遥测信息。
type NPUCardInfo struct {
	ID           int      `json:"id"`
	Name         string   `json:"name"`
	Health       string   `json:"health"`
	PowerW       *float64 `json:"power_w"`
	TempC        *float64 `json:"temp_c"`
	BusID        string   `json:"bus_id"`
	AICorePct    *float64 `json:"aicore_pct"`
	HBMUsedMB    int64    `json:"hbm_used_mb"`
	HBMTotalMB   int64    `json:"hbm_total_mb"`
	ProcessCount int      `json:"process_count"`
}

// HostCPUInfo 描述宿主机 CPU 核数、采样利用率及系统平均负载。
type HostCPUInfo struct {
	Cores   int     `json:"cores"`
	UsedPct float64 `json:"used_pct"`
	Load1   float64 `json:"load1"`
	Load5   float64 `json:"load5"`
	Load15  float64 `json:"load15"`
}

// HostMemoryInfo 描述宿主机物理内存使用状态。
type HostMemoryInfo struct {
	TotalGB float64 `json:"total_gb"`
	UsedGB  float64 `json:"used_gb"`
	AvailGB float64 `json:"avail_gb"`
	UsedPct float64 `json:"used_pct"`
}

// HostTelemetry 对应宿主机 switchd GET /telemetry 的返回快照。
type HostTelemetry struct {
	Available   bool           `json:"available"`
	CollectedAt string         `json:"collected_at,omitempty"`
	AgeSeconds  float64        `json:"age_seconds"`
	NPU5Mode    string         `json:"npu5_mode,omitempty"`
	NPUs        []NPUCardInfo  `json:"npus"`
	CPU         HostCPUInfo    `json:"cpu"`
	Memory      HostMemoryInfo `json:"memory"`
	Error       string         `json:"error,omitempty"`
}

// BusyChecker checks whether NPU 5 currently has queued or running WebUI generation tasks.
type BusyChecker interface {
	HasActiveKinds(kinds ...string) bool
}

// Controller securely proxies NPU 5 status & allowlisted mode switches to host switchd.
type Controller struct {
	baseURL     string
	tokenPath   string
	client      *http.Client
	busyChecker BusyChecker
}

// NewController creates a Controller pointing to 127.0.0.1:29195 with token file auth.
func NewController(baseURL, tokenPath string, busy BusyChecker) *Controller {
	return &Controller{
		baseURL:     strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		tokenPath:   strings.TrimSpace(tokenPath),
		client:      &http.Client{Timeout: 5 * time.Second},
		busyChecker: busy,
	}
}

// IsAllowedMode enforces the strict mode allowlist.
func IsAllowedMode(mode string) bool {
	return mode == ModeDualResident || mode == ModeH3Image4K
}

// StageDisplayLabel maps switchd stage codes to concise Chinese progress labels.
func StageDisplayLabel(stage string) string {
	switch strings.TrimSpace(stage) {
	case "", "idle":
		return "待命就绪"
	case "queued":
		return "切换请求已排队"
	case "stopping_dual_resident":
		return "正在停止常驻生图引擎释放 NPU 5"
	case "stopping_h3_image":
		return "正在停止 4K 引擎释放显存与主机内存"
	case "waiting_npu5_release":
		return "等待 NPU 5 显存完全释放"
	case "starting_h3_image":
		return "正在启动 MiniMax-H3-Image 4K 引擎"
	case "waiting_h3_image_ready":
		return "4K 引擎加载权重中（约 2.8 分钟）"
	case "starting_z_image":
		return "正在启动 Z-Image-Turbo 常驻文生图引擎"
	case "starting_qwen_edit":
		return "正在启动 Qwen-Image-Edit-2511 常驻图生图引擎"
	case "waiting_dual_ready":
		return "常驻图像引擎加载就绪中"
	case "failed":
		return "切换失败"
	default:
		return stage
	}
}

func (c *Controller) readToken() (string, error) {
	if c.tokenPath == "" {
		return "", fmt.Errorf("未配置切换服务令牌路径")
	}
	raw, err := os.ReadFile(c.tokenPath)
	if err != nil {
		return "", fmt.Errorf("无法读取切换服务令牌: %w", err)
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", fmt.Errorf("切换服务令牌为空")
	}
	return tok, nil
}
