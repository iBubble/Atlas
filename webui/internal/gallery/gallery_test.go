package gallery

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStoreSaveListAndPathTraversalProtection(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	meta, err := store.Save("images", "sample_test.png", []byte("fake-png-bytes"), ItemMetadata{
		Prompt: "test prompt",
		Model:  "MiniMax-H3-Image",
	})
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if meta.URL != "/outputs/images/sample_test.png" {
		t.Fatalf("unexpected url: %s", meta.URL)
	}

	items, err := store.List("images")
	if err != nil || len(items) != 1 || items[0].Prompt != "test prompt" {
		t.Fatalf("unexpected list: %+v, err=%v", items, err)
	}

	if _, err := store.Save("images", "../escape.png", []byte("x"), ItemMetadata{}); err == nil {
		t.Fatal("expected traversal filename to fail")
	}

	rec := httptest.NewRecorder()
	store.HandleFile(rec, httptest.NewRequest(http.MethodGet, "/outputs/images/../../etc/passwd", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal request, got %d", rec.Code)
	}

	recOK := httptest.NewRecorder()
	store.HandleFile(recOK, httptest.NewRequest(http.MethodGet, "/outputs/images/sample_test.png", nil))
	if recOK.Code != http.StatusOK || recOK.Body.String() != "fake-png-bytes" {
		t.Fatalf("expected 200 serving image, got %d body=%q", recOK.Code, recOK.Body.String())
	}
}
