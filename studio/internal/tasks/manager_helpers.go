package tasks

import (
	"os"
	"path/filepath"
	"sort"
	"time"
)

type queueInfo struct {
	position int
	waitSec  int
}

// Get 返回单个任务的实时状态快照（包含运行中日志解析出的进度与 ETA）。
func (m *Manager) Get(id string) (*Task, bool) {
	m.mu.RLock()
	t, ok := m.tasks[id]
	if !ok {
		m.mu.RUnlock()
		return nil, false
	}
	running := t.Status == StatusRunning
	logPath, logOffset, expTotal := t.logPath, t.logOffset, t.expectedTqdmTotal
	m.mu.RUnlock()

	var obs logObservation
	if running && logPath != "" {
		obs = observeTaskLog(logPath, logOffset, expTotal)
	}

	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok = m.tasks[id]
	if !ok {
		return nil, false
	}
	if t.FinishedAt == nil {
		qinfo := m.queueInfoLocked(t, now)
		applyProgressLocked(t, now, obs, qinfo)
	}
	return m.cloneLocked(t), true
}

// List 按创建时间倒序返回任务列表，支持按类型过滤。
func (m *Manager) List(kind string) []*Task {
	m.mu.RLock()
	type probe struct {
		id, path string
		offset   int64
		expTotal int
	}
	var probes []probe
	for _, t := range m.tasks {
		if kind != "" && t.Kind != kind {
			continue
		}
		if t.Status == StatusRunning && t.logPath != "" {
			probes = append(probes, probe{id: t.ID, path: t.logPath, offset: t.logOffset, expTotal: t.expectedTqdmTotal})
		}
	}
	m.mu.RUnlock()

	obsMap := make(map[string]logObservation, len(probes))
	for _, p := range probes {
		obsMap[p.id] = observeTaskLog(p.path, p.offset, p.expTotal)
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
			qinfo := m.queueInfoLocked(t, now)
			applyProgressLocked(t, now, obsMap[t.ID], qinfo)
		}
		out = append(out, m.cloneLocked(t))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// SetProgress 更新运行中任务的自定义阶段与进度百分比（适用于分析与导出任务）。
func (m *Manager) SetProgress(id, stage, label, detail string, progress int) {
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
	if t.customStage != stage || t.customStartedAt.IsZero() {
		t.customStartedAt = now
		t.customBaseProgress = max(t.maxProgress, progress)
	}
	t.customStage = stage
	t.customLabel = label
	t.customDetail = detail
	t.customProgress = progress
	applyProgressLocked(t, now, logObservation{}, queueInfo{})
}

// ClearProgress 清除自定义阶段并同步日志偏移量至当前文件末尾。
func (m *Manager) ClearProgress(id string) {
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
	t.customStage, t.customLabel, t.customDetail, t.customProgress = "", "", "", 0
	if logPath != "" {
		t.logOffset = offset
	}
	applyProgressLocked(t, now, logObservation{}, queueInfo{})
}

// Cancel 请求取消处于排队或运行状态的任务。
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

func (m *Manager) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func (m *Manager) semKeyLocked(kind string) string {
	if g, ok := m.semGroups[kind]; ok && g != "" {
		return g
	}
	return kind
}

func (m *Manager) resolveLogPathLocked(kind string) string {
	if p, ok := m.logFiles[kind]; ok && p != "" {
		return p
	}
	if m.logsDir == "" {
		return ""
	}
	switch kind {
	case "video":
		return filepath.Join(m.logsDir, "h3_video.log")
	case "qwen_edit":
		return filepath.Join(m.logsDir, "qwen_edit.log")
	case "z_image":
		return filepath.Join(m.logsDir, "z_image.log")
	default:
		return ""
	}
}
