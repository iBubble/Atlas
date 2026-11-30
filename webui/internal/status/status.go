package status

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"srvor-webui/internal/npu5"
)

// Endpoint describes one upstream inference backend to probe.
type Endpoint struct {
	ID          string
	Name        string
	Description string
	Port        int
	BaseURL     string
	OnDemand    bool
}

// ServiceStatus represents the live health check result of an upstream service.
type ServiceStatus struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Port        int      `json:"port"`
	Online      bool     `json:"online"`
	State       string   `json:"state"`
	OnDemand    bool     `json:"on_demand,omitempty"`
	Models      []string `json:"models"`
	LatencyMS   int64    `json:"latency_ms"`
	Error       string   `json:"error,omitempty"`
}

// Response is returned by GET /api/status.
type Response struct {
	CheckedAt string                   `json:"checked_at"`
	Services  map[string]ServiceStatus `json:"services"`
	Defaults  DefaultsInfo             `json:"defaults"`
	NPU5      *npu5.Status             `json:"npu5,omitempty"`
}

// DefaultsInfo exposes server-side configured LoRA defaults without secrets.
type DefaultsInfo struct {
	TurboFL2VPath  string `json:"turbo_fl2v_path"`
	TurboRef2VPath string `json:"turbo_ref2v_path"`
}

// Checker probes all configured upstream model services in parallel.
type Checker struct {
	endpoints []Endpoint
	client    *http.Client
	timeout   time.Duration
	defaults  DefaultsInfo
	npu5Ctrl  *npu5.Controller
}

// SetNPU5Controller attaches an optional NPU 5 mode controller for standby/switching status enrichment.
func (c *Checker) SetNPU5Controller(ctrl *npu5.Controller) {
	c.npu5Ctrl = ctrl
}

// NewChecker initializes a parallel health checker with bounded timeout.
func NewChecker(endpoints []Endpoint, timeout time.Duration, defaults DefaultsInfo) *Checker {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &Checker{
		endpoints: endpoints,
		client:    &http.Client{Timeout: timeout},
		timeout:   timeout,
		defaults:  defaults,
	}
}

// CheckAll probes all configured endpoints concurrently and never fails on offline backends.
func (c *Checker) CheckAll(ctx context.Context) Response {
	results := make(map[string]ServiceStatus, len(c.endpoints))
	var mu sync.Mutex
	var wg sync.WaitGroup
	var npu5Status *npu5.Status

	for _, ep := range c.endpoints {
		ep := ep
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := c.probeOne(ctx, ep)
			mu.Lock()
			results[ep.ID] = st
			mu.Unlock()
		}()
	}
	if c.npu5Ctrl != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := c.npu5Ctrl.GetStatus(ctx)
			mu.Lock()
			npu5Status = &st
			mu.Unlock()
		}()
	}
	wg.Wait()

	enrichNPU5States(results, npu5Status)

	return Response{
		CheckedAt: time.Now().Format(time.RFC3339),
		Services:  results,
		Defaults:  c.defaults,
		NPU5:      npu5Status,
	}
}

func enrichNPU5States(results map[string]ServiceStatus, n5 *npu5.Status) {
	if st, ok := results["image"]; ok && !st.Online {
		if n5 != nil && n5.Available && n5.Switching && n5.TargetMode == npu5.ModeH3Image4K {
			st.State = "deploying"
			st.Error = n5.StageLabel
		} else {
			st.State = "standby"
			st.Error = "按需待命（未加载，当前零显存/零内存占用）"
		}
		results["image"] = st
	}
	if st, ok := results["z_image"]; ok && !st.Online && n5 != nil && n5.Available {
		if n5.Switching && n5.TargetMode == npu5.ModeDualResident {
			st.State = "deploying"
			st.Error = n5.StageLabel
		} else if n5.ActiveMode == npu5.ModeH3Image4K {
			st.State = "standby"
			st.Error = "当前 NPU 5 正在运行 4K 模式，可一键切回常驻极速文生图"
		}
		results["z_image"] = st
	}
	if st, ok := results["qwen_edit"]; ok && !st.Online && n5 != nil && n5.Available {
		if !n5.WeightsReady.QwenEdit {
			st.State = "standby"
			st.Error = "模型权重排队下载中（完盘后与 Z-Image-Turbo 同卡常驻自动启用）"
		} else if n5.Switching && n5.TargetMode == npu5.ModeDualResident {
			st.State = "deploying"
			st.Error = n5.StageLabel
		} else if n5.ActiveMode == npu5.ModeH3Image4K {
			st.State = "standby"
			st.Error = "当前 NPU 5 正在运行 4K 模式，释放后自动恢复常驻"
		}
		results["qwen_edit"] = st
	}
}

func (c *Checker) probeOne(ctx context.Context, ep Endpoint) ServiceStatus {
	st := ServiceStatus{
		ID:          ep.ID,
		Name:        ep.Name,
		Description: ep.Description,
		Port:        ep.Port,
		Online:      false,
		State:       "offline",
		OnDemand:    ep.OnDemand,
		Models:      []string{},
	}

	probeCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, ep.BaseURL+"/v1/models", nil)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	start := time.Now()
	resp, err := c.client.Do(req)
	st.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		if ep.OnDemand {
			st.State = "standby"
			st.Error = "按需待命（未加载，当前零显存/零内存占用）"
		} else {
			st.State = "deploying"
			st.Error = "服务未启动或正在加载权重"
		}
		return st
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		st.State = "degraded"
		st.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return st
	}

	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		st.State = "degraded"
		st.Error = "响应解析失败"
		return st
	}

	st.Online = true
	st.State = "online"
	for _, m := range payload.Data {
		if m.ID != "" {
			st.Models = append(st.Models, m.ID)
		}
	}
	return st
}

// HandleStatus serves GET /api/status.
func (c *Checker) HandleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "仅支持 GET 方法"})
		return
	}
	res := c.CheckAll(r.Context())
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(res)
}
