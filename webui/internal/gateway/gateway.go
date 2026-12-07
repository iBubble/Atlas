package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"srvor-webui/internal/keys"
	"srvor-webui/internal/loras"
	"srvor-webui/internal/promptexpand"
)

// ModelRouteConfig configures an authenticated OpenAI-compatible reverse proxy prefix for one model backend.
type ModelRouteConfig struct {
	Target       string
	DisplayName  string
	Prefix       string
	UpstreamBase string
	RespTimeout  time.Duration
	MaxBodyBytes int64
}

type gatewayContextKey struct{}

var reqStartTimeKey = gatewayContextKey{}

// ModelGateway authenticates incoming API keys and proxies requests to the model backend /v1/* endpoints.
type ModelGateway struct {
	cfg        ModelRouteConfig
	keyStore   *keys.Store
	upstream   *url.URL
	proxy      *httputil.ReverseProxy
	expander   *promptexpand.Expander
	loras      atomic.Pointer[loras.Registry]
	llmCtx     *contextWindowCache
	videoCoord *videoNPU7Coordinator
	inflight   atomic.Int64
}

// Target 返回该网关绑定的模型目标标识（llm/t2i/i2i/image/video/music）。
func (g *ModelGateway) Target() string {
	if g == nil {
		return ""
	}
	return g.cfg.Target
}

// Inflight 返回当前通过开放 API 网关进行中的推理请求数（不含 /models 与 /loras 只读查询）。
func (g *ModelGateway) Inflight() int64 {
	if g == nil {
		return 0
	}
	return g.inflight.Load()
}

// SetPromptExpander attaches a shared Qwen3.8 prompt expander for /v1/image/images/generations auto-expansion.
func (g *ModelGateway) SetPromptExpander(e *promptexpand.Expander) {
	g.expander = e
}

// SetLoraRegistry 挂载动态 LoRA 注册中心，用于查询 /loras、/models 注入与请求体快捷补全。
func (g *ModelGateway) SetLoraRegistry(r *loras.Registry) {
	g.loras.Store(r)
}

// EnableNPU7MusicMutex 为视频网关启用 NPU 7 音乐避让协调器（发现音乐推理时自动延迟排队/等待释放）。
func (g *ModelGateway) EnableNPU7MusicMutex(musicBaseURL, spoolDir string) {
	if g == nil || g.cfg.Target != keys.TargetVideo {
		return
	}
	if g.videoCoord != nil {
		g.videoCoord.Close()
	}
	g.videoCoord = newVideoNPU7Coordinator(musicBaseURL, g.upstream.String(), g.cfg.Prefix, spoolDir)
}

// QueuedCount 返回延迟等待队列中的视频任务数量。
func (g *ModelGateway) QueuedCount() int {
	if g == nil || g.videoCoord == nil {
		return 0
	}
	return g.videoCoord.QueuedCount()
}

// NewModelGateway constructs a streaming-friendly authenticated reverse proxy for one model service.
func NewModelGateway(cfg ModelRouteConfig, store *keys.Store) (*ModelGateway, error) {
	up, err := url.Parse(strings.TrimRight(strings.TrimSpace(cfg.UpstreamBase), "/"))
	if err != nil || up.Scheme == "" || up.Host == "" {
		return nil, fmt.Errorf("invalid upstream base url %q", cfg.UpstreamBase)
	}
	cfg.Prefix = "/" + strings.Trim(cfg.Prefix, "/")

	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: cfg.RespTimeout,
	}

	g := &ModelGateway{
		cfg:      cfg,
		keyStore: store,
		upstream: up,
		llmCtx:   newContextWindowCache(),
	}
	g.proxy = &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			subPath := stripPrefixClean(pr.In.URL.Path, cfg.Prefix)
			pr.SetURL(up)
			pr.Out.Host = up.Host
			pr.Out.URL.Path = "/v1" + subPath
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("X-API-Key")
			pr.Out.Header.Del("X-Access-Key")
			pr.Out.Header.Del("Cookie")
		},
		ModifyResponse: func(resp *http.Response) error {
			if reg := g.loras.Load(); reg != nil && supportsLoras(cfg.Target) &&
				resp.StatusCode == http.StatusOK && resp.Request != nil &&
				resp.Request.Method == http.MethodGet && resp.Request.URL.Path == "/v1/models" {
				injectAvailableLorasResponse(resp, reg, cfg.Target)
			}
			if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
				resp.Header.Set("Cache-Control", "no-cache, no-transform")
				resp.Header.Set("X-Accel-Buffering", "no")
			}
			if resp.Request != nil && (resp.StatusCode >= http.StatusBadRequest || (cfg.Target == keys.TargetVideo && resp.Request.Method == http.MethodPost)) {
				elapsed := requestElapsed(resp.Request.Context())
				level := "INFO"
				if resp.StatusCode >= http.StatusBadRequest {
					level = "WARN"
				}
				log.Printf("[%s] [gateway] target=%s method=%s path=%s status=%d content_length=%d elapsed=%s",
					level, cfg.Target, resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, resp.Request.ContentLength, elapsed.Round(time.Millisecond))
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, proxyErr error) {
			elapsed := requestElapsed(r.Context())
			var maxBytesErr *http.MaxBytesError
			if errors.As(proxyErr, &maxBytesErr) {
				log.Printf("[WARN] [gateway] target=%s method=%s path=%s status=413 content_length=%d limit_bytes=%d elapsed=%s err=%v",
					cfg.Target, r.Method, r.URL.Path, r.ContentLength, maxBytesErr.Limit, elapsed.Round(time.Millisecond), proxyErr)
				writeRequestTooLargeError(w, cfg.DisplayName, maxBytesErr.Limit)
				return
			}
			if errors.Is(proxyErr, context.Canceled) || errors.Is(r.Context().Err(), context.Canceled) {
				log.Printf("[WARN] [gateway] target=%s method=%s path=%s status=499 client_disconnected=true content_length=%d elapsed=%s err=%v",
					cfg.Target, r.Method, r.URL.Path, r.ContentLength, elapsed.Round(time.Millisecond), proxyErr)
				w.WriteHeader(499)
				return
			}
			log.Printf("[ERROR] [gateway] target=%s method=%s path=%s status=502 content_length=%d elapsed=%s err=%v",
				cfg.Target, r.Method, r.URL.Path, r.ContentLength, elapsed.Round(time.Millisecond), proxyErr)
			writeOpenAIError(w, http.StatusBadGateway, "upstream_unavailable",
				fmt.Sprintf("无法连接 %s 后端服务（可能正在启动、部署或离线）: %v", cfg.DisplayName, proxyErr))
		},
	}
	return g, nil
}

// ServeHTTP verifies API key and path safety before proxying to the backend service.
func (g *ModelGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if hasUnsafePath(r.URL.Path) || hasUnsafePath(r.URL.RawPath) {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_path", "非法请求路径")
		return
	}

	candidate, ok := extractAPIKey(r)
	if !ok || !g.keyStore.Verify(g.cfg.Target, candidate) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="srvor-api"`)
		w.Header().Set("Cache-Control", "no-store")
		writeOpenAIError(w, http.StatusUnauthorized, "invalid_api_key",
			fmt.Sprintf("Invalid API key provided for %s. Provide a valid Authorization: Bearer <key> or X-API-Key header.", g.cfg.DisplayName))
		return
	}

	subPath := stripPrefixClean(r.URL.Path, g.cfg.Prefix)
	if subPath == "" || subPath == "/" {
		writeOpenAIError(w, http.StatusNotFound, "not_found", "请指定具体的 OpenAI 接口路径，例如 /models 或 /chat/completions")
		return
	}

	r = r.WithContext(context.WithValue(r.Context(), reqStartTimeKey, time.Now()))
	if g.rejectUnsupportedEndpoint(w, r, subPath) {
		return
	}
	if r.Method == http.MethodGet && subPath == "/loras" && supportsLoras(g.cfg.Target) {
		g.handleListLoras(w)
		return
	}

	if g.cfg.MaxBodyBytes > 0 {
		if r.ContentLength > g.cfg.MaxBodyBytes {
			log.Printf("[WARN] [gateway] target=%s method=%s path=%s status=413 content_length=%d limit_bytes=%d",
				g.cfg.Target, r.Method, r.URL.Path, r.ContentLength, g.cfg.MaxBodyBytes)
			writeRequestTooLargeError(w, g.cfg.DisplayName, g.cfg.MaxBodyBytes)
			return
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, g.cfg.MaxBodyBytes)
		}
	}
	if g.cfg.Target == keys.TargetLLM && r.Method == http.MethodPost && (subPath == "/chat/completions" || subPath == "/completions") {
		if g.normalizeLLMChatRequest(r) {
			w.Header().Set("X-Gateway-Compat", "llm-params-adjusted")
		}
	}
	if g.cfg.Target == keys.TargetImage && r.Method == http.MethodPost && subPath == "/images/generations" {
		if expanded := g.prepareImageGenerationJSON(r); expanded {
			w.Header().Set("X-Prompt-Expanded", "true")
		}
	}
	if g.cfg.Target == keys.TargetT2I && r.Method == http.MethodPost && subPath == "/images/generations" {
		g.prepareT2IGenerationJSON(r)
	}
	isMetadataRead := isGatewayReadOnlyPath(g.cfg.Target, r.Method, subPath)
	if !isMetadataRead {
		g.inflight.Add(1)
		defer g.inflight.Add(-1)
	}
	if g.videoCoord != nil && g.videoCoord.Handle(w, r, subPath, g.proxy) {
		return
	}
	g.proxy.ServeHTTP(w, r)
}

func isGatewayReadOnlyPath(target, method, subPath string) bool {
	if method == http.MethodGet && (subPath == "/models" || subPath == "/loras") {
		return true
	}
	if target == keys.TargetMusic && method == http.MethodGet {
		if subPath == "/status" || subPath == "/queue" || subPath == "/tasks" || strings.HasPrefix(subPath, "/tasks/") {
			return true
		}
	}
	if target == keys.TargetVideo && method == http.MethodGet {
		if subPath == "/videos" || strings.HasPrefix(subPath, "/videos/") {
			return true
		}
	}
	return false
}

func (g *ModelGateway) mutateJSONPayload(r *http.Request, fn func(payload map[string]any) bool) {
	if r.Body == nil || !strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return
	}
	if fn(payload) {
		if encoded, err := json.Marshal(payload); err == nil {
			r.Body = io.NopCloser(bytes.NewReader(encoded))
			r.ContentLength = int64(len(encoded))
			r.Header.Del("Content-Length")
			return
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
}

// prepareT2IGenerationJSON 为 Z-Image-Turbo 补齐默认步数/引导系数，并自动解析快捷 LoRA 参数。
func (g *ModelGateway) prepareT2IGenerationJSON(r *http.Request) {
	g.mutateJSONPayload(r, func(payload map[string]any) bool {
		changed := false
		if v, ok := payload["num_inference_steps"]; !ok || v == nil {
			payload["num_inference_steps"] = 9
			changed = true
		}
		if v, ok := payload["guidance_scale"]; !ok || v == nil {
			payload["guidance_scale"] = 0.0
			changed = true
		}
		if g.resolveGatewayLoraInPayload(payload) {
			changed = true
		}
		return changed
	})
}

func (g *ModelGateway) prepareImageGenerationJSON(r *http.Request) bool {
	didExpand := false
	g.mutateJSONPayload(r, func(payload map[string]any) bool {
		changed := false
		if g.expander != nil {
			disableExpand := false
			if v, exists := payload["prompt_expand"]; exists {
				changed = true
				if b, ok := v.(bool); ok && !b {
					disableExpand = true
				}
				delete(payload, "prompt_expand")
			}
			promptStr, _ := payload["prompt"].(string)
			if !disableExpand && promptexpand.NeedsAutoExpand(promptStr) {
				if expanded, _, err := g.expander.Expand(r.Context(), promptStr, "image_t2i", 0); err == nil && expanded != "" {
					payload["prompt"] = expanded
					if _, hasSeed := payload["seed"]; !hasSeed || payload["seed"] == nil {
						payload["seed"] = promptexpand.RandomSeed()
					}
					didExpand = true
					changed = true
				}
			}
		}
		if g.resolveGatewayLoraInPayload(payload) {
			changed = true
		}
		return changed
	})
	return didExpand
}

func (g *ModelGateway) resolveGatewayLoraInPayload(payload map[string]any) bool {
	reg := g.loras.Load()
	if reg == nil {
		return false
	}
	loraMap, ok := payload["lora"].(map[string]any)
	if !ok || loraMap == nil {
		return false
	}
	if firstNonEmptyStringField(loraMap, "local_path", "path", "lora_path") != "" {
		return false
	}
	candidate := firstNonEmptyStringField(loraMap, "id", "name", "lora_name")
	if candidate == "" {
		return false
	}
	spec, found := reg.Resolve(g.cfg.Target, candidate)
	if !found {
		return false
	}
	loraMap["local_path"] = loras.EffectiveLocalPath(spec)
	loraMap["name"] = spec.ID
	if loraMap["scale"] == nil {
		loraMap["scale"] = spec.RecommendedScale
	}
	return true
}

func firstNonEmptyStringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func extractAPIKey(r *http.Request) (string, bool) {
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); authz != "" {
		if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
			token := strings.TrimSpace(authz[7:])
			return token, token != ""
		}
		return "", false
	}
	if key := strings.TrimSpace(r.Header.Get("X-API-Key")); key != "" {
		return key, true
	}
	return "", false
}

func hasUnsafePath(p string) bool {
	if p == "" {
		return false
	}
	lower := strings.ToLower(p)
	if strings.Contains(lower, "\\") || strings.Contains(lower, "\x00") || strings.Contains(lower, "%00") || strings.Contains(lower, "%2e%2e") {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func stripPrefixClean(fullPath, prefix string) string {
	rest := strings.TrimPrefix(fullPath, prefix)
	if rest == "" || rest == "/" {
		return ""
	}
	if !strings.HasPrefix(rest, "/") {
		rest = "/" + rest
	}
	cleaned := path.Clean(rest)
	for cleaned == "/v1" || strings.HasPrefix(cleaned, "/v1/") {
		if cleaned == "/v1" {
			return ""
		}
		cleaned = strings.TrimPrefix(cleaned, "/v1")
	}
	if cleaned == "" || cleaned == "/" {
		return ""
	}
	return cleaned
}

func (g *ModelGateway) rejectUnsupportedEndpoint(w http.ResponseWriter, r *http.Request, subPath string) bool {
	if g.cfg.Target == keys.TargetVideo && (subPath == "/chat/completions" || subPath == "/completions") {
		log.Printf("[WARN] [gateway] target=%s method=%s path=%s status=400 reason=unsupported_endpoint",
			g.cfg.Target, r.Method, r.URL.Path)
		writeOpenAIError(w, http.StatusBadRequest, "unsupported_endpoint",
			"MiniMax-H3 是音视频生成模型，不支持 /chat/completions 接口。请改用 multipart/form-data 视频接口：POST /v1/video/videos（异步推荐，配套 GET /v1/video/videos/{video_id} 与 /content）或 POST /v1/video/videos/sync（同步直接返回 MP4）。")
		return true
	}
	return false
}

func requestElapsed(ctx context.Context) time.Duration {
	if started, ok := ctx.Value(reqStartTimeKey).(time.Time); ok && !started.IsZero() {
		return time.Since(started)
	}
	return 0
}

func writeRequestTooLargeError(w http.ResponseWriter, displayName string, limitBytes int64) {
	writeOpenAIError(w, http.StatusRequestEntityTooLarge, "request_too_large",
		fmt.Sprintf("请求体超过 %s 网关大小上限（最大 %d MB），请压缩参考素材或分段上传。", displayName, limitBytes>>20))
}

func writeOpenAIError(w http.ResponseWriter, statusCode int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": message,
			"type":    "invalid_request_error",
			"param":   nil,
			"code":    code,
		},
	})
}

func supportsLoras(target string) bool {
	switch target {
	case keys.TargetT2I, keys.TargetI2I, keys.TargetImage, keys.TargetVideo:
		return true
	default:
		return false
	}
}

func (g *ModelGateway) handleListLoras(w http.ResponseWriter) {
	specs := []loras.LoraSpec{}
	if reg := g.loras.Load(); reg != nil {
		if list, _ := reg.List(g.cfg.Target); list != nil {
			specs = list
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"target": g.cfg.Target,
		"model":  g.cfg.DisplayName,
		"data":   specs,
	})
}

const maxGatewayModelsBodyBytes = 1 << 20

type joinedReadCloser struct {
	io.Reader
	io.Closer
}

func injectAvailableLorasResponse(resp *http.Response, reg *loras.Registry, target string) {
	if resp == nil || resp.Body == nil || reg == nil {
		return
	}
	ce := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if ce != "" && ce != "identity" {
		return
	}
	origBody := resp.Body
	raw, err := io.ReadAll(io.LimitReader(origBody, maxGatewayModelsBodyBytes+1))
	if err != nil || len(raw) > maxGatewayModelsBodyBytes {
		resp.Body = joinedReadCloser{Reader: io.MultiReader(bytes.NewReader(raw), origBody), Closer: origBody}
		return
	}
	_ = origBody.Close()

	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil && obj != nil {
		specs, _ := reg.List(target)
		if specs == nil {
			specs = []loras.LoraSpec{}
		}
		obj["available_loras"] = specs
		if encoded, err := json.Marshal(obj); err == nil {
			resp.Body = io.NopCloser(bytes.NewReader(encoded))
			resp.ContentLength = int64(len(encoded))
			resp.Header.Set("Content-Length", strconv.Itoa(len(encoded)))
			resp.Header.Del("Transfer-Encoding")
			return
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
}
