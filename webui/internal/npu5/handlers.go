package npu5

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// GetStatus queries switchd /status with bounded timeout and degrades gracefully if offline.
func (c *Controller) GetStatus(ctx context.Context) Status {
	fallback := Status{
		Available:  false,
		ActiveMode: "unavailable",
		Stage:      "unavailable",
		StageLabel: "按需切换服务未就绪",
	}
	if c.baseURL == "" {
		fallback.Error = "未配置切换服务地址"
		return fallback
	}
	tok, err := c.readToken()
	if err != nil {
		fallback.Error = err.Error()
		return fallback
	}

	reqCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.baseURL+"/status", nil)
	if err != nil {
		fallback.Error = err.Error()
		return fallback
	}
	req.Header.Set("X-Switch-Token", tok)

	resp, err := c.client.Do(req)
	if err != nil {
		fallback.Error = "切换服务暂未就绪或不可达"
		return fallback
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		fallback.Error = fmt.Sprintf("切换服务返回 HTTP %d", resp.StatusCode)
		return fallback
	}

	var st Status
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&st); err != nil {
		fallback.Error = "切换服务状态解析失败"
		return fallback
	}
	st.Available = true
	st.StageLabel = StageDisplayLabel(st.Stage)
	return st
}

// GetTelemetry 以有界超时向宿主机 switchd GET /telemetry 拉取缓存的硬件遥测快照，离线或 404 时优雅降级。
func (c *Controller) GetTelemetry(ctx context.Context) HostTelemetry {
	fallback := HostTelemetry{
		Available: false,
		NPUs:      []NPUCardInfo{},
	}
	if c == nil || c.baseURL == "" {
		fallback.Error = "未配置切换服务地址"
		return fallback
	}
	tok, err := c.readToken()
	if err != nil {
		fallback.Error = err.Error()
		return fallback
	}

	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.baseURL+"/telemetry", nil)
	if err != nil {
		fallback.Error = err.Error()
		return fallback
	}
	req.Header.Set("X-Switch-Token", tok)

	resp, err := c.client.Do(req)
	if err != nil {
		fallback.Error = "宿主机遥测采集暂不可达"
		return fallback
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		fallback.Error = fmt.Sprintf("宿主机遥测返回 HTTP %d", resp.StatusCode)
		return fallback
	}

	var out HostTelemetry
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&out); err != nil {
		fallback.Error = "宿主机遥测数据解析失败"
		return fallback
	}
	if out.NPUs == nil {
		out.NPUs = []NPUCardInfo{}
	}
	return out
}

// HandleStatus serves GET /api/npu5/status with Cache-Control: no-store.
func (c *Controller) HandleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeNoStoreJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 GET 方法"})
		return
	}
	st := c.GetStatus(r.Context())
	writeNoStoreJSON(w, http.StatusOK, st)
}

// HandleSwitch serves POST /api/npu5/switch after allowlist & active-task safety checks.
func (c *Controller) HandleSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeNoStoreJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	var reqBody struct {
		Mode string `json:"mode"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	if err := dec.Decode(&reqBody); err != nil {
		writeNoStoreJSON(w, http.StatusBadRequest, map[string]any{"error": "请求 JSON 格式错误"})
		return
	}
	mode := strings.TrimSpace(reqBody.Mode)
	if !IsAllowedMode(mode) {
		writeNoStoreJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "不支持的目标模式，仅允许 dual-resident 或 h3-image-4k",
			"allowed": []string{ModeDualResident, ModeH3Image4K},
		})
		return
	}
	if c.busyChecker != nil && c.busyChecker.HasActiveKinds("z_image", "qwen_edit", "image") {
		writeNoStoreJSON(w, http.StatusConflict, map[string]any{
			"error": "当前 NPU 5 仍有正在执行或排队中的图像生成任务，请等待任务完成或取消后再切换模式",
		})
		return
	}
	tok, err := c.readToken()
	if err != nil {
		writeNoStoreJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "按需切换服务尚未就绪：" + err.Error()})
		return
	}

	payload, _ := json.Marshal(map[string]string{"mode": mode})
	reqCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	upReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.baseURL+"/switch", bytes.NewReader(payload))
	if err != nil {
		writeNoStoreJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("X-Switch-Token", tok)

	resp, err := c.client.Do(upReq)
	if err != nil {
		writeNoStoreJSON(w, http.StatusBadGateway, map[string]any{"error": "无法连接宿主机按需切换服务（srvor-npu5-switchd）"})
		return
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) == nil {
		if resp.StatusCode == http.StatusConflict {
			parsed["error"] = "NPU 5 当前正在切换模式中，请稍候"
		}
		writeNoStoreJSON(w, resp.StatusCode, parsed)
		return
	}
	writeNoStoreJSON(w, resp.StatusCode, map[string]any{"error": strings.TrimSpace(string(raw))})
}

func writeNoStoreJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}
