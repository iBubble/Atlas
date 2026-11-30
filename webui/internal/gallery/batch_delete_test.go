package gallery

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestGallerySingleAndBatchDelete(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	mustSave := func(mt, fn string) {
		t.Helper()
		if _, err := store.Save(mt, fn, []byte("DATA-"+fn), ItemMetadata{Prompt: fn}); err != nil {
			t.Fatalf("Save %s/%s: %v", mt, fn, err)
		}
	}
	mustSave("images", "a.png")
	mustSave("images", "b.png")
	mustSave("images", "c.png")
	mustSave("videos", "v1.mp4")

	// 1. Single DELETE /api/gallery/{type}/{filename}
	rec1 := httptest.NewRecorder()
	store.HandleAPI(rec1, httptest.NewRequest(http.MethodDelete, "/api/gallery/images/a.png", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("single delete failed: %d %s", rec1.Code, rec1.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "images", "a.png")); !os.IsNotExist(err) {
		t.Fatalf("expected a.png deleted")
	}
	if _, err := os.Stat(filepath.Join(dir, "images", "a.png.json")); !os.IsNotExist(err) {
		t.Fatalf("expected a.png.json deleted")
	}

	// 2. Traversal attack in batch-delete -> strictly 400 and refuses partial deletion
	recBad := httptest.NewRecorder()
	bodyBad := `{"items":[{"media_type":"images","filename":"b.png"},{"media_type":"images","filename":"../escape.png"}]}`
	store.HandleBatchDelete(recBad, httptest.NewRequest(http.MethodPost, "/api/gallery/batch-delete", strings.NewReader(bodyBad)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal batch delete, got %d: %s", recBad.Code, recBad.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "images", "b.png")); err != nil {
		t.Fatalf("b.png must NOT be deleted when batch contains invalid path")
	}

	// 3. Invalid clear_type -> 400
	recBadClr := httptest.NewRecorder()
	store.HandleBatchDelete(recBadClr, httptest.NewRequest(http.MethodPost, "/api/gallery/batch-delete", strings.NewReader(`{"clear_type":"../etc"}`)))
	if recBadClr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid clear_type, got %d", recBadClr.Code)
	}

	// 4. Valid batch-delete items (one exists, one missing)
	recBatch := httptest.NewRecorder()
	bodyOK := `{"items":[{"media_type":"images","filename":"b.png"},{"media_type":"images","filename":"missing.png"}]}`
	store.HandleAPI(recBatch, httptest.NewRequest(http.MethodPost, "/api/gallery/batch-delete", strings.NewReader(bodyOK)))
	if recBatch.Code != http.StatusOK {
		t.Fatalf("batch delete failed: %d %s", recBatch.Code, recBatch.Body.String())
	}
	var out struct {
		Deleted int      `json:"deleted"`
		Failed  []string `json:"failed"`
	}
	_ = json.Unmarshal(recBatch.Body.Bytes(), &out)
	if out.Deleted != 1 || len(out.Failed) != 1 {
		t.Fatalf("unexpected batch result: %+v", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "images", "b.png")); !os.IsNotExist(err) {
		t.Fatalf("expected b.png deleted")
	}

	// 5. Clear images only -> c.png deleted, v1.mp4 preserved
	recClrImg := httptest.NewRecorder()
	store.HandleBatchDelete(recClrImg, httptest.NewRequest(http.MethodPost, "/api/gallery/batch-delete", strings.NewReader(`{"clear_type":"images"}`)))
	if recClrImg.Code != http.StatusOK {
		t.Fatalf("clear images failed: %d %s", recClrImg.Code, recClrImg.Body.String())
	}
	imgs, _ := store.List("images")
	vids, _ := store.List("videos")
	if len(imgs) != 0 || len(vids) != 1 {
		t.Fatalf("expected 0 images and 1 video after clear images, got imgs=%d vids=%d", len(imgs), len(vids))
	}

	// 6. Clear all -> videos also cleared
	recClrAll := httptest.NewRecorder()
	store.HandleBatchDelete(recClrAll, httptest.NewRequest(http.MethodPost, "/api/gallery/batch-delete", strings.NewReader(`{"clear_type":"all"}`)))
	if recClrAll.Code != http.StatusOK {
		t.Fatalf("clear all failed: %d %s", recClrAll.Code, recClrAll.Body.String())
	}
	all, _ := store.List("")
	if len(all) != 0 {
		t.Fatalf("expected empty gallery after clear all, got %d", len(all))
	}
}

func TestGalleryBatchDeleteConcurrentRace(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	for i := 0; i < 12; i++ {
		_, _ = store.Save("images", fmt.Sprintf("race_%02d.png", i), []byte("PNG"), ItemMetadata{Prompt: "r"})
	}
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 3; j++ {
				fn := fmt.Sprintf("race_%02d.png", idx*3+j)
				req := httptest.NewRequest(http.MethodPost, "/api/gallery/batch-delete", strings.NewReader(`{"items":[{"media_type":"images","filename":"`+fn+`"}]}`))
				rec := httptest.NewRecorder()
				store.HandleBatchDelete(rec, req)
				_, _ = store.List("images")
			}
		}(g)
	}
	wg.Wait()
	left, _ := store.List("images")
	if len(left) != 0 {
		t.Fatalf("expected 0 files remaining after concurrent delete, got %d", len(left))
	}
}
