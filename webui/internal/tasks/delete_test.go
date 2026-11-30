package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"srvor-webui/internal/gallery"
)

func waitForStatus(t *testing.T, m *Manager, id, want string) *Task {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if tk, ok := m.Get(id); ok && tk.Status == want {
			return tk
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("task %s did not reach status %s", id, want)
	return nil
}

func TestDeleteTaskAndDeleteFile(t *testing.T) {
	dir := t.TempDir()
	store, err := gallery.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	m := NewManager(map[string]int{"z_image": 2, "image": 2})
	m.SetFileDeleter(store.Delete)

	// 1. Finished task deleted without deleting file
	savedKeep, err := store.Save("images", "zimg_keep.png", []byte("PNG1"), gallery.ItemMetadata{Prompt: "keep"})
	if err != nil {
		t.Fatalf("save keep: %v", err)
	}
	tKeep := m.Submit("z_image", "keep", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		return map[string]any{"item": savedKeep}, nil
	})
	waitForStatus(t, m, tKeep.ID, StatusSucceeded)

	rec := httptest.NewRecorder()
	m.HandleTasks(rec, httptest.NewRequest(http.MethodDelete, "/api/tasks/"+tKeep.ID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out1 map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out1)
	if out1["deleted"] != true || out1["id"] != tKeep.ID || out1["file_deleted"] != false {
		t.Fatalf("unexpected delete response: %#v", out1)
	}
	if _, ok := m.Get(tKeep.ID); ok {
		t.Fatalf("task %s should be removed from manager", tKeep.ID)
	}
	if _, err := os.Stat(filepath.Join(dir, "images", "zimg_keep.png")); err != nil {
		t.Fatalf("file should remain when delete_file is not set: %v", err)
	}

	// 2. Finished task deleted WITH delete_file=1 removes file + sidecar json
	savedDel, err := store.Save("images", "zimg_del.png", []byte("PNG2"), gallery.ItemMetadata{Prompt: "del"})
	if err != nil {
		t.Fatalf("save del: %v", err)
	}
	tDel := m.Submit("z_image", "del", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		return map[string]any{"item": savedDel}, nil
	})
	waitForStatus(t, m, tDel.ID, StatusSucceeded)

	rec2 := httptest.NewRecorder()
	m.HandleTasks(rec2, httptest.NewRequest(http.MethodDelete, "/api/tasks/"+tDel.ID+"?delete_file=1", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var out2 map[string]any
	_ = json.Unmarshal(rec2.Body.Bytes(), &out2)
	if out2["deleted"] != true || out2["file_deleted"] != true {
		t.Fatalf("expected file_deleted=true, got %#v", out2)
	}
	if _, err := os.Stat(filepath.Join(dir, "images", "zimg_del.png")); !os.IsNotExist(err) {
		t.Fatalf("expected media file deleted, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "images", "zimg_del.png.json")); !os.IsNotExist(err) {
		t.Fatalf("expected metadata json deleted, err=%v", err)
	}
}

func TestDeleteActiveTaskCancelsAndClearFinishedByKind(t *testing.T) {
	m := NewManager(map[string]int{"z_image": 1, "image": 1})
	deleterCalls := 0
	m.SetFileDeleter(func(mediaType, filename string) error {
		deleterCalls++
		return nil
	})

	started := make(chan struct{})
	release := make(chan struct{})
	tRun := m.Submit("z_image", "running", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		close(started)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return map[string]any{}, nil
		}
	})
	<-started

	// DELETE on running task with delete_file=1 must cancel instead of deleting record or file
	recRun := httptest.NewRecorder()
	m.HandleTasks(recRun, httptest.NewRequest(http.MethodDelete, "/api/tasks/"+tRun.ID+"?delete_file=1", nil))
	if recRun.Code != http.StatusOK {
		t.Fatalf("expected 200 cancel, got %d: %s", recRun.Code, recRun.Body.String())
	}
	var outRun map[string]any
	_ = json.Unmarshal(recRun.Body.Bytes(), &outRun)
	if outRun["canceled"] != true || outRun["deleted"] != nil {
		t.Fatalf("expected canceled response for active task, got %#v", outRun)
	}
	waitForStatus(t, m, tRun.ID, StatusCanceled)
	if deleterCalls != 0 {
		t.Fatalf("file deleter must not be called for active task cancel")
	}

	// Add a failed z_image task, an active z_image task, and a finished image task
	tFail := m.Submit("z_image", "fail", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		return nil, errors.New("boom")
	})
	waitForStatus(t, m, tFail.ID, StatusFailed)

	tOther := m.Submit("image", "other", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		return map[string]any{}, nil
	})
	waitForStatus(t, m, tOther.ID, StatusSucceeded)

	started2 := make(chan struct{})
	release2 := make(chan struct{})
	tActive := m.Submit("z_image", "active2", nil, 5*time.Second, func(ctx context.Context) (map[string]any, error) {
		close(started2)
		<-release2
		return map[string]any{}, nil
	})
	<-started2

	// Invalid kind rejected with 400
	recBad := httptest.NewRecorder()
	m.HandleTasks(recBad, httptest.NewRequest(http.MethodDelete, "/api/tasks?kind=invalid", nil))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid kind, got %d", recBad.Code)
	}

	// Clear finished for kind=z_image removes tRun(canceled) and tFail(failed), keeps tActive & tOther
	recClr := httptest.NewRecorder()
	m.HandleTasks(recClr, httptest.NewRequest(http.MethodDelete, "/api/tasks?kind=z_image", nil))
	if recClr.Code != http.StatusOK {
		t.Fatalf("expected 200 clear, got %d: %s", recClr.Code, recClr.Body.String())
	}
	var outClr map[string]any
	_ = json.Unmarshal(recClr.Body.Bytes(), &outClr)
	if outClr["deleted"] != float64(2) {
		t.Fatalf("expected 2 finished z_image tasks cleared, got %#v", outClr)
	}
	if _, ok := m.Get(tActive.ID); !ok {
		t.Fatalf("active z_image task must not be cleared")
	}
	if _, ok := m.Get(tOther.ID); !ok {
		t.Fatalf("other kind task must not be cleared")
	}
	if deleterCalls != 0 {
		t.Fatalf("ClearFinished must never delete gallery files")
	}
	close(release2)
	waitForStatus(t, m, tActive.ID, StatusSucceeded)
}
