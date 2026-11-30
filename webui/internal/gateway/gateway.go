package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"time"

	"srvor-webui/internal/keys"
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

// ModelGateway authenticates incoming API keys and proxies requests to the model backend /v1/* endpoints.
type ModelGateway struct {
	cfg      ModelRouteConfig
	keyStore *keys.Store
	upstream *url.URL
	proxy    *httputil.ReverseProxy
	expander *promptexpand.Expander
}

// SetPromptExpander attaches a shared Qwen3.8 prompt expander for /v1/image/images/generations auto-expansion.
func (g *ModelGateway) SetPromptExpander(e *promptexpand.Expander) {
	g.expander = e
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
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: cfg.RespTimeout,
	}

	g := &ModelGateway{
		cfg:      cfg,
		keyStore: store,
		upstream: up,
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
			if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
				resp.Header.Set("Cache-Control", "no-cache, no-transform")
				resp.Header.Set("X-Accel-Buffering", "no")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, proxyErr error) {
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

	if g.cfg.MaxBodyBytes > 0 && r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, g.cfg.MaxBodyBytes)
	}
	if g.cfg.Target == keys.TargetImage && g.expander != nil && r.Method == http.MethodPost && subPath == "/images/generations" {
		if expanded := g.maybeExpandImageJSON(w, r); expanded {
			w.Header().Set("X-Prompt-Expanded", "true")
		}
	}
	if g.cfg.Target == keys.TargetT2I && r.Method == http.MethodPost && subPath == "/images/generations" {
		g.ensureZImageDefaults(r)
	}
	g.proxy.ServeHTTP(w, r)
}

// ensureZImageDefaults injects Z-Image-Turbo safe defaults (steps=9, guidance_scale=0.0) when omitted.
func (g *ModelGateway) ensureZImageDefaults(r *http.Request) {
	if r.Body == nil || !strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return
	}
	changed := false
	if v, ok := payload["num_inference_steps"]; !ok || v == nil {
		payload["num_inference_steps"] = 9
		changed = true
	}
	if v, ok := payload["guidance_scale"]; !ok || v == nil {
		payload["guidance_scale"] = 0.0
		changed = true
	}
	if changed {
		if encoded, err := json.Marshal(payload); err == nil {
			r.Body = io.NopCloser(bytes.NewReader(encoded))
			r.ContentLength = int64(len(encoded))
			r.Header.Del("Content-Length")
			return
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
}

func (g *ModelGateway) maybeExpandImageJSON(_ http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil || !strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return false
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return false
	}

	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return false
	}

	disableExpand := false
	hasExpandKey := false
	if v, exists := payload["prompt_expand"]; exists {
		hasExpandKey = true
		if b, ok := v.(bool); ok && !b {
			disableExpand = true
		}
		delete(payload, "prompt_expand")
	}

	promptStr, _ := payload["prompt"].(string)
	didExpand := false
	if !disableExpand && promptexpand.NeedsAutoExpand(promptStr) {
		if expanded, _, err := g.expander.Expand(r.Context(), promptStr, "image_t2i", 0); err == nil && expanded != "" {
			payload["prompt"] = expanded
			if _, hasSeed := payload["seed"]; !hasSeed || payload["seed"] == nil {
				payload["seed"] = promptexpand.RandomSeed()
			}
			didExpand = true
		}
	}

	if didExpand || hasExpandKey {
		encoded, err := json.Marshal(payload)
		if err == nil {
			r.Body = io.NopCloser(bytes.NewReader(encoded))
			r.ContentLength = int64(len(encoded))
			r.Header.Del("Content-Length")
			return didExpand
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return false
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
