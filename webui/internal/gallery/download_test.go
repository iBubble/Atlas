package gallery

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandleFileDownloadHeader(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	payload := []byte("fake-png-content")
	if _, err := store.Save("images", "sample.png", payload, ItemMetadata{Prompt: "dl"}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	recInline := httptest.NewRecorder()
	store.HandleFile(recInline, httptest.NewRequest(http.MethodGet, "/outputs/images/sample.png", nil))
	if recInline.Code != http.StatusOK {
		t.Fatalf("inline status=%d", recInline.Code)
	}
	if cd := recInline.Header().Get("Content-Disposition"); cd != "" {
		t.Fatalf("expected empty Content-Disposition for inline preview, got %q", cd)
	}

	recDL := httptest.NewRecorder()
	store.HandleFile(recDL, httptest.NewRequest(http.MethodGet, "/outputs/images/sample.png?download=1", nil))
	if recDL.Code != http.StatusOK {
		t.Fatalf("download status=%d", recDL.Code)
	}
	if cd := recDL.Header().Get("Content-Disposition"); cd != "attachment; filename=sample.png" {
		t.Fatalf("unexpected Content-Disposition: %q", cd)
	}
	if !bytes.Equal(recDL.Body.Bytes(), payload) {
		t.Fatalf("body mismatch: got %q", recDL.Body.Bytes())
	}
}

func TestHandleBatchDownload(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if _, err := store.Save("images", "a.png", []byte("IMG-A"), ItemMetadata{Prompt: "a"}); err != nil {
		t.Fatalf("Save a.png: %v", err)
	}
	if _, err := store.Save("videos", "v1.mp4", []byte("VID-1"), ItemMetadata{Prompt: "v"}); err != nil {
		t.Fatalf("Save v1.mp4: %v", err)
	}

	// 1. Method not allowed -> 405
	rec405 := httptest.NewRecorder()
	store.HandleBatchDownload(rec405, httptest.NewRequest(http.MethodGet, "/api/gallery/batch-download", nil))
	if rec405.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec405.Code)
	}

	// 2. Empty items -> 400
	recEmpty := httptest.NewRecorder()
	store.HandleBatchDownload(recEmpty, httptest.NewRequest(http.MethodPost, "/api/gallery/batch-download", strings.NewReader(`{"items":[]}`)))
	if recEmpty.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty items, got %d", recEmpty.Code)
	}

	// 3. Path traversal -> 400
	recBad := httptest.NewRecorder()
	store.HandleBatchDownload(recBad, httptest.NewRequest(http.MethodPost, "/api/gallery/batch-download", strings.NewReader(`{"items":[{"media_type":"images","filename":"../secret.png"}]}`)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal, got %d", recBad.Code)
	}

	// 4. All missing -> 404
	rec404 := httptest.NewRecorder()
	store.HandleBatchDownload(rec404, httptest.NewRequest(http.MethodPost, "/api/gallery/batch-download", strings.NewReader(`{"items":[{"media_type":"images","filename":"nope.png"}]}`)))
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on missing files, got %d", rec404.Code)
	}

	// 5. Valid 1 image + 1 video + duplicate -> 200 ZIP (zip.Store)
	bodyOK := `{"items":[{"media_type":"images","filename":"a.png"},{"media_type":"videos","filename":"v1.mp4"},{"media_type":"images","filename":"a.png"}]}`
	recOK := httptest.NewRecorder()
	store.HandleAPI(recOK, httptest.NewRequest(http.MethodPost, "/api/gallery/batch-download", strings.NewReader(bodyOK)))
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 zip, got %d: %s", recOK.Code, recOK.Body.String())
	}
	if ct := recOK.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if cd := recOK.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment; filename=srvor_gallery_") || !strings.HasSuffix(cd, ".zip") {
		t.Fatalf("unexpected Content-Disposition: %q", cd)
	}

	zr, err := zip.NewReader(bytes.NewReader(recOK.Body.Bytes()), int64(recOK.Body.Len()))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	if len(zr.File) != 2 {
		t.Fatalf("expected 2 unique entries in zip, got %d", len(zr.File))
	}
	got := map[string]string{}
	for _, f := range zr.File {
		if f.Method != zip.Store {
			t.Fatalf("expected zip.Store for %s, got method %d", f.Name, f.Method)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(rc)
		_ = rc.Close()
		got[f.Name] = buf.String()
	}
	if got["images/a.png"] != "IMG-A" || got["videos/v1.mp4"] != "VID-1" {
		t.Fatalf("unexpected zip entries: %+v", got)
	}
}
