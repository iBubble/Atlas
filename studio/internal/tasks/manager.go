package tasks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

const (
	// StatusQueued 表示任务处于排队等待资源锁状态。
	StatusQueued = "queued"
	// StatusRunning 表示任务正在执行。
	StatusRunning = "running"
	// StatusSucceeded 表示任务已成功完成。
	StatusSucceeded = "succeeded"
	// StatusFailed 表示任务执行失败。
	StatusFailed = "failed"
	// StatusCanceled 表示任务被取消或超时。
	StatusCanceled = "canceled"
	maxStoredTasks = 200
)

// Task 表示异步流水线任务（多模态分析、生图、图生视频或成片导出）的实时状态。
type Task struct {
	ID                    string         `json:"id"`
	Kind                  string         `json:"kind"`
	Status                string         `json:"status"`
	Prompt                string         `json:"prompt"`
	Params                map[string]any `json:"params,omitempty"`
	Result                map[string]any `json:"result,omitempty"`
	Error                 string         `json:"error,omitempty"`
	CreatedAt             time.Time      `json:"created_at"`
	StartedAt             *time.Time     `json:"started_at,omitempty"`
	FinishedAt            *time.Time     `json:"finished_at,omitempty"`
	ElapsedMS             int64          `json:"elapsed_ms"`
	Stage                 string         `json:"stage"`
	StageLabel            string         `json:"stage_label"`
	Detail                string         `json:"detail,omitempty"`
	Progress              int            `json:"progress"`
	Step                  int            `json:"step"`
	TotalSteps            int            `json:"total_steps"`
	StepRate              string         `json:"step_rate,omitempty"`
	ETASeconds            int            `json:"eta_seconds"`
	StageETASeconds       int            `json:"stage_eta_seconds"`
	EstimatedTotalSeconds int            `json:"estimated_total_seconds"`
	QueueWaitSeconds      int            `json:"queue_wait_seconds"`
	ElapsedSeconds        int            `json:"elapsed_seconds"`
	QueuePosition         int            `json:"queue_position"`
	ProgressDetail        string         `json:"progress_detail,omitempty"`

	logPath            string
	logOffset          int64
	lastStepKey        string
	lastStepAt         time.Time
	lastRawETA         int
	lastHasETA         bool
	lastSample         tqdmSample
	hasSample          bool
	maxProgress        int
	seenInitialStep    bool
	expectedTqdmTotal  int
	stageStartedAt     time.Time
	customStage        string
	customLabel        string
	customDetail       string
	customProgress     int
	customStartedAt    time.Time
	customBaseProgress int
	diffuseStartedAt   time.Time
	prevStep           int
	prevStepElapsed    int
	heavyStepSec       float64
	etaAnchor          int
	etaAnchorAt        time.Time
	etaAnchorSet       bool
	decodingStartedAt  time.Time
}

type taskIDCtxKey struct{}

// TaskIDFromContext 从运行上下文提取当前任务 ID。
func TaskIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(taskIDCtxKey{}).(string)
	return id
}

// Runner 为异步任务执行回调。
type Runner func(ctx context.Context) (map[string]any, error)

// Manager 管理异步队列、NPU/CPU 并发信号量与实时日志进度解析。
type Manager struct {
	mu        sync.RWMutex
	tasks     map[string]*Task
	cancels   map[string]context.CancelFunc
	sems      map[string]chan struct{}
	semGroups map[string]string
	logsDir   string
	logFiles  map[string]string
	nowFn     func() time.Time
}

// NewManager 创建带分类并发配额的异步任务管理器。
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

// NewStudioManager 创建工坊专用的并发调度器：
// NPU 5 共享串行 (z_image + qwen_edit limit=1)、NPU 6-7 串行 (video limit=1)、
// NPU 4 串行 (analyze limit=1)、CPU (export limit=2)。
func NewStudioManager(logsDir string) *Manager {
	m := NewManager(map[string]int{
		"analyze": 1,
		"video":   1,
		"export":  2,
	})
	m.BindConcurrencyGroup("npu5", 1, "z_image", "qwen_edit")
	m.SetLogsDir(logsDir)
	return m
}

func newTaskID(kind string) string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return fmt.Sprintf("%s_%d_%s", kind, time.Now().UnixMilli(), hex.EncodeToString(buf[:]))
}
