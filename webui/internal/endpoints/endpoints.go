package endpoints

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"srvor-webui/internal/config"
	"srvor-webui/internal/keys"
	"srvor-webui/internal/loras"
	"srvor-webui/internal/status"
)

// RouteSpec describes a single HTTP API route exposed by a model or proxy service.
type RouteSpec struct {
	Method  string `json:"method"`
	Path    string `json:"path"`
	Summary string `json:"summary"`
}

// ModelEndpoint describes gateway + direct-access connection metadata and live status for one model backend.
type ModelEndpoint struct {
	ID               string           `json:"id"`
	Name             string           `json:"name"`
	Category         string           `json:"category"`
	Protocol         string           `json:"protocol"`
	GatewayPort      int              `json:"gateway_port"`
	GatewayBasePath  string           `json:"gateway_base_path"`
	APIKey           string           `json:"api_key"`
	AuthMode         string           `json:"auth_mode"`
	AuthHeaders      []string         `json:"auth_headers"`
	AuthNote         string           `json:"auth_note"`
	Routes           []RouteSpec      `json:"routes"`
	Port             int              `json:"port"`
	BasePath         string           `json:"base_path"`
	DirectAuthMode   string           `json:"direct_auth_mode"`
	DirectAPIKeyHint string           `json:"direct_api_key_hint"`
	DirectNote       string           `json:"direct_note"`
	DirectRoutes     []RouteSpec      `json:"direct_routes"`
	DefaultModel     string           `json:"default_model"`
	DetectedModels   []string         `json:"detected_models"`
	AvailableLoras   []loras.LoraSpec `json:"available_loras,omitempty"`
	Online           bool             `json:"online"`
	State            string           `json:"state"`
	LatencyMS        int64            `json:"latency_ms"`
	Error            string           `json:"error,omitempty"`
	Notes            []string         `json:"notes"`
}

// ProxyEndpoint describes the authenticated SRVOR WebUI unified gateway and login access key.
type ProxyEndpoint struct {
	Target      string      `json:"target"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Port        int         `json:"port"`
	BasePath    string      `json:"base_path"`
	AuthMode    string      `json:"auth_mode"`
	APIKey      string      `json:"api_key"`
	Headers     []string    `json:"headers"`
	AuthNote    string      `json:"auth_note"`
	Routes      []RouteSpec `json:"routes"`
}

// Response is returned by GET /api/endpoints.
type Response struct {
	GeneratedAt   string              `json:"generated_at"`
	KeysUpdatedAt string              `json:"keys_updated_at"`
	Models        []ModelEndpoint     `json:"models"`
	Proxy         ProxyEndpoint       `json:"proxy"`
	Defaults      status.DefaultsInfo `json:"defaults"`
}

// Handler serves authenticated runtime API endpoint documentation and hot key management.
type Handler struct {
	cfg      *config.Config
	checker  *status.Checker
	keyStore *keys.Store
	loras    *loras.Registry
}

// NewHandler constructs an endpoints Handler backed by runtime config, live status checker, and key store.
func NewHandler(cfg *config.Config, checker *status.Checker, keyStore *keys.Store) *Handler {
	return &Handler{
		cfg:      cfg,
		checker:  checker,
		keyStore: keyStore,
	}
}

// SetLoraRegistry 挂载动态 LoRA 注册中心以填充各底座可用 LoRA 清单。
func (h *Handler) SetLoraRegistry(r *loras.Registry) {
	h.loras = r
}

// HandleEndpoints serves GET /api/endpoints with strict no-store cache headers.
func (h *Handler) HandleEndpoints(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeNoStoreJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 GET 方法"})
		return
	}
	var live status.Response
	if h.checker != nil {
		live = h.checker.CheckAll(r.Context())
	}
	writeNoStoreJSON(w, http.StatusOK, h.buildResponse(live))
}

// HandleUpdateKey serves PUT /api/endpoints/keys for hot custom update or random regeneration.
func (h *Handler) HandleUpdateKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeNoStoreJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 PUT 方法"})
		return
	}
	var req struct {
		Target     string `json:"target"`
		APIKey     string `json:"api_key"`
		Regenerate bool   `json:"regenerate"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	if err := dec.Decode(&req); err != nil {
		writeNoStoreJSON(w, http.StatusBadRequest, map[string]any{"error": "请求 JSON 格式错误"})
		return
	}

	target := strings.ToLower(strings.TrimSpace(req.Target))
	var updated string
	var err error
	if req.Regenerate {
		updated, err = h.keyStore.Regenerate(target)
	} else {
		updated, err = h.keyStore.Set(target, req.APIKey)
	}
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, keys.ErrInvalidTarget) || errors.Is(err, keys.ErrInvalidKey) {
			code = http.StatusBadRequest
		}
		writeNoStoreJSON(w, code, map[string]any{"error": err.Error()})
		return
	}

	msg := "API Key 已持久化并立即热生效"
	if target == keys.TargetWebUI {
		msg = "WebUI 访问口令已更新并立即热生效（当前登录会话保持有效）"
	}
	writeNoStoreJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"target":     target,
		"api_key":    updated,
		"updated_at": h.keyStore.Snapshot().UpdatedAt,
		"message":    msg,
	})
}

func writeNoStoreJSON(w http.ResponseWriter, statusCode int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Vary", "Cookie, Authorization, X-Access-Key")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(payload)
}

func portFromBaseURL(rawURL string, fallback int) int {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err == nil && u.Port() != "" {
		if n, err := strconv.Atoi(u.Port()); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func portFromListenAddr(addr string, fallback int) int {
	if _, p, err := net.SplitHostPort(strings.TrimSpace(addr)); err == nil {
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func liveServiceIDForEndpoint(epID string) string {
	switch epID {
	case keys.TargetT2I:
		return "z_image"
	case keys.TargetI2I:
		return "qwen_edit"
	default:
		return epID
	}
}

func applyLiveStatus(ep *ModelEndpoint, live status.Response) {
	if live.Services == nil {
		return
	}
	st, ok := live.Services[liveServiceIDForEndpoint(ep.ID)]
	if !ok {
		return
	}
	ep.Online = st.Online
	if st.State != "" {
		ep.State = st.State
	}
	ep.LatencyMS = st.LatencyMS
	ep.Error = st.Error
	if len(st.Models) > 0 {
		ep.DetectedModels = append([]string(nil), st.Models...)
	}
	if st.Port > 0 {
		ep.Port = st.Port
	}
}

func nowRFC3339() string {
	return time.Now().Format(time.RFC3339)
}
