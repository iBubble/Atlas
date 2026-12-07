package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultNPU7PollInterval = 2 * time.Second
	maxDeferredVideoHistory = 120
	deferredVideoTTL        = 2 * time.Hour
)

type deferredVideoJob struct {
	ID          string
	UpstreamID  string
	Status      string // queued | forwarded | failed | canceled
	Error       string
	CreatedAt   int64
	UpdatedAt   time.Time
	SpoolPath   string
	ContentType string
	cancelWait  bool
}

type videoNPU7Coordinator struct {
	musicBaseURL string
	upstreamURL  string
	prefix       string
	spoolDir     string
	pollInterval time.Duration
	probeClient  *http.Client
	submitClient *http.Client

	mu      sync.Mutex
	jobs    map[string]*deferredVideoJob
	order   []string
	queueCh chan string
	stopCh  chan struct{}
	once    sync.Once
}

func newVideoNPU7Coordinator(musicBaseURL, upstreamBaseURL, prefix, spoolDir string) *videoNPU7Coordinator {
	mURL := strings.TrimRight(strings.TrimSpace(musicBaseURL), "/")
	if mURL == "" {
		return nil
	}
	sDir := strings.TrimSpace(spoolDir)
	if sDir == "" {
		sDir = filepath.Join(os.TempDir(), "srvor_deferred_video")
	}
	_ = os.MkdirAll(sDir, 0o755)
	c := &videoNPU7Coordinator{
		musicBaseURL: mURL,
		upstreamURL:  strings.TrimRight(strings.TrimSpace(upstreamBaseURL), "/"),
		prefix:       "/" + strings.Trim(prefix, "/"),
		spoolDir:     sDir,
		pollInterval: defaultNPU7PollInterval,
		probeClient:  &http.Client{Timeout: 1500 * time.Millisecond},
		submitClient: &http.Client{Timeout: 60 * time.Second},
		jobs:         make(map[string]*deferredVideoJob),
		queueCh:      make(chan string, 64),
		stopCh:       make(chan struct{}),
	}
	go c.workerLoop()
	return c
}

func (c *videoNPU7Coordinator) Close() {
	if c == nil {
		return
	}
	c.once.Do(func() {
		close(c.stopCh)
	})
}

func (c *videoNPU7Coordinator) isMusicNPU7Active(ctx context.Context) bool {
	if c == nil || c.musicBaseURL == "" {
		return false
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.musicBaseURL+"/v1/status", nil)
	if err != nil {
		return false
	}
	resp, err := c.probeClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var st struct {
		NPU7Active bool `json:"npu7_active"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&st); err != nil {
		return false
	}
	return st.NPU7Active
}

func (c *videoNPU7Coordinator) waitUntilMusicIdle(ctx context.Context) error {
	if !c.isMusicNPU7Active(ctx) {
		return nil
	}
	ticker := time.NewTicker(c.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if !c.isMusicNPU7Active(ctx) {
				return nil
			}
		}
	}
}

func (c *videoNPU7Coordinator) QueuedCount() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cnt := 0
	for _, j := range c.jobs {
		if j.Status == "queued" {
			cnt++
		}
	}
	return cnt
}

func (c *videoNPU7Coordinator) hasPendingLocked() bool {
	for _, j := range c.jobs {
		if j.Status == "queued" {
			return true
		}
	}
	return false
}

func newDeferredVideoID() string {
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("video_q_%d", time.Now().UnixNano())
	}
	return "video_q_" + hex.EncodeToString(buf[:])
}

func (c *videoNPU7Coordinator) Handle(w http.ResponseWriter, r *http.Request, subPath string, proxy *httputil.ReverseProxy) bool {
	if c == nil {
		return false
	}
	if r.Method == http.MethodPost && subPath == "/videos/sync" {
		if c.isMusicNPU7Active(r.Context()) {
			log.Printf("[INFO] [gateway] target=video path=%s 检测到 NPU 7 正在执行音乐任务，等待释放后转发", r.URL.Path)
			if err := c.waitUntilMusicIdle(r.Context()); err != nil {
				w.WriteHeader(499)
				return true
			}
		}
		return false
	}
	if r.Method == http.MethodPost && subPath == "/videos" {
		c.mu.Lock()
		hasPending := c.hasPendingLocked()
		c.mu.Unlock()
		if !hasPending && !c.isMusicNPU7Active(r.Context()) {
			return false
		}
		c.enqueueDeferredVideo(w, r)
		return true
	}
	if strings.HasPrefix(subPath, "/videos/") {
		rest := strings.TrimPrefix(subPath, "/videos/")
		id, tail, hasTail := strings.Cut(rest, "/")
		if id == "" || id == "sync" {
			return false
		}
		c.mu.Lock()
		job, ok := c.jobs[id]
		var snap deferredVideoJob
		if ok {
			snap = *job
		}
		c.mu.Unlock()
		if !ok {
			return false
		}
		if hasTail && tail != "content" {
			return false
		}
		if !hasTail && r.Method == http.MethodDelete {
			c.handleDeleteDeferred(w, r, snap, proxy)
			return true
		}
		if !hasTail && r.Method == http.MethodGet {
			c.handleGetDeferred(w, r, snap, proxy)
			return true
		}
		if hasTail && tail == "content" && r.Method == http.MethodGet {
			c.handleGetDeferredContent(w, r, snap, proxy)
			return true
		}
	}
	return false
}

func (c *videoNPU7Coordinator) enqueueDeferredVideo(w http.ResponseWriter, r *http.Request) {
	id := newDeferredVideoID()
	spoolPath := filepath.Join(c.spoolDir, id+".req")
	f, err := os.OpenFile(spoolPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "spool_error", "创建延迟视频队列缓存失败: "+err.Error())
		return
	}
	_, copyErr := io.Copy(f, r.Body)
	_ = f.Close()
	if copyErr != nil {
		_ = os.Remove(spoolPath)
		var maxBytesErr *http.MaxBytesError
		if errors.As(copyErr, &maxBytesErr) {
			writeRequestTooLargeError(w, "MiniMax-H3", maxBytesErr.Limit)
			return
		}
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request", "读取视频请求体失败: "+copyErr.Error())
		return
	}

	now := time.Now()
	job := &deferredVideoJob{
		ID:          id,
		Status:      "queued",
		CreatedAt:   now.Unix(),
		UpdatedAt:   now,
		SpoolPath:   spoolPath,
		ContentType: r.Header.Get("Content-Type"),
	}
	c.mu.Lock()
	c.pruneLocked(now)
	c.jobs[id] = job
	c.order = append(c.order, id)
	c.mu.Unlock()

	select {
	case c.queueCh <- id:
	default:
		c.mu.Lock()
		delete(c.jobs, id)
		c.mu.Unlock()
		_ = os.Remove(spoolPath)
		writeOpenAIError(w, http.StatusServiceUnavailable, "queue_full", "延迟视频队列已满，请稍后再试")
		return
	}
	log.Printf("[INFO] [gateway] target=video id=%s 因 NPU 7 音乐占用进入延迟转发队列", id)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(deferredJobJSON(job))
}

func deferredJobJSON(job *deferredVideoJob) map[string]any {
	out := map[string]any{
		"id":                 job.ID,
		"object":             "video",
		"model":              "MiniMax-H3",
		"status":             job.Status,
		"progress":           0,
		"created_at":         job.CreatedAt,
		"srvor_queue_reason": "waiting_for_npu7_music",
	}
	if job.Error != "" {
		out["error"] = map[string]any{
			"code":    "deferred_submit_failed",
			"message": job.Error,
		}
	}
	return out
}


func (c *videoNPU7Coordinator) handleGetDeferred(w http.ResponseWriter, r *http.Request, snap deferredVideoJob, _ *httputil.ReverseProxy) {
	if snap.UpstreamID == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(deferredJobJSON(&snap))
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet,
		c.upstreamURL+"/v1/videos/"+url.PathEscape(snap.UpstreamID), nil)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "upstream_unavailable", err.Error())
		return
	}
	resp, err := c.submitClient.Do(req)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "upstream_unavailable", "查询上游视频状态失败: "+err.Error())
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "upstream_unavailable", "读取上游视频状态失败: "+err.Error())
		return
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil && obj != nil {
		obj["id"] = snap.ID
		if encoded, err := json.Marshal(obj); err == nil {
			raw = encoded
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(raw)
}

func (c *videoNPU7Coordinator) handleGetDeferredContent(w http.ResponseWriter, r *http.Request, snap deferredVideoJob, proxy *httputil.ReverseProxy) {
	if snap.UpstreamID == "" {
		msg := "任务正在等待 NPU 7 音乐任务释放，尚无成片视频"
		if snap.Error != "" {
			msg = snap.Error
		}
		writeOpenAIError(w, http.StatusConflict, "video_not_ready", msg)
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = c.prefix + "/videos/" + url.PathEscape(snap.UpstreamID) + "/content"
	r2.URL.RawPath = ""
	proxy.ServeHTTP(w, r2)
}

func (c *videoNPU7Coordinator) handleDeleteDeferred(w http.ResponseWriter, r *http.Request, snap deferredVideoJob, _ *httputil.ReverseProxy) {
	if snap.UpstreamID == "" {
		var spoolToRemove string
		c.mu.Lock()
		if j, ok := c.jobs[snap.ID]; ok && j.UpstreamID == "" {
			j.cancelWait = true
			if j.Status == "queued" {
				j.Status = "canceled"
				j.Error = "任务在排队等待 NPU 7 期间已取消"
				j.UpdatedAt = time.Now()
			}
			spoolToRemove = j.SpoolPath
			j.SpoolPath = ""
		}
		c.mu.Unlock()
		if spoolToRemove != "" {
			_ = os.Remove(spoolToRemove)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      snap.ID,
			"deleted": true,
			"status":  "canceled",
		})
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodDelete,
		c.upstreamURL+"/v1/videos/"+url.PathEscape(snap.UpstreamID), nil)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "upstream_unavailable", err.Error())
		return
	}
	resp, err := c.submitClient.Do(req)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "upstream_unavailable", "取消上游视频任务失败: "+err.Error())
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	c.mu.Lock()
	if j, ok := c.jobs[snap.ID]; ok {
		j.Status = "canceled"
		j.UpdatedAt = time.Now()
	}
	c.mu.Unlock()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(raw)
}

func (c *videoNPU7Coordinator) workerLoop() {
	for {
		select {
		case <-c.stopCh:
			return
		case id := <-c.queueCh:
			c.processDeferredJob(id)
		}
	}
}

func (c *videoNPU7Coordinator) isJobCanceled(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	j, ok := c.jobs[id]
	return !ok || j.cancelWait || j.Status == "canceled"
}

func (c *videoNPU7Coordinator) waitJobTurn(id string) bool {
	for {
		if c.isJobCanceled(id) {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		active := c.isMusicNPU7Active(ctx)
		cancel()
		if !active {
			return true
		}
		select {
		case <-c.stopCh:
			return false
		case <-time.After(c.pollInterval):
		}
	}
}

func (c *videoNPU7Coordinator) processDeferredJob(id string) {
	if !c.waitJobTurn(id) {
		return
	}
	c.mu.Lock()
	job, ok := c.jobs[id]
	if !ok || job.cancelWait || job.Status != "queued" || job.SpoolPath == "" {
		c.mu.Unlock()
		return
	}
	spoolPath := job.SpoolPath
	ct := job.ContentType
	c.mu.Unlock()

	defer func() {
		if spoolPath != "" {
			_ = os.Remove(spoolPath)
		}
	}()

	f, err := os.Open(spoolPath)
	if err != nil {
		c.failDeferredJob(id, "读取延迟视频缓存失败: "+err.Error())
		return
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, c.upstreamURL+"/v1/videos", f)
	if err != nil {
		_ = f.Close()
		c.failDeferredJob(id, err.Error())
		return
	}
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	resp, err := c.submitClient.Do(req)
	_ = f.Close()
	if err != nil {
		c.failDeferredJob(id, "转发视频任务至 MiniMax-H3 失败: "+err.Error())
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 400 {
			msg = msg[:400]
		}
		c.failDeferredJob(id, fmt.Sprintf("MiniMax-H3 返回 %d: %s", resp.StatusCode, msg))
		return
	}
	var upObj struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &upObj); err != nil || strings.TrimSpace(upObj.ID) == "" {
		c.failDeferredJob(id, "解析 MiniMax-H3 返回的 video_id 失败")
		return
	}

	c.mu.Lock()
	if j, exists := c.jobs[id]; exists {
		j.UpstreamID = strings.TrimSpace(upObj.ID)
		j.Status = "forwarded"
		j.SpoolPath = ""
		j.UpdatedAt = time.Now()
	}
	c.mu.Unlock()
	log.Printf("[INFO] [gateway] target=video id=%s 已由延迟队列转发至上游 upstream_id=%s", id, upObj.ID)
}

func (c *videoNPU7Coordinator) failDeferredJob(id, msg string) {
	c.mu.Lock()
	if j, ok := c.jobs[id]; ok {
		j.Status = "failed"
		j.Error = msg
		j.SpoolPath = ""
		j.UpdatedAt = time.Now()
	}
	c.mu.Unlock()
	log.Printf("[WARN] [gateway] target=video id=%s 延迟转发失败: %s", id, msg)
}

func (c *videoNPU7Coordinator) pruneLocked(now time.Time) {
	kept := make([]string, 0, len(c.order))
	for _, oid := range c.order {
		j, ok := c.jobs[oid]
		if !ok {
			continue
		}
		if j.Status != "queued" && now.Sub(j.UpdatedAt) > deferredVideoTTL {
			if j.SpoolPath != "" {
				_ = os.Remove(j.SpoolPath)
			}
			delete(c.jobs, oid)
			continue
		}
		kept = append(kept, oid)
	}
	c.order = kept
	for len(c.order) > maxDeferredVideoHistory {
		dropped := false
		for idx, oid := range c.order {
			if j, ok := c.jobs[oid]; ok && j.Status != "queued" {
				if j.SpoolPath != "" {
					_ = os.Remove(j.SpoolPath)
				}
				delete(c.jobs, oid)
				c.order = append(c.order[:idx], c.order[idx+1:]...)
				dropped = true
				break
			}
		}
		if !dropped {
			break
		}
	}
}
