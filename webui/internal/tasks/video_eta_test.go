package tasks

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestVideoCacheDiT20StepsMonotonicETA(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "h3_video.log")
	appendFile(t, logFile, "boot ok\n")

	now := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)
	mgr := NewManager(map[string]int{"video": 1})
	mgr.SetLogsDir(dir)
	mgr.nowFn = func() time.Time { return now }

	started := make(chan struct{})
	release := make(chan struct{})
	tk := mgr.Submit("video", "ref2va 10s", map[string]any{"duration": 10.0, "task": "ref2va"}, 30*time.Second, func(ctx context.Context) (map[string]any, error) {
		close(started)
		<-release
		return map[string]any{"ok": true}, nil
	})
	<-started
	waitTaskStatus(t, mgr, tk.ID, StatusRunning)

	// Replay real 20-step Cache-DiT log from h3_video.log (31s heavy steps, ~0.8s cached steps).
	events := []struct {
		atSec int
		line  string
	}{
		{0, "\r  0%|          | 0/20 [00:00<?, ?it/s]"},
		{30, "\r  5%|▌         | 1/20 [00:30<09:42, 30.65s/it]"},
		{31, "\r 10%|█         | 2/20 [00:31<03:55, 13.08s/it]"},
		{62, "\r 15%|█▌        | 3/20 [01:02<05:59, 21.17s/it]"},
		{63, "\r 20%|██        | 4/20 [01:03<03:29, 13.12s/it]"},
		{64, "\r 25%|██▌       | 5/20 [01:03<02:10,  8.68s/it]"},
		{94, "\r 30%|███       | 6/20 [01:34<03:47, 16.24s/it]"},
		{95, "\r 35%|███▌      | 7/20 [01:35<02:25, 11.20s/it]"},
		{96, "\r 40%|████      | 8/20 [01:36<01:34,  7.89s/it]"},
		{127, "\r 45%|████▌     | 9/20 [02:07<02:46, 15.15s/it]"},
		{128, "\r 50%|█████     | 10/20 [02:08<01:47, 10.72s/it]"},
		{129, "\r 55%|█████▌    | 11/20 [02:09<01:09,  7.69s/it]"},
		{130, "\r 60%|██████    | 12/20 [02:09<00:44,  5.59s/it]"},
		{160, "\r 65%|██████▌   | 13/20 [02:40<01:33, 13.33s/it]"},
		{161, "\r 70%|███████   | 14/20 [02:41<00:57,  9.55s/it]"},
		{162, "\r 75%|███████▌  | 15/20 [02:42<00:34,  6.91s/it]"},
		{163, "\r 80%|████████  | 16/20 [02:43<00:20,  5.07s/it]"},
		{194, "\r 85%|████████▌ | 17/20 [03:14<00:38, 12.95s/it]"},
		{195, "\r 90%|█████████ | 18/20 [03:15<00:18,  9.30s/it]"},
		{226, "\r 95%|█████████▌| 19/20 [03:46<00:15, 15.91s/it]"},
		{257, "\r100%|██████████| 20/20 [04:17<00:00, 12.90s/it]"},
	}

	base := now
	prevETA := -1
	for i, ev := range events {
		// Also probe mid-heavy-step waits before steps 17, 19, 20 to verify no premature zero.
		if i > 1 && ev.atSec-events[i-1].atSec > 10 {
			now = base.Add(time.Duration(ev.atSec-2) * time.Second)
			mid, _ := mgr.Get(tk.ID)
			if mid.ETASeconds <= 0 {
				t.Fatalf("premature ETA<=0 during step %d heavy wait: %+v", i-1, mid)
			}
			if prevETA >= 0 && mid.ETASeconds > prevETA {
				t.Fatalf("ETA bounced up mid-step: prev=%d got=%d", prevETA, mid.ETASeconds)
			}
			prevETA = mid.ETASeconds
		}

		now = base.Add(time.Duration(ev.atSec) * time.Second)
		appendFile(t, logFile, ev.line)
		snap, _ := mgr.Get(tk.ID)
		if ev.atSec == 0 {
			if snap.ETASeconds != -1 || snap.Stage != StageDiffusing {
				t.Fatalf("step 0 state mismatch: %+v", snap)
			}
			continue
		}
		if prevETA >= 0 && snap.ETASeconds > prevETA {
			t.Fatalf("ETA bounced up at t=%ds (step %d): prev=%d got=%d", ev.atSec, snap.Step, prevETA, snap.ETASeconds)
		}
		prevETA = snap.ETASeconds
		if snap.Step < 20 && snap.ETASeconds <= 0 {
			t.Fatalf("premature ETA<=0 at step %d/20: eta=%d", snap.Step, snap.ETASeconds)
		}
		if snap.Step == 20 {
			if snap.Stage != StageDecoding || snap.ETASeconds <= 0 {
				t.Fatalf("expected decoding stage with positive tail ETA, got stage=%s eta=%d", snap.Stage, snap.ETASeconds)
			}
		}
	}

	// Decoding decays smoothly down to 0 over 31s.
	now = base.Add(270 * time.Second)
	decMid, _ := mgr.Get(tk.ID)
	if decMid.ETASeconds > prevETA || decMid.ETASeconds <= 0 {
		t.Fatalf("decoding mid ETA unexpected: prev=%d got=%d", prevETA, decMid.ETASeconds)
	}
	now = base.Add(295 * time.Second)
	decEnd, _ := mgr.Get(tk.ID)
	if decEnd.ETASeconds != 0 || decEnd.Stage != StageDecoding {
		t.Fatalf("expected decoding ETA=0 after tail elapsed, got stage=%s eta=%d", decEnd.Stage, decEnd.ETASeconds)
	}

	close(release)
	waitTaskStatus(t, mgr, tk.ID, StatusSucceeded)
}

func TestVideoUniform4StepsAccuracy(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "h3_video.log")
	appendFile(t, logFile, "boot ok\n")

	now := time.Date(2026, 11, 29, 11, 5, 0, 0, time.UTC)
	mgr := NewManager(map[string]int{"video": 1})
	mgr.SetLogsDir(dir)
	mgr.nowFn = func() time.Time { return now }

	started := make(chan struct{})
	release := make(chan struct{})
	tk := mgr.Submit("video", "fl2va 8s", map[string]any{"duration": 8.0, "task": "fl2va"}, 30*time.Second, func(ctx context.Context) (map[string]any, error) {
		close(started)
		<-release
		return map[string]any{"ok": true}, nil
	})
	<-started
	waitTaskStatus(t, mgr, tk.ID, StatusRunning)

	base := now
	lines := []struct {
		sec  int
		text string
	}{
		{12, "\r 25%|██▌       | 1/4 [00:12<00:36, 12.19s/it]"},
		{24, "\r 50%|█████     | 2/4 [00:24<00:24, 12.24s/it]"},
		{37, "\r 75%|███████▌  | 3/4 [00:37<00:12, 12.25s/it]"},
		{49, "\r100%|██████████| 4/4 [00:49<00:00, 12.25s/it]"},
	}
	prevETA := -1
	for _, item := range lines {
		now = base.Add(time.Duration(item.sec) * time.Second)
		appendFile(t, logFile, item.text)
		snap, _ := mgr.Get(tk.ID)
		if prevETA >= 0 && snap.ETASeconds > prevETA {
			t.Fatalf("4-step ETA bounced up at t=%ds: prev=%d got=%d", item.sec, prevETA, snap.ETASeconds)
		}
		prevETA = snap.ETASeconds
		if item.sec == 12 && (snap.ETASeconds < 50 || snap.ETASeconds > 70) {
			t.Fatalf("expected step 1 ETA ~60s (36s denoise + 24s decode), got %d", snap.ETASeconds)
		}
	}

	close(release)
	waitTaskStatus(t, mgr, tk.ID, StatusSucceeded)
}
