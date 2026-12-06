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

func TestNPU5SharedSerialMutexAndIndependentListFilter(t *testing.T) {
	dir := t.TempDir()
	qeditLog := filepath.Join(dir, "qwen_edit.log")
	if err := os.WriteFile(qeditLog, []byte("boot\n"), 0o644); err != nil {
		t.Fatalf("write qwen_edit.log: %v", err)
	}

	mgr := NewManager(map[string]int{"video": 1})
	mgr.BindConcurrencyGroup("npu5", 1, "z_image", "qwen_edit", "image")
	mgr.SetLogsDir(dir)

	var active int32
	var maxConcurrent int32
	startedZ := make(chan struct{})
	releaseZ := make(chan struct{})
	startedQ := make(chan struct{})
	releaseQ := make(chan struct{})

	track := func(fn func()) (map[string]any, error) {
		cur := atomic.AddInt32(&active, 1)
		for {
			old := atomic.LoadInt32(&maxConcurrent)
			if cur <= old || atomic.CompareAndSwapInt32(&maxConcurrent, old, cur) {
				break
			}
		}
		defer atomic.AddInt32(&active, -1)
		fn()
		return map[string]any{"ok": true}, nil
	}

	tz := mgr.Submit("z_image", "西湖残雪", map[string]any{"num_inference_steps": 9}, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		return track(func() {
			close(startedZ)
			<-releaseZ
		})
	})
	<-startedZ
	waitTaskStatus(t, mgr, tz.ID, StatusRunning)
	time.Sleep(2 * time.Millisecond)

	// z_image without tqdm shows smooth progress instead of stuck 5%
	snapZ, _ := mgr.Get(tz.ID)
	if snapZ.Stage != StageDiffusing || snapZ.Progress < 12 || !strings.Contains(snapZ.StageLabel, "Z-Image-Turbo") {
		t.Fatalf("expected smooth z_image progress, got %+v", snapZ)
	}

	// qwen_edit must queue behind z_image on shared NPU 5 lock
	tq := mgr.Submit("qwen_edit", "把背景换成夕阳", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		return track(func() {
			close(startedQ)
			<-releaseQ
		})
	})
	time.Sleep(20 * time.Millisecond)

	snapQ, _ := mgr.Get(tq.ID)
	if snapQ.Status != StatusQueued || snapQ.QueuePosition != 1 {
		t.Fatalf("expected qwen_edit queued behind z_image with pos=1, got %+v", snapQ)
	}
	if !mgr.HasActiveKinds("z_image", "qwen_edit", "image") {
		t.Fatal("expected HasActiveKinds=true while tasks active")
	}

	// Independent kind filtering still separates z_image & qwen_edit
	if len(mgr.List("z_image")) != 1 || len(mgr.List("qwen_edit")) != 1 || len(mgr.List("image")) != 0 {
		t.Fatalf("unexpected filtered counts: z=%d q=%d img=%d", len(mgr.List("z_image")), len(mgr.List("qwen_edit")), len(mgr.List("image")))
	}

	close(releaseZ)
	waitTaskStatus(t, mgr, tz.ID, StatusSucceeded)
	<-startedQ
	waitTaskStatus(t, mgr, tq.ID, StatusRunning)

	// qwen_edit reads qwen_edit.log tqdm progress
	appendFile(t, qeditLog, "\r 50%|█████     | 4/8 [00:08<00:08, 2.00s/it]")
	snapQ, _ = mgr.Get(tq.ID)
	if snapQ.Stage != StageDiffusing || snapQ.Step != 4 || snapQ.TotalSteps != 8 {
		t.Fatalf("expected qwen_edit tqdm 4/8, got %+v", snapQ)
	}

	close(releaseQ)
	waitTaskStatus(t, mgr, tq.ID, StatusSucceeded)

	if maxConcurrent != 1 {
		t.Fatalf("NPU 5 shared lock violated: maxConcurrent=%d", maxConcurrent)
	}
	if mgr.HasActiveKinds("z_image", "qwen_edit", "image") {
		t.Fatal("expected HasActiveKinds=false after all finished")
	}
}

func TestUnlimitedTimeoutOnlyRespectsCancel(t *testing.T) {
	mgr := NewManager(map[string]int{"mtv": 1})
	started := make(chan struct{})
	var hasDeadline bool

	job := mgr.Submit("mtv", "长任务永不超时验证", nil, 0, func(ctx context.Context) (map[string]any, error) {
		_, hasDeadline = ctx.Deadline()
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	<-started
	if hasDeadline {
		t.Fatal("expected no deadline when timeout=0")
	}
	if !mgr.Cancel(job.ID) {
		t.Fatal("expected Cancel to succeed on unlimited task")
	}
	waitTaskStatus(t, mgr, job.ID, StatusCanceled)
}
