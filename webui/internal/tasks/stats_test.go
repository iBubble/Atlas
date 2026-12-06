package tasks

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSnapshotStatsEmptyAndActiveQueueDetails(t *testing.T) {
	mgr := NewManager(map[string]int{"music": 1, "voiceclone": 1})
	mgr.BindConcurrencyGroup("npu5", 1, "z_image", "qwen_edit", "image")
	mgr.BindConcurrencyGroup("npu67", 1, "video", "recast", "mtv")

	empty := mgr.SnapshotStats()
	if empty.Tasks == nil || len(empty.Tasks) != 0 {
		t.Fatalf("expected non-nil empty tasks slice, got %+v", empty.Tasks)
	}
	rawEmpty, err := json.Marshal(empty)
	if err != nil || !strings.Contains(string(rawEmpty), `"tasks":[]`) {
		t.Fatalf("expected tasks:[] in json, got %s err=%v", string(rawEmpty), err)
	}

	started67 := make(chan struct{})
	started5 := make(chan struct{})
	release := make(chan struct{})
	var once67, once5 sync.Once

	mgr.Submit("mtv", "霓虹雨夜城市漫步\n分镜合集", nil, time.Minute, func(ctx context.Context) (map[string]any, error) {
		once67.Do(func() { close(started67) })
		<-release
		return map[string]any{"ok": true}, nil
	})
	<-started67
	longPrompt := strings.Repeat("山水画卷", 20)
	mgr.Submit("video", longPrompt, nil, time.Minute, func(ctx context.Context) (map[string]any, error) {
		<-release
		return map[string]any{"ok": true}, nil
	})
	mgr.Submit("recast", "主角替换为机械战甲", nil, time.Minute, func(ctx context.Context) (map[string]any, error) {
		<-release
		return map[string]any{"ok": true}, nil
	})
	mgr.Submit("z_image", "赛博朋克茶馆", nil, time.Minute, func(ctx context.Context) (map[string]any, error) {
		once5.Do(func() { close(started5) })
		<-release
		return map[string]any{"ok": true}, nil
	})
	<-started5

	var wg sync.WaitGroup
	var snap QueueStats
	var snapMu sync.Mutex
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := mgr.SnapshotStats()
			snapMu.Lock()
			snap = s
			snapMu.Unlock()
		}()
	}
	wg.Wait()

	if snap.Running != 2 || snap.Queued != 2 || len(snap.Tasks) != 4 {
		t.Fatalf("expected 2 running 2 queued (4 tasks), got running=%d queued=%d len=%d", snap.Running, snap.Queued, len(snap.Tasks))
	}
	// 排序验证：running 优先，随后 queued 按 npu67 queue_position 1, 2
	if snap.Tasks[0].Status != StatusRunning || snap.Tasks[1].Status != StatusRunning {
		t.Fatalf("expected running tasks first: %+v", snap.Tasks)
	}
	if snap.Tasks[2].Kind != "video" || snap.Tasks[2].QueuePosition != 1 || snap.Tasks[2].Route != "/video" {
		t.Fatalf("unexpected 1st queued task: %+v", snap.Tasks[2])
	}
	if len([]rune(snap.Tasks[2].Prompt)) != 61 || !strings.HasSuffix(snap.Tasks[2].Prompt, "…") {
		t.Fatalf("expected prompt truncated to 60 runes + ellipsis, got %q (runes=%d)", snap.Tasks[2].Prompt, len([]rune(snap.Tasks[2].Prompt)))
	}
	if snap.Tasks[3].Kind != "recast" || snap.Tasks[3].KindLabel != "白模换角" || snap.Tasks[3].QueuePosition != 2 || snap.Tasks[3].Route != "/recast" {
		t.Fatalf("unexpected 2nd queued task: %+v", snap.Tasks[3])
	}
	if snap.Tasks[0].Kind != "z_image" && snap.Tasks[1].Kind != "z_image" {
		t.Fatalf("expected z_image running in first 2 tasks: %+v", snap.Tasks[:2])
	}
	close(release)
}
