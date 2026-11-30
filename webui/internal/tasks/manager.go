package tasks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusCanceled  = "canceled"
	maxStoredTasks  = 120
)

// Task represents an asynchronous generation job (image or video).
type Task struct {
	ID             string         `json:"id"`
	Kind           string         `json:"kind"`
	Status         string         `json:"status"`
	Prompt         string         `json:"prompt"`
	Params         map[string]any `json:"params,omitempty"`
	Result         map[string]any `json:"result,omitempty"`
	Error          string         `json:"error,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
	StartedAt      *time.Time     `json:"started_at,omitempty"`
	FinishedAt     *time.Time     `json:"finished_at,omitempty"`
	ElapsedMS      int64          `json:"elapsed_ms"`
	Stage          string         `json:"stage"`
	StageLabel     string         `json:"stage_label"`
	Progress       int            `json:"progress"`
	Step           int            `json:"step"`
	TotalSteps     int            `json:"total_steps"`
	StepRate       string         `json:"step_rate,omitempty"`
	ETASeconds     int            `json:"eta_seconds"`
	ElapsedSeconds int            `json:"elapsed_seconds"`
	QueuePosition  int            `json:"queue_position"`
	ProgressDetail string         `json:"progress_detail,omitempty"`

	logPath           string
	logOffset         int64
	lastStepKey       string
	lastStepAt        time.Time
	lastRawETA        int
	lastHasETA        bool
	customStage       string
	customLabel       string
	customDetail      string
	customProgress    int
	diffuseStartedAt  time.Time
	prevStep          int
	prevStepElapsed   int
	heavyStepSec      float64
	etaAnchor         int
	etaAnchorAt       time.Time
	etaAnchorSet      bool
	decodingStartedAt time.Time
}

type taskIDCtxKey struct{}

// TaskIDFromContext extracts the current task ID from a Runner context.
func TaskIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(taskIDCtxKey{}).(string)
	return id
}

// Runner executes a submitted task and returns structured result data.
type Runner func(ctx context.Context) (map[string]any, error)

// FileDeleter removes a persisted media file and its metadata from gallery storage.
type FileDeleter func(mediaType, filename string) error

// Manager tracks asynchronous generation tasks with per-kind or shared-group concurrency control.
type Manager struct {
	mu          sync.RWMutex
	tasks       map[string]*Task
	cancels     map[string]context.CancelFunc
	sems        map[string]chan struct{}
	semGroups   map[string]string
	logsDir     string
	logFiles    map[string]string
	fileDeleter FileDeleter
	nowFn       func() time.Time
}

// NewManager creates a task manager with per-kind concurrency limits (default 1 per NPU service).
func NewManager(concurrency map[string]int) *Manager {
	sems := make(map[string]chan struct{}, len(concurrency))
	for k, n := range concurrency {
		if n < 1 {
			n = 1
		}
		sems[k] = make(chan struct{}, n)
	}
	return &Manager{
		tasks:     make(map[string]*Task),
		cancels:   make(map[string]context.CancelFunc),
		sems:      sems,
		semGroups: make(map[string]string),
		logFiles:  make(map[string]string),
		nowFn:     time.Now,
	}
}

// BindConcurrencyGroup assigns multiple task kinds to share one semaphore (e.g. NPU 5 serial mutex).
func (m *Manager) BindConcurrencyGroup(group string, limit int, kinds ...string) {
	if limit < 1 {
		limit = 1
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sems[group]; !ok {
		m.sems[group] = make(chan struct{}, limit)
	}
	for _, k := range kinds {
		k = strings.TrimSpace(k)
		if k != "" {
			m.semGroups[k] = group
		}
	}
}

func (m *Manager) semKeyLocked(kind string) string {
	if g, ok := m.semGroups[kind]; ok && g != "" {
		return g
	}
	return kind
}

// HasActiveKinds returns true if any task matching one of kinds is currently queued or running.
func (m *Manager) HasActiveKinds(kinds ...string) bool {
	if len(kinds) == 0 {
		return false
	}
	want := make(map[string]struct{}, len(kinds))
	for _, k := range kinds {
		want[k] = struct{}{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, t := range m.tasks {
		if _, ok := want[t.Kind]; !ok {
			continue
		}
		if t.Status == StatusQueued || t.Status == StatusRunning {
			return true
		}
	}
	return false
}

// SetLogsDir configures the directory containing engine logs (h3_image.log, h3_video.log).
func (m *Manager) SetLogsDir(dir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logsDir = strings.TrimSpace(dir)
}

// SetLogFile overrides the log file path for a specific task kind (primarily for tests).
func (m *Manager) SetLogFile(kind, path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logFiles[kind] = strings.TrimSpace(path)
}

// SetFileDeleter registers a safe callback invoked when deleting a finished task with delete_file=1.
func (m *Manager) SetFileDeleter(fn FileDeleter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fileDeleter = fn
}

func (m *Manager) resolveLogPathLocked(kind string) string {
	if p, ok := m.logFiles[kind]; ok && p != "" {
		return p
	}
	if m.logsDir == "" {
		return ""
	}
	switch kind {
	case "z_image":
		return filepath.Join(m.logsDir, "z_image.log")
	case "qwen_edit":
		return filepath.Join(m.logsDir, "qwen_edit.log")
	case "image":
		return filepath.Join(m.logsDir, "h3_image.log")
	case "video":
		return filepath.Join(m.logsDir, "h3_video.log")
	default:
		return ""
	}
}

func (m *Manager) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

// Submit registers a task and schedules execution in a background goroutine.
func (m *Manager) Submit(kind, prompt string, params map[string]any, timeout time.Duration, fn Runner) *Task {
	id := newTaskID(kind)
	now := m.now()
	t := &Task{
		ID:         id,
		Kind:       kind,
		Status:     StatusQueued,
		Prompt:     prompt,
		Params:     params,
		CreatedAt:  now,
		ETASeconds: -1,
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	m.mu.Lock()
	m.tasks[id] = t
	m.cancels[id] = cancel
	m.pruneLocked()
	qpos := m.queuePositionLocked(t)
	applyProgressLocked(t, now, logObservation{}, qpos)
	snap := m.cloneLocked(t)
	m.mu.Unlock()

	go m.run(id, kind, ctx, cancel, fn)
	return snap
}

func (m *Manager) run(id, kind string, ctx context.Context, cancel context.CancelFunc, fn Runner) {
	defer cancel()
	defer func() {
		m.mu.Lock()
		delete(m.cancels, id)
		m.mu.Unlock()
	}()

	m.mu.RLock()
	sem := m.sems[m.semKeyLocked(kind)]
	m.mu.RUnlock()

	if sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			m.finish(id, StatusCanceled, nil, "任务在排队期间已取消或超时")
			return
		}
	}

	m.mu.RLock()
	logPath := m.resolveLogPathLocked(kind)
	m.mu.RUnlock()

	var offset int64
	if logPath != "" {
		if fi, err := os.Stat(logPath); err == nil {
			offset = fi.Size()
		}
	}

	started := m.now()
	m.mu.Lock()
	if t, ok := m.tasks[id]; ok {
		t.Status = StatusRunning
		t.StartedAt = &started
		t.logPath = logPath
		t.logOffset = offset
		applyProgressLocked(t, started, logObservation{}, 0)
	}
	m.mu.Unlock()

	runCtx := context.WithValue(ctx, taskIDCtxKey{}, id)
	res, err := fn(runCtx)
	if err != nil {
		st := StatusFailed
		if ctx.Err() == context.Canceled {
			st = StatusCanceled
		}
		m.finish(id, st, nil, err.Error())
		return
	}
	m.finish(id, StatusSucceeded, res, "")
}

func (m *Manager) finish(id, status string, result map[string]any, errMsg string) {
	var obs logObservation
	if status == StatusSucceeded {
		m.mu.RLock()
		var logPath string
		var logOffset int64
		if t, ok := m.tasks[id]; ok {
			logPath = t.logPath
			logOffset = t.logOffset
		}
		m.mu.RUnlock()
		if logPath != "" {
			obs = observeTaskLog(logPath, logOffset)
		}
	}

	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok {
		return
	}
	t.Status = status
	t.Result = result
	t.Error = errMsg
	t.FinishedAt = &now
	t.ElapsedMS = now.Sub(t.CreatedAt).Milliseconds()
	applyProgressLocked(t, now, obs, 0)
}

type logProbe struct {
	id     string
	path   string
	offset int64
}

// Get returns a snapshot of a single task with live log-derived progress.
func (m *Manager) Get(id string) (*Task, bool) {
	m.mu.RLock()
	t, ok := m.tasks[id]
	if !ok {
		m.mu.RUnlock()
		return nil, false
	}
	running := t.Status == StatusRunning
	logPath, logOffset := t.logPath, t.logOffset
	m.mu.RUnlock()

	var obs logObservation
	if running {
		obs = observeTaskLog(logPath, logOffset)
	}

	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok = m.tasks[id]
	if !ok {
		return nil, false
	}
	if t.FinishedAt == nil {
		qpos := m.queuePositionLocked(t)
		applyProgressLocked(t, now, obs, qpos)
	}
	return m.cloneLocked(t), true
}

// List returns tasks sorted newest first, optionally filtered by kind, with live progress.
func (m *Manager) List(kind string) []*Task {
	m.mu.RLock()
	probes := make([]logProbe, 0, 2)
	for _, t := range m.tasks {
		if kind != "" && t.Kind != kind {
			continue
		}
		if t.Status == StatusRunning {
			probes = append(probes, logProbe{id: t.ID, path: t.logPath, offset: t.logOffset})
		}
	}
	m.mu.RUnlock()

	obsMap := make(map[string]logObservation, len(probes))
	for _, p := range probes {
		obsMap[p.id] = observeTaskLog(p.path, p.offset)
	}

	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		if kind != "" && t.Kind != kind {
			continue
		}
		if t.FinishedAt == nil {
			qpos := m.queuePositionLocked(t)
			applyProgressLocked(t, now, obsMap[t.ID], qpos)
		}
		out = append(out, m.cloneLocked(t))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

func (m *Manager) queuePositionLocked(target *Task) int {
	if target.Status != StatusQueued {
		return 0
	}
	targetGroup := m.semKeyLocked(target.Kind)
	ahead := 0
	for _, other := range m.tasks {
		if other.ID == target.ID || m.semKeyLocked(other.Kind) != targetGroup {
			continue
		}
		if other.Status == StatusRunning {
			ahead++
			continue
		}
		if other.Status == StatusQueued {
			if other.CreatedAt.Before(target.CreatedAt) || (other.CreatedAt.Equal(target.CreatedAt) && other.ID < target.ID) {
				ahead++
			}
		}
	}
	return ahead
}

// SetCustomStage sets a temporary pre-inference stage (e.g. prompt expansion) on a running task.
func (m *Manager) SetCustomStage(id, stage, label, detail string, progress int) {
	if id == "" {
		return
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok || t.FinishedAt != nil {
		return
	}
	t.customStage = stage
	t.customLabel = label
	t.customDetail = detail
	t.customProgress = progress
	applyProgressLocked(t, now, logObservation{}, 0)
}

// ClearCustomStage removes any temporary stage override and syncs logOffset to current EOF.
func (m *Manager) ClearCustomStage(id string) {
	if id == "" {
		return
	}
	m.mu.RLock()
	var logPath string
	if t, ok := m.tasks[id]; ok {
		logPath = t.logPath
	}
	m.mu.RUnlock()

	var offset int64
	if logPath != "" {
		if fi, err := os.Stat(logPath); err == nil {
			offset = fi.Size()
		}
	}

	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok || t.FinishedAt != nil {
		return
	}
	t.customStage = ""
	t.customLabel = ""
	t.customDetail = ""
	t.customProgress = 0
	if logPath != "" {
		t.logOffset = offset
	}
	applyProgressLocked(t, now, logObservation{}, 0)
}

// UpdateParams merges additional metadata fields into a task's Params map.
func (m *Manager) UpdateParams(id string, patch map[string]any) {
	if id == "" || len(patch) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok {
		return
	}
	if t.Params == nil {
		t.Params = make(map[string]any, len(patch))
	}
	for k, v := range patch {
		t.Params[k] = v
	}
}

// Cancel requests cancellation of a queued or running task.
func (m *Manager) Cancel(id string) bool {
	m.mu.Lock()
	cancel, ok := m.cancels[id]
	m.mu.Unlock()
	if !ok {
		return false
	}
	cancel()
	return true
}

func (m *Manager) cloneLocked(t *Task) *Task {
	cp := *t
	if t.Params != nil {
		cp.Params = make(map[string]any, len(t.Params))
		for k, v := range t.Params {
			cp.Params[k] = v
		}
	}
	if t.Result != nil {
		cp.Result = make(map[string]any, len(t.Result))
		for k, v := range t.Result {
			cp.Result[k] = v
		}
	}
	return &cp
}

func (m *Manager) pruneLocked() {
	if len(m.tasks) <= maxStoredTasks {
		return
	}
	finished := make([]*Task, 0)
	for _, t := range m.tasks {
		if t.FinishedAt != nil {
			finished = append(finished, t)
		}
	}
	sort.Slice(finished, func(i, j int) bool {
		return finished[i].CreatedAt.Before(finished[j].CreatedAt)
	})
	for i := 0; i < len(finished) && len(m.tasks) > maxStoredTasks; i++ {
		delete(m.tasks, finished[i].ID)
	}
}

func newTaskID(kind string) string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return fmt.Sprintf("%s_%d_%s", kind, time.Now().UnixMilli(), hex.EncodeToString(buf[:]))
}

func isFinishedStatus(st string) bool {
	return st == StatusSucceeded || st == StatusFailed || st == StatusCanceled
}

func isValidClearKind(kind string) bool {
	switch kind {
	case "", "z_image", "qwen_edit", "image", "video":
		return true
	default:
		return false
	}
}

func extractTaskMedia(res map[string]any) (string, string, bool) {
	if res == nil {
		return "", "", false
	}
	rawItem, ok := res["item"]
	if !ok || rawItem == nil {
		return "", "", false
	}
	if mp, ok := rawItem.(map[string]any); ok {
		mt, _ := mp["media_type"].(string)
		fn, _ := mp["filename"].(string)
		if strings.TrimSpace(mt) != "" && strings.TrimSpace(fn) != "" {
			return strings.TrimSpace(mt), strings.TrimSpace(fn), true
		}
	}
	b, err := json.Marshal(rawItem)
	if err != nil {
		return "", "", false
	}
	var meta struct {
		MediaType string `json:"media_type"`
		Filename  string `json:"filename"`
	}
	if json.Unmarshal(b, &meta) != nil {
		return "", "", false
	}
	mt, fn := strings.TrimSpace(meta.MediaType), strings.TrimSpace(meta.Filename)
	if mt == "" || fn == "" {
		return "", "", false
	}
	return mt, fn, true
}

// DeleteOrCancel cancels a queued/running task or permanently removes a finished task record.
// When deleteFile is true on a finished task, the registered FileDeleter removes its persisted media file.
func (m *Manager) DeleteOrCancel(id string, deleteFile bool) (action string, fileDeleted bool, fileErr error) {
	m.mu.Lock()
	t, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return "not_found", false, nil
	}
	if !isFinishedStatus(t.Status) {
		cancel := m.cancels[id]
		m.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return "canceled", false, nil
	}
	res := t.Result
	deleter := m.fileDeleter
	delete(m.tasks, id)
	delete(m.cancels, id)
	m.mu.Unlock()

	if deleteFile && deleter != nil {
		if mt, fn, ok := extractTaskMedia(res); ok {
			if err := deleter(mt, fn); err == nil {
				fileDeleted = true
			} else if !os.IsNotExist(err) {
				fileErr = err
			}
		}
	}
	return "deleted", fileDeleted, fileErr
}

// ClearFinished removes all finished tasks (optionally filtered by kind) without touching active tasks or files.
func (m *Manager) ClearFinished(kind string) int {
	kind = strings.TrimSpace(kind)
	m.mu.Lock()
	defer m.mu.Unlock()
	deleted := 0
	for id, t := range m.tasks {
		if kind != "" && t.Kind != kind {
			continue
		}
		if isFinishedStatus(t.Status) {
			delete(m.tasks, id)
			delete(m.cancels, id)
			deleted++
		}
	}
	return deleted
}

// HandleTasks handles GET/DELETE /api/tasks and GET/DELETE /api/tasks/{id}.
func (m *Manager) HandleTasks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/tasks")
	trimmed = strings.TrimPrefix(trimmed, "/")

	if trimmed == "" {
		switch r.Method {
		case http.MethodGet:
			kind := strings.TrimSpace(r.URL.Query().Get("kind"))
			_ = json.NewEncoder(w).Encode(map[string]any{"tasks": m.List(kind)})
		case http.MethodDelete:
			kind := strings.TrimSpace(r.URL.Query().Get("kind"))
			if !isValidClearKind(kind) {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "无效的任务类型 (kind)"})
				return
			}
			deleted := m.ClearFinished(kind)
			_ = json.NewEncoder(w).Encode(map[string]any{"deleted": deleted, "kind": kind})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "仅支持 GET 或 DELETE 方法"})
		}
		return
	}

	switch r.Method {
	case http.MethodGet:
		t, ok := m.Get(trimmed)
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "任务不存在"})
			return
		}
		_ = json.NewEncoder(w).Encode(t)
	case http.MethodDelete:
		df := strings.TrimSpace(r.URL.Query().Get("delete_file"))
		deleteFile := df == "1" || strings.EqualFold(df, "true")
		action, fileDeleted, fileErr := m.DeleteOrCancel(trimmed, deleteFile)
		switch action {
		case "not_found":
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "任务不存在"})
		case "canceled":
			_ = json.NewEncoder(w).Encode(map[string]any{"canceled": true, "id": trimmed})
		default:
			resp := map[string]any{"deleted": true, "id": trimmed, "file_deleted": fileDeleted}
			if fileErr != nil {
				resp["file_error"] = fileErr.Error()
			}
			_ = json.NewEncoder(w).Encode(resp)
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "不支持的方法"})
	}
}
