package tasks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseLatestTqdmFormats(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		found    bool
		step     int
		total    int
		eta      int
		hasETA   bool
		stepRate string
	}{
		{
			name:     "s_per_it_with_ansi_and_cr",
			raw:      "\x1b[0;36m(DiffusionWorker pid=1)\x1b[0;0m \r  0%|          | 0/6 [00:00<?, ?it/s]\r 50%|█████     | 3/6 [01:31<01:31, 30.40s/it]\x1b[0;36m INFO GET /v1/models",
			found:    true,
			step:     3,
			total:    6,
			eta:      91,
			hasETA:   true,
			stepRate: "30.4s/步",
		},
		{
			name:     "it_per_s_format",
			raw:      "\r 20%|██        | 4/20 [00:03<00:12, 1.25it/s]\r 40%|████      | 8/20 [00:06<00:09, 1.25it/s]",
			found:    true,
			step:     8,
			total:    20,
			eta:      9,
			hasETA:   true,
			stepRate: "1.25步/秒",
		},
		{
			name:     "hh_mm_ss_eta_and_zero_step",
			raw:      "\r  0%|          | 0/6 [00:00<?, ?it/s]",
			found:    true,
			step:     0,
			total:    6,
			eta:      -1,
			hasETA:   false,
			stepRate: "",
		},
		{
			name:     "hours_in_eta",
			raw:      "\r 50%|█████     | 10/20 [01:02:03<01:02:03, 372.30s/it]",
			found:    true,
			step:     10,
			total:    20,
			eta:      3723,
			hasETA:   true,
			stepRate: "372.3s/步",
		},
		{
			name:  "no_tqdm_lines",
			raw:   "INFO: 127.0.0.1 - GET /v1/models 200 OK\n",
			found: false,
			eta:   -1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseLatestTqdm([]byte(tc.raw))
			if got.Found != tc.found {
				t.Fatalf("Found=%v want %v", got.Found, tc.found)
			}
			if !tc.found {
				return
			}
			if got.Step != tc.step || got.TotalSteps != tc.total {
				t.Fatalf("steps=%d/%d want %d/%d", got.Step, got.TotalSteps, tc.step, tc.total)
			}
			if got.ETASeconds != tc.eta || got.HasETA != tc.hasETA {
				t.Fatalf("eta=(%d,%v) want (%d,%v)", got.ETASeconds, got.HasETA, tc.eta, tc.hasETA)
			}
			if got.StepRate != tc.stepRate {
				t.Fatalf("StepRate=%q want %q", got.StepRate, tc.stepRate)
			}
		})
	}
}

func appendFile(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open append: %v", err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatalf("write append: %v", err)
	}
}

func waitTaskStatus(t *testing.T, m *Manager, id, want string) *Task {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, ok := m.Get(id)
		if ok && got.Status == want {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, _ := m.Get(id)
	t.Fatalf("timeout waiting for status=%s, got=%+v", want, got)
	return nil
}

func TestOffsetIsolationAndStageTransitions(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "h3_image.log")
	// Pre-populate historical log from a previous request
	appendFile(t, logFile, "\r100%|██████████| 6/6 [03:02<00:00, 30.35s/it]\n")

	var clockMu sync.Mutex
	now := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	mgr := NewManager(map[string]int{"image": 1})
	mgr.SetLogsDir(dir)
	mgr.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	startedCh := make(chan struct{})
	releaseCh := make(chan struct{})
	task := mgr.Submit("image", "test prompt", map[string]any{"size": "1024x1024"}, 10*time.Second, func(ctx context.Context) (map[string]any, error) {
		close(startedCh)
		<-releaseCh
		return map[string]any{"ok": true}, nil
	})

	<-startedCh
	snap := waitTaskStatus(t, mgr, task.ID, StatusRunning)
	// Must NOT leak historical 6/6 from before logOffset
	if snap.Stage != StageEncoding || snap.Progress != 5 || snap.Step != 0 || snap.TotalSteps != 0 {
		t.Fatalf("expected isolated encoding stage, got stage=%s progress=%d step=%d/%d", snap.Stage, snap.Progress, snap.Step, snap.TotalSteps)
	}

	// 0/6 emitted
	appendFile(t, logFile, "\x1b[0;36m(DiffusionWorker pid=1)\x1b[0;0m \r  0%|          | 0/6 [00:00<?, ?it/s]")
	snap, _ = mgr.Get(task.ID)
	if snap.Stage != StageDiffusing || snap.Progress != 8 || snap.Step != 0 || snap.TotalSteps != 6 || snap.ETASeconds != -1 {
		t.Fatalf("unexpected 0/6 state: %+v", snap)
	}

	// 3/6 emitted
	appendFile(t, logFile, "\r 50%|█████     | 3/6 [01:31<01:31, 30.40s/it]")
	snap, _ = mgr.Get(task.ID)
	if snap.Stage != StageDiffusing || snap.Progress != 50 || snap.Step != 3 || snap.TotalSteps != 6 {
		t.Fatalf("unexpected 3/6 state: %+v", snap)
	}
	if snap.StepRate != "30.4s/步" || snap.ETASeconds != 91 {
		t.Fatalf("unexpected rate/eta: rate=%q eta=%d", snap.StepRate, snap.ETASeconds)
	}
	if !strings.Contains(snap.ProgressDetail, "第 3 / 6 步") || !strings.Contains(snap.ProgressDetail, "30.4s/步") {
		t.Fatalf("unexpected detail: %q", snap.ProgressDetail)
	}

	// Smooth ETA decay without new step, and clamp at 0
	advance(15 * time.Second)
	snap, _ = mgr.Get(task.ID)
	if snap.ETASeconds != 76 {
		t.Fatalf("expected smoothed ETA=76, got %d", snap.ETASeconds)
	}
	advance(200 * time.Second)
	snap, _ = mgr.Get(task.ID)
	if snap.ETASeconds != 0 {
		t.Fatalf("expected clamped ETA=0, got %d", snap.ETASeconds)
	}

	// 6/6 emitted -> decoding stage while waiting for HTTP response
	appendFile(t, logFile, "\r100%|██████████| 6/6 [03:02<00:00, 30.35s/it]")
	snap, _ = mgr.Get(task.ID)
	if snap.Stage != StageDecoding || snap.Progress != 95 || snap.Step != 6 || snap.TotalSteps != 6 {
		t.Fatalf("unexpected 6/6 decoding state: %+v", snap)
	}

	// Complete task -> done
	close(releaseCh)
	snap = waitTaskStatus(t, mgr, task.ID, StatusSucceeded)
	if snap.Stage != StageDone || snap.Progress != 100 || snap.Step != 6 || snap.TotalSteps != 6 || snap.ETASeconds != 0 {
		t.Fatalf("unexpected done state: %+v", snap)
	}
}

func TestLogRotationAndMissingFileFallback(t *testing.T) {
	// 1. Missing log file -> graceful degradation
	mgrMissing := NewManager(map[string]int{"video": 1})
	mgrMissing.SetLogsDir(filepath.Join(t.TempDir(), "nonexistent-dir"))

	started := make(chan struct{})
	done := make(chan struct{})
	tk := mgrMissing.Submit("video", "ocean sunset", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		close(started)
		<-done
		return map[string]any{"ok": true}, nil
	})
	<-started
	snap := waitTaskStatus(t, mgrMissing, tk.ID, StatusRunning)
	if snap.Stage != StageEncoding || snap.StageLabel != "推理计算中" || snap.Progress != 5 || snap.ETASeconds != -1 {
		t.Fatalf("unexpected fallback state: %+v", snap)
	}
	close(done)
	waitTaskStatus(t, mgrMissing, tk.ID, StatusSucceeded)

	// 2. Log file truncated / rotated while running -> offset resets to 0
	dir := t.TempDir()
	logPath := filepath.Join(dir, "h3_video.log")
	appendFile(t, logPath, strings.Repeat("old log padding line\n", 40))

	mgrRot := NewManager(map[string]int{"video": 1})
	mgrRot.SetLogsDir(dir)
	s2 := make(chan struct{})
	d2 := make(chan struct{})
	tk2 := mgrRot.Submit("video", "rotate test", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		close(s2)
		<-d2
		return map[string]any{"ok": true}, nil
	})
	<-s2
	waitTaskStatus(t, mgrRot, tk2.ID, StatusRunning)

	// Truncate and write shorter new progress (size < old offset)
	if err := os.WriteFile(logPath, []byte("\r 50%|█████     | 2/4 [00:10<00:10, 5.00s/it]\n"), 0o644); err != nil {
		t.Fatalf("truncate log: %v", err)
	}
	snap2, _ := mgrRot.Get(tk2.ID)
	if snap2.Stage != StageDiffusing || snap2.Step != 2 || snap2.TotalSteps != 4 || snap2.StepRate != "5.00s/步" {
		t.Fatalf("expected rotated log to be parsed, got %+v", snap2)
	}
	close(d2)
	waitTaskStatus(t, mgrRot, tk2.ID, StatusSucceeded)
}

func TestQueuePositionAndConcurrentHTTPAPI(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "h3_image.log")
	appendFile(t, logPath, "boot ok\n")

	mgr := NewManager(map[string]int{"image": 1})
	mgr.SetLogsDir(dir)

	started1 := make(chan struct{})
	release1 := make(chan struct{})
	release2 := make(chan struct{})
	release3 := make(chan struct{})

	t1 := mgr.Submit("image", "p1", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		close(started1)
		<-release1
		return map[string]any{"n": 1}, nil
	})
	<-started1
	waitTaskStatus(t, mgr, t1.ID, StatusRunning)
	time.Sleep(2 * time.Millisecond)

	t2 := mgr.Submit("image", "p2", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		<-release2
		return map[string]any{"n": 2}, nil
	})
	time.Sleep(2 * time.Millisecond)

	t3 := mgr.Submit("image", "p3", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		<-release3
		return map[string]any{"n": 3}, nil
	})

	appendFile(t, logPath, "\r 33%|███       | 2/6 [01:00<02:00, 30.00s/it]")

	// Concurrent HTTP GET /api/tasks and /api/tasks/{id} under -race
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			mgr.HandleTasks(rec, httptest.NewRequest(http.MethodGet, "/api/tasks?kind=image", nil))
			if rec.Code != http.StatusOK {
				t.Errorf("GET /api/tasks status=%d", rec.Code)
			}
		}()
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			mgr.HandleTasks(rec, httptest.NewRequest(http.MethodGet, "/api/tasks/"+t1.ID, nil))
			if rec.Code != http.StatusOK {
				t.Errorf("GET /api/tasks/{id} status=%d", rec.Code)
			}
		}()
	}
	wg.Wait()

	rec := httptest.NewRecorder()
	mgr.HandleTasks(rec, httptest.NewRequest(http.MethodGet, "/api/tasks?kind=image", nil))
	var payload struct {
		Tasks []Task `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal tasks: %v", err)
	}
	byID := make(map[string]Task, len(payload.Tasks))
	for _, tk := range payload.Tasks {
		byID[tk.ID] = tk
	}
	if byID[t1.ID].Step != 2 || byID[t1.ID].TotalSteps != 6 || byID[t1.ID].Stage != StageDiffusing {
		t.Fatalf("unexpected t1 in HTTP list: %+v", byID[t1.ID])
	}
	if byID[t2.ID].QueuePosition != 1 || !strings.Contains(byID[t2.ID].StageLabel, "前方第 1 位") {
		t.Fatalf("unexpected t2 queue position: %+v", byID[t2.ID])
	}
	if byID[t3.ID].QueuePosition != 2 || !strings.Contains(byID[t3.ID].StageLabel, "前方第 2 位") {
		t.Fatalf("unexpected t3 queue position: %+v", byID[t3.ID])
	}

	close(release1)
	close(release2)
	close(release3)
	waitTaskStatus(t, mgr, t3.ID, StatusSucceeded)
}

func TestCurrentLogSizeAndProbeLogProgress(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "h3_video.log")
	appendFile(t, logPath, "init engine ok\n")

	mgr := NewManager(map[string]int{"video": 1})
	mgr.SetLogsDir(dir)

	off := mgr.CurrentLogSize("video")
	if off <= 0 {
		t.Fatalf("expected positive log size, got %d", off)
	}
	if _, _, _, _, found := mgr.ProbeLogProgress("video", off); found {
		t.Fatalf("expected no tqdm progress yet from offset")
	}

	appendFile(t, logPath, "\r 38%|███▊      | 3/8 [02:40<04:26, 53.30s/it]\n")
	step, total, rate, etaSec, found := mgr.ProbeLogProgress("video", off)
	if !found || step != 3 || total != 8 || rate != "53.3s/步" || etaSec != 266 {
		t.Fatalf("unexpected probed tqdm: found=%v step=%d/%d rate=%q eta=%d", found, step, total, rate, etaSec)
	}
	if got := mgr.CurrentLogSize("missing_kind"); got != 0 {
		t.Fatalf("expected 0 for unconfigured kind, got %d", got)
	}
}
