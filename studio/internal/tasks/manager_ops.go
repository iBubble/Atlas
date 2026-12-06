package tasks

import (
	"context"
	"os"
	"strings"
	"time"
)

// BindConcurrencyGroup 将多个任务类型绑定到同一并发信号量（例如 NPU 5 串行互斥锁）。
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
		if k = strings.TrimSpace(k); k != "" {
			m.semGroups[k] = group
		}
	}
}

// SetLogsDir 配置引擎日志目录（用于读取 h3_video.log、qwen_edit.log、z_image.log 等 tqdm 进度）。
func (m *Manager) SetLogsDir(dir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logsDir = strings.TrimSpace(dir)
}

// SetLogFile 为特定任务类型覆盖日志文件路径（主要用于单测）。
func (m *Manager) SetLogFile(kind, path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logFiles[kind] = strings.TrimSpace(path)
}

// Submit 提交异步任务并立即返回初始排队态快照。
func (m *Manager) Submit(kind, prompt string, params map[string]any, timeout time.Duration, fn Runner) *Task {
	id := newTaskID(kind)
	now := m.now()
	t := &Task{
		ID:                    id,
		Kind:                  kind,
		Status:                StatusQueued,
		Prompt:                prompt,
		Params:                params,
		CreatedAt:             now,
		ETASeconds:            -1,
		StageETASeconds:       -1,
		EstimatedTotalSeconds: -1,
		expectedTqdmTotal:     resolveExpectedTqdmTotal(kind, params),
	}

	qCtx, qCancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.tasks[id] = t
	m.cancels[id] = qCancel
	m.pruneLocked()
	qinfo := m.queueInfoLocked(t, now)
	applyProgressLocked(t, now, logObservation{}, qinfo)
	snap := m.cloneLocked(t)
	m.mu.Unlock()

	go m.run(id, kind, qCtx, qCancel, timeout, fn)
	return snap
}

func (m *Manager) run(id, kind string, qCtx context.Context, qCancel context.CancelFunc, timeout time.Duration, fn Runner) {
	defer qCancel()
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
		case <-qCtx.Done():
			m.finish(id, StatusCanceled, nil, "任务在排队期间已取消")
			return
		}
	}

	execCtx := qCtx
	var execCancel context.CancelFunc = func() {}
	if timeout > 0 {
		execCtx, execCancel = context.WithTimeout(qCtx, timeout)
	}
	defer execCancel()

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
		t.stageStartedAt = started
		t.logPath = logPath
		t.logOffset = offset
		applyProgressLocked(t, started, logObservation{}, queueInfo{})
	}
	m.mu.Unlock()

	runCtx := context.WithValue(execCtx, taskIDCtxKey{}, id)
	res, err := fn(runCtx)
	if err != nil {
		st := StatusFailed
		if execCtx.Err() == context.Canceled {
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
		var expTotal int
		if t, ok := m.tasks[id]; ok {
			logPath, logOffset, expTotal = t.logPath, t.logOffset, t.expectedTqdmTotal
		}
		m.mu.RUnlock()
		if logPath != "" {
			obs = observeTaskLog(logPath, logOffset, expTotal)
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
	applyProgressLocked(t, now, obs, queueInfo{})
}
