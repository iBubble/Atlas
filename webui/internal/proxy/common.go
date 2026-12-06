package proxy

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func writeJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func readUpstreamError(r io.Reader, statusCode int) string {
	raw, _ := io.ReadAll(io.LimitReader(r, 8192))
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return fmt.Sprintf("上游模型服务返回 HTTP %d", statusCode)
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		if detail, ok := obj["detail"].(string); ok && detail != "" {
			return fmt.Sprintf("上游错误 (HTTP %d): %s", statusCode, detail)
		}
		if errObj, ok := obj["error"].(map[string]any); ok {
			if msg, ok := errObj["message"].(string); ok && msg != "" {
				return fmt.Sprintf("上游错误 (HTTP %d): %s", statusCode, msg)
			}
		}
		if msg, ok := obj["message"].(string); ok && msg != "" {
			return fmt.Sprintf("上游错误 (HTTP %d): %s", statusCode, msg)
		}
	}
	if len(text) > 500 {
		text = text[:500] + "..."
	}
	return fmt.Sprintf("上游错误 (HTTP %d): %s", statusCode, text)
}

func makeFilename(prefix, ext string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	ext = strings.TrimPrefix(strings.ToLower(ext), ".")
	if ext == "" {
		ext = "bin"
	}
	return fmt.Sprintf("%s_%s_%s.%s", prefix, time.Now().Format("20060102_150405"), hex.EncodeToString(b[:]), ext)
}

func sanitizeImageExt(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "jpg", "jpeg":
		return "jpeg"
	case "webp":
		return "webp"
	default:
		return "png"
	}
}

func randomSeedString() string {
	n, err := rand.Int(rand.Reader, big.NewInt(2147483647))
	if err != nil {
		return strconv.FormatInt((time.Now().UnixNano()%2147483646)+1, 10)
	}
	return strconv.FormatInt(n.Int64()+1, 10)
}

func parseBoolForm(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// newUpstreamHTTPClient creates an HTTP client whose request Timeout is 0 (unlimited) when timeout <= 0,
// while bounding TCP dial to 10s so offline local backends fail fast.
func newUpstreamHTTPClient(timeout time.Duration) *http.Client {
	if timeout < 0 {
		timeout = 0
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:     (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConns:    32,
			IdleConnTimeout: 90 * time.Second,
		},
	}
}
