package tasks

import (
	"sort"
	"time"
)

func (m *Manager) queueInfoLocked(target *Task, now time.Time) queueInfo {
	if target.Status != StatusQueued {
		return queueInfo{}
	}
	group := m.semKeyLocked(target.Kind)
	ahead := 0
	waitSec := 0
	for _, other := range m.tasks {
		if other.ID == target.ID || m.semKeyLocked(other.Kind) != group {
			continue
		}
		if other.Status == StatusRunning {
			ahead++
			rem := other.ETASeconds
			if rem < 0 {
				elapsed := 0
				if other.StartedAt != nil {
					elapsed = max(0, int(now.Sub(*other.StartedAt).Seconds()))
				}
				rem = max(5, estimateTaskTotalSec(other)-elapsed)
			}
			waitSec += rem
		} else if other.Status == StatusQueued {
			if other.CreatedAt.Before(target.CreatedAt) || (other.CreatedAt.Equal(target.CreatedAt) && other.ID < target.ID) {
				ahead++
				waitSec += estimateTaskTotalSec(other)
			}
		}
	}
	return queueInfo{position: ahead, waitSec: waitSec}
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
	var finished []*Task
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
