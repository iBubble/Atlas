package gallery

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMusicGallerySaveFilterRangeDeleteAndBatchDownload(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	flacData := []byte("fLaC0123456789abcdef-mock-audio-stream")
	saved, err := store.Save("music", "yue2_test_01.flac", flacData, ItemMetadata{
		Prompt:    "indie pop guitar upbeat",
		Model:     "YuE2-3B",
		Style:     "indie pop, acoustic guitar, warm vocal",
		Lyrics:    "[verse]\nSunlight on the street",
		ABC:       "X:1\nT:Test\nM:4/4\nK:C\nCDEF|",
		DurationS: 42.5,
		Params: map[string]any{
			"cot":    "full",
			"format": "flac",
		},
	})
	if err != nil {
		t.Fatalf("Save music flac: %v", err)
	}
	if saved.URL != "/outputs/music/yue2_test_01.flac" || saved.MediaType != "music" {
		t.Fatalf("unexpected saved meta: %+v", saved)
	}
	if _, err := store.Save("music", "yue2_test_02.wav", []byte("RIFF-WAV"), ItemMetadata{Prompt: "wav"}); err != nil {
		t.Fatalf("Save music wav: %v", err)
	}
	if _, err := store.Save("music", "yue2_test_03.mp3", []byte("ID3-MP3"), ItemMetadata{Prompt: "mp3"}); err != nil {
		t.Fatalf("Save music mp3: %v", err)
	}
	if _, err := store.Save("images", "cover.png", []byte("PNG"), ItemMetadata{Prompt: "img"}); err != nil {
		t.Fatalf("Save image: %v", err)
	}
	if _, err := store.Save("music", "bad.exe", []byte("NOPE"), ItemMetadata{}); err == nil {
		t.Fatal("expected unsupported audio extension to fail")
	}

	// Filter by ?kind=music
	recKind := httptest.NewRecorder()
	store.HandleAPI(recKind, httptest.NewRequest(http.MethodGet, "/api/gallery?kind=music", nil))
	if recKind.Code != http.StatusOK {
		t.Fatalf("GET ?kind=music status=%d", recKind.Code)
	}
	var respKind struct {
		Items []ItemMetadata `json:"items"`
	}
	if err := json.Unmarshal(recKind.Body.Bytes(), &respKind); err != nil || len(respKind.Items) != 3 {
		t.Fatalf("expected 3 music items via kind=music, got len=%d err=%v", len(respKind.Items), err)
	}
	var foundFlac *ItemMetadata
	for i := range respKind.Items {
		if respKind.Items[i].Filename == "yue2_test_01.flac" {
			foundFlac = &respKind.Items[i]
		}
	}
	if foundFlac == nil || foundFlac.ABC == "" || foundFlac.Style == "" || foundFlac.Lyrics == "" || foundFlac.DurationS != 42.5 {
		t.Fatalf("music metadata fields lost: %+v", foundFlac)
	}

	// Range 206 streaming playback
	reqRange := httptest.NewRequest(http.MethodGet, "/outputs/music/yue2_test_01.flac", nil)
	reqRange.Header.Set("Range", "bytes=0-9")
	recRange := httptest.NewRecorder()
	store.HandleFile(recRange, reqRange)
	if recRange.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", recRange.Code)
	}
	if !bytes.Equal(recRange.Body.Bytes(), flacData[:10]) {
		t.Fatalf("range body mismatch: got %q want %q", recRange.Body.String(), string(flacData[:10]))
	}

	// Batch download ZIP includes music item
	dlBody := `{"items":[{"media_type":"music","filename":"yue2_test_01.flac"},{"media_type":"images","filename":"cover.png"}]}`
	recZip := httptest.NewRecorder()
	store.HandleBatchDownload(recZip, httptest.NewRequest(http.MethodPost, "/api/gallery/batch-download", strings.NewReader(dlBody)))
	if recZip.Code != http.StatusOK {
		t.Fatalf("batch download music failed: %d %s", recZip.Code, recZip.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(recZip.Body.Bytes()), int64(recZip.Body.Len()))
	if err != nil || len(zr.File) != 2 {
		t.Fatalf("unexpected zip entries: count=%d err=%v", len(zr.File), err)
	}

	// Clear music category leaves image intact
	recClr := httptest.NewRecorder()
	store.HandleBatchDelete(recClr, httptest.NewRequest(http.MethodPost, "/api/gallery/batch-delete", strings.NewReader(`{"clear_type":"music"}`)))
	if recClr.Code != http.StatusOK {
		t.Fatalf("clear_type=music failed: %d %s", recClr.Code, recClr.Body.String())
	}
	leftMusic, _ := store.List("music")
	leftImg, _ := store.List("images")
	if len(leftMusic) != 0 || len(leftImg) != 1 {
		t.Fatalf("expected 0 music and 1 image after clear music, got music=%d img=%d", len(leftMusic), len(leftImg))
	}
}
