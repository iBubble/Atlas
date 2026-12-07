package tasks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"srvor-webui/internal/gallery"
)

func TestMusicSerialConcurrencyAndLifecycle(t *testing.T) {
	dir := t.TempDir()
	store, err := gallery.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	m := NewManager(map[string]int{"video": 1, "music": 1})
	m.SetLogsDir(dir)
	m.SetFileDeleter(store.Delete)

	if got := m.resolveLogPathLocked("music"); got != filepath.Join(dir, "yue2.log") {
		t.Fatalf("resolveLogPathLocked(music)=%q want yue2.log", got)
	}

	var active int32
	var maxActive int32
	started1 := make(chan struct{})
	release1 := make(chan struct{})

	saved1, err := store.Save("music", "song1.flac", []byte("FLAC1"), gallery.ItemMetadata{Prompt: "s1"})
	if err != nil {
		t.Fatalf("Save song1: %v", err)
	}
	t1 := m.Submit("music", "song 1", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		cur := atomic.AddInt32(&active, 1)
		if cur > atomic.LoadInt32(&maxActive) {
			atomic.StoreInt32(&maxActive, cur)
		}
		close(started1)
		<-release1
		atomic.AddInt32(&active, -1)
		return map[string]any{"item": saved1}, nil
	})
	<-started1

	t2 := m.Submit("music", "song 2", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		cur := atomic.AddInt32(&active, 1)
		if cur > atomic.LoadInt32(&maxActive) {
			atomic.StoreInt32(&maxActive, cur)
		}
		atomic.AddInt32(&active, -1)
		return map[string]any{}, nil
	})

	// While t1 is running, t2 must stay queued and t1 reports music stage
	got1, ok := m.Get(t1.ID)
	if !ok || got1.Status != StatusRunning || got1.Stage != StageDiffusing {
		t.Fatalf("unexpected running music task: %+v", got1)
	}
	got2, ok := m.Get(t2.ID)
	if !ok || got2.Status != StatusQueued || got2.QueuePosition != 1 {
		t.Fatalf("expected second music task queued behind first: %+v", got2)
	}

	close(release1)
	waitForStatus(t, m, t1.ID, StatusSucceeded)
	waitForStatus(t, m, t2.ID, StatusSucceeded)

	if atomic.LoadInt32(&maxActive) != 1 {
		t.Fatalf("music tasks must run strictly serially (limit=1), maxActive=%d", maxActive)
	}

	// Delete t1 with delete_file=1 removes song1.flac
	recDel := httptest.NewRecorder()
	m.HandleTasks(recDel, httptest.NewRequest(http.MethodDelete, "/api/tasks/"+t1.ID+"?delete_file=1", nil))
	if recDel.Code != http.StatusOK {
		t.Fatalf("delete t1 failed: %d %s", recDel.Code, recDel.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "music", "song1.flac")); !os.IsNotExist(err) {
		t.Fatalf("expected song1.flac removed on delete_file=1, err=%v", err)
	}

	// Clear finished kind=music removes t2
	recClr := httptest.NewRecorder()
	m.HandleTasks(recClr, httptest.NewRequest(http.MethodDelete, "/api/tasks?kind=music", nil))
	if recClr.Code != http.StatusOK {
		t.Fatalf("DELETE /api/tasks?kind=music failed: %d %s", recClr.Code, recClr.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(recClr.Body.Bytes(), &out)
	if out["deleted"] != float64(1) {
		t.Fatalf("expected 1 finished music task cleared, got %#v", out)
	}
}

func TestMusicLogProgressAndQueuedETA(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "yue2.log")
	appendFile(t, logFile, "[2026-12-03 08:23:45,000] [INFO] [song-abc] 开始音乐生成 cot=full seed=1 has_abc=False max_new_tokens=1000\n")

	now := time.Date(2026, 12, 3, 16, 23, 45, 0, time.Local)
	m := NewManager(map[string]int{"music": 1})
	m.SetLogsDir(dir)
	m.nowFn = func() time.Time { return now }

	started := make(chan struct{})
	release := make(chan struct{})
	t1 := m.Submit("music", "song 1", map[string]any{"cot": "full", "max_new_tokens": 1000}, 30*time.Second, func(ctx context.Context) (map[string]any, error) {
		close(started)
		<-release
		return map[string]any{"ok": true}, nil
	})
	<-started
	waitTaskStatus(t, m, t1.ID, StatusRunning)

	now = now.Add(2 * time.Second)
	t2 := m.Submit("music", "song 2", map[string]any{"cot": "full", "max_new_tokens": 590}, 30*time.Second, func(ctx context.Context) (map[string]any, error) {
		return map[string]any{"ok": true}, nil
	})

	// Stage 1 ABC token progress
	now = now.Add(40 * time.Second)
	appendFile(t, logFile, "[2026-12-03 08:24:29,000] [INFO] [song-abc] 阶段=abc 已生成 500 tokens\n")
	list1 := m.List("music")
	var got1, got2 *Task
	for _, tk := range list1 {
		if tk.ID == t1.ID {
			got1 = tk
		} else if tk.ID == t2.ID {
			got2 = tk
		}
	}
	if got1 == nil || got1.ETASeconds <= 0 || got1.Step != 500 {
		t.Fatalf("expected running music task positive ETA at Stage 1, got %+v", got1)
	}
	if got2 == nil || got2.Status != StatusQueued || got2.ETASeconds <= got1.ETASeconds {
		t.Fatalf("expected queued music task ETA > running ETA, got1=%+v got2=%+v", got1, got2)
	}

	// Stage 2 Semantic progress with measured tok/s
	now = now.Add(45 * time.Second)
	appendFile(t, logFile, "[2026-12-03 08:25:10,000] [INFO] [song-abc] Stage1 ABC 完成 (973 tokens), 开始 Stage2 Semantic...\n")
	appendFile(t, logFile, "[2026-12-03 08:25:52,000] [INFO] [song-abc] 阶段=semantic 已生成 250 tokens\n")
	appendFile(t, logFile, "[2026-12-03 08:26:35,000] [INFO] [song-abc] 阶段=semantic 已生成 500 tokens\n")
	got1After, _ := m.Get(t1.ID)
	if got1After.Step != 500 || got1After.TotalSteps != 1000 || got1After.StepRate == "" || got1After.ETASeconds <= 0 {
		t.Fatalf("unexpected Stage 2 semantic progress: %+v", got1After)
	}

	close(release)
	waitTaskStatus(t, m, t1.ID, StatusSucceeded)
	waitTaskStatus(t, m, t2.ID, StatusSucceeded)
}

func TestElapsedExcludesQueueWaitAndStageETABound(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "yue2.log")
	appendFile(t, logFile, "[2026-12-03 10:00:00,000] [INFO] [song-1] 开始音乐生成 cot=full seed=1 has_abc=False\n")

	now := time.Date(2026, 12, 3, 18, 0, 0, 0, time.Local)
	m := NewManager(map[string]int{"music": 1})
	m.SetLogsDir(dir)
	m.nowFn = func() time.Time { return now }

	started1 := make(chan struct{})
	release1 := make(chan struct{})
	t1 := m.Submit("music", "blocking song", map[string]any{"cot": "full"}, 30*time.Second, func(ctx context.Context) (map[string]any, error) {
		close(started1)
		<-release1
		return map[string]any{"ok": true}, nil
	})
	<-started1
	waitTaskStatus(t, m, t1.ID, StatusRunning)

	started2 := make(chan struct{})
	release2 := make(chan struct{})
	t2 := m.Submit("music", "queued song", map[string]any{"cot": "full"}, 30*time.Second, func(ctx context.Context) (map[string]any, error) {
		close(started2)
		<-release2
		return map[string]any{"ok": true}, nil
	})

	// 取消路径测试：排队未开始的任务即取消 -> ElapsedMS == 0
	t3 := m.Submit("music", "canceled while queued", map[string]any{"cot": "full"}, 30*time.Second, func(ctx context.Context) (map[string]any, error) {
		return map[string]any{}, nil
	})
	now = now.Add(50 * time.Second)
	if !m.Cancel(t3.ID) {
		t.Fatalf("expected cancel queued t3 to succeed")
	}
	waitTaskStatus(t, m, t3.ID, StatusCanceled)
	got3, _ := m.Get(t3.ID)
	if got3.ElapsedMS != 0 || got3.ElapsedSeconds != 0 {
		t.Fatalf("expected queued canceled task zero elapsed, got ms=%d s=%d", got3.ElapsedMS, got3.ElapsedSeconds)
	}

	// 模拟 t2 又继续排队等待至累计 120s，此时 t2.ElapsedSeconds 与 ElapsedMS 必须仍为 0
	now = now.Add(70 * time.Second)
	got2Queued, _ := m.Get(t2.ID)
	if got2Queued.Status != StatusQueued || got2Queued.ElapsedSeconds != 0 || got2Queued.ElapsedMS != 0 {
		t.Fatalf("expected queued task elapsed=0 after 120s wait, got status=%s s=%d ms=%d", got2Queued.Status, got2Queued.ElapsedSeconds, got2Queued.ElapsedMS)
	}

	// 放行 t1，令 t2 正式开始执行；写新日志让 t2 在 Stage 1 运行 30s
	close(release1)
	waitTaskStatus(t, m, t1.ID, StatusSucceeded)
	<-started2
	waitTaskStatus(t, m, t2.ID, StatusRunning)

	appendFile(t, logFile, "[2026-12-03 18:02:00,000] [INFO] [song-2] 开始音乐生成 cot=full seed=2 has_abc=False\n")
	now = now.Add(30 * time.Second)
	appendFile(t, logFile, "[2026-12-03 18:02:30,000] [INFO] [song-2] 阶段=abc 已生成 850 tokens\n")
	got2Run, _ := m.Get(t2.ID)
	if got2Run.ElapsedSeconds != 30 || got2Run.ElapsedMS != 30000 {
		t.Fatalf("expected running task elapsed=30s excluding 120s queue wait, got s=%d ms=%d", got2Run.ElapsedSeconds, got2Run.ElapsedMS)
	}
	if !strings.Contains(got2Run.ProgressDetail, "本阶段约剩") {
		t.Fatalf("expected stage ETA label in ProgressDetail, got %q", got2Run.ProgressDetail)
	}
	// Stage 1 扩容 850+160=1010, 剩 160 tok (< 40s) 而全曲含 Stage2/3/4 (ETASeconds > 300s)
	if got2Run.ETASeconds < 300 {
		t.Fatalf("expected full-song ETASeconds >= 300s, got %d", got2Run.ETASeconds)
	}

	close(release2)
	waitTaskStatus(t, m, t2.ID, StatusSucceeded)
	got2Done, _ := m.Get(t2.ID)
	if got2Done.ElapsedSeconds != 30 || got2Done.ElapsedMS != 30000 {
		t.Fatalf("expected finished task total elapsed=30s excluding queue wait, got s=%d ms=%d", got2Done.ElapsedSeconds, got2Done.ElapsedMS)
	}
}


func TestNPU67VideoAndMusicMutexAndWaitStage(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "yue2.log")
	appendFile(t, logFile, "boot\n")
	m := NewManager(map[string]int{"voiceclone": 1})
	m.BindConcurrencyGroup("npu67", 1, "video", "recast", "mtv", "music")
	m.SetLogsDir(dir)

	var maxConcurrent int32
	var active int32
	startedV := make(chan struct{})
	releaseV := make(chan struct{})
	startedM := make(chan struct{})
	releaseM := make(chan struct{})

	tv := m.Submit("video", "海浪", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		cur := atomic.AddInt32(&active, 1)
		if cur > atomic.LoadInt32(&maxConcurrent) {
			atomic.StoreInt32(&maxConcurrent, cur)
		}
		close(startedV)
		<-releaseV
		atomic.AddInt32(&active, -1)
		return map[string]any{"ok": true}, nil
	})
	<-startedV
	waitTaskStatus(t, m, tv.ID, StatusRunning)

	tm := m.Submit("music", "夜空星海", map[string]any{"cot": "full"}, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		cur := atomic.AddInt32(&active, 1)
		if cur > atomic.LoadInt32(&maxConcurrent) {
			atomic.StoreInt32(&maxConcurrent, cur)
		}
		close(startedM)
		<-releaseM
		atomic.AddInt32(&active, -1)
		return map[string]any{"ok": true}, nil
	})
	time.Sleep(20 * time.Millisecond)

	snapM, _ := m.Get(tm.ID)
	if snapM.Status != StatusQueued || snapM.QueuePosition != 1 || !strings.Contains(snapM.ProgressDetail, "占用 NPU 6–7") {
		t.Fatalf("expected music queued behind video on npu67, got %+v", snapM)
	}

	close(releaseV)
	waitTaskStatus(t, m, tv.ID, StatusSucceeded)
	<-startedM
	waitTaskStatus(t, m, tm.ID, StatusRunning)

	appendFile(t, logFile, "[2026-12-07 10:00:05,000] [INFO] [song-w] 检测到 NPU 7 正在执行 MiniMax-H3 视频任务 (running=1 waiting=0)，排队等待释放...\n")
	snapMRun, _ := m.Get(tm.ID)
	if snapMRun.Stage != StageEncoding || !strings.Contains(snapMRun.StageLabel, "等待 NPU 7 视频任务完成") {
		t.Fatalf("expected waiting_npu stage from yue2.log, got %+v", snapMRun)
	}

	close(releaseM)
	waitTaskStatus(t, m, tm.ID, StatusSucceeded)
	if atomic.LoadInt32(&maxConcurrent) != 1 {
		t.Fatalf("npu67 video/music mutex violated: maxConcurrent=%d", maxConcurrent)
	}
}
