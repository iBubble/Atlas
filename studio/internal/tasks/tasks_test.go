package tasks

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNPU5SharedSerialLockAndQueueETA(t *testing.T) {
	m := NewStudioManager(t.TempDir())
	var active atomic.Int32
	var maxActive atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{}, 2)

	t1 := m.Submit("z_image", "prompt1", map[string]any{"steps": 9}, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		cur := active.Add(1)
		if cur > maxActive.Load() {
			maxActive.Store(cur)
		}
		close(started)
		<-release
		active.Add(-1)
		done <- struct{}{}
		return map[string]any{"ok": true}, nil
	})
	<-started
	t2 := m.Submit("qwen_edit", "prompt2", map[string]any{"steps": 20}, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		cur := active.Add(1)
		if cur > maxActive.Load() {
			maxActive.Store(cur)
		}
		active.Add(-1)
		done <- struct{}{}
		return map[string]any{"ok": true}, nil
	})

	snap2, ok := m.Get(t2.ID)
	if !ok || snap2.Status != StatusQueued || snap2.QueuePosition != 1 {
		t.Fatalf("期望 t2 处于排队第 1 位, 实际 %+v", snap2)
	}
	if snap2.QueueWaitSeconds <= 0 || snap2.EstimatedTotalSeconds <= snap2.QueueWaitSeconds {
		t.Fatalf("排队等待时间估算异常: wait=%d total=%d", snap2.QueueWaitSeconds, snap2.EstimatedTotalSeconds)
	}
	_ = t1
	close(release)
	<-done
	<-done
	if maxActive.Load() != 1 {
		t.Fatalf("NPU 5 信号量必须严格串行 (maxActive=1), 实际 maxActive=%d", maxActive.Load())
	}
}

func TestVideoTqdmLogProgressNoJumpAndFilter(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "h3_video.log")
	if err := os.WriteFile(logPath, []byte("init\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewStudioManager(dir)
	started := make(chan struct{})
	release := make(chan struct{})

	task := m.Submit("video", "camera pan", map[string]any{"duration": 5, "steps": 5, "turbo_mode": "fl2v_4step"}, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		close(started)
		<-release
		return map[string]any{"ok": true}, nil
	})
	<-started

	// 1. 刚启动时写入残留的 Step>=2（应被忽略）和无关步数 20（应被过滤）
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("\r 50%|█████     | 2/4 [00:20<00:20, 10.00s/it]\n")
	_, _ = f.WriteString("\r 25%|██        | 1/20 [00:10<03:10, 10.00s/it]\n")
	_ = f.Close()

	snap, _ := m.Get(task.ID)
	if snap.Step != 0 {
		t.Fatalf("残留/不匹配步数应当被过滤, 实际 step=%d/%d", snap.Step, snap.TotalSteps)
	}

	// 2. 写入匹配的 Step=1 / Total=4
	f, _ = os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	_, _ = f.WriteString("\r 25%|██▌       | 1/4 [00:12<00:36, 12.00s/it]\n")
	_ = f.Close()

	snap, _ = m.Get(task.ID)
	if snap.Step != 1 || snap.TotalSteps != 4 || snap.ETASeconds <= 0 || snap.StageETASeconds < 0 {
		t.Fatalf("tqdm 日志解析异常: step=%d/%d eta=%d stageEta=%d", snap.Step, snap.TotalSteps, snap.ETASeconds, snap.StageETASeconds)
	}
	if strings.Contains(snap.ProgressDetail, "预计剩余") {
		t.Fatalf("ProgressDetail 不应重复拼预计剩余: %q", snap.ProgressDetail)
	}
	prevPct := snap.Progress

	// 3. 写入大量无关探活日志（不含 tqdm），进度不得回退到 5%
	f, _ = os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	_, _ = f.WriteString("GET /healthz 200 OK\nGET /healthz 200 OK\n")
	_ = f.Close()

	snap2, _ := m.Get(task.ID)
	if snap2.Progress < prevPct || snap2.Step != 1 {
		t.Fatalf("探活日志刷屏后进度不得回退: prev=%d cur=%d step=%d", prevPct, snap2.Progress, snap2.Step)
	}

	close(release)
}

func TestVideoSubmitZeroTimeoutAndQueueExclusion(t *testing.T) {
	m := NewStudioManager(t.TempDir())
	blockerStarted := make(chan struct{})
	releaseBlocker := make(chan struct{})

	// 1. 占用 npu67 信号量 80ms，大于 t2 的 50ms 执行超时；验证排队期间不消耗执行超时配额
	t1 := m.Submit("video", "blocker", map[string]any{"duration": 5}, 0, func(ctx context.Context) (map[string]any, error) {
		close(blockerStarted)
		<-releaseBlocker
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return map[string]any{"ok": true}, nil
	})
	<-blockerStarted

	t2 := m.Submit("video", "queued-after-blocker", map[string]any{"duration": 5}, 50*time.Millisecond, func(ctx context.Context) (map[string]any, error) {
		time.Sleep(15 * time.Millisecond)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return map[string]any{"ok": true}, nil
	})

	time.Sleep(80 * time.Millisecond)
	close(releaseBlocker)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s1, _ := m.Get(t1.ID)
		s2, _ := m.Get(t2.ID)
		if s1.Status == StatusSucceeded && s2.Status == StatusSucceeded {
			return
		}
		if s1.Status == StatusFailed || s2.Status == StatusFailed || s2.Status == StatusCanceled {
			t.Fatalf("期望两任务均成功完成（0超时+排队不计时）, 实际 t1=%s(%s) t2=%s(%s)", s1.Status, s1.Error, s2.Status, s2.Error)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("等待任务完成超时")
}
