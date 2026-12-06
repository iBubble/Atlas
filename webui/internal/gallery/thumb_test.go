package gallery

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func makeGalleryTestPNG(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{R: uint8((x * 255) / max(1, w)), G: 140, B: 210, A: 200})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestImageAndVideoThumbnailsAndCacheCleanup(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// 1. Large PNG (1600x1200) -> downscaled 480x360 JPEG + cached + deleted cleanly
	largeItem, err := store.Save("images", "big.png", makeGalleryTestPNG(1600, 1200), ItemMetadata{Prompt: "big"})
	if err != nil || largeItem.ThumbURL != "/outputs/images/big.png?thumb=1" {
		t.Fatalf("unexpected saved image meta: err=%v item=%+v", err, largeItem)
	}
	rec := httptest.NewRecorder()
	store.HandleFile(rec, httptest.NewRequest(http.MethodGet, largeItem.ThumbURL, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "image/jpeg") || !strings.Contains(rec.Header().Get("Cache-Control"), "max-age") {
		t.Fatalf("large thumb failed: code=%d ct=%q cc=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"))
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(rec.Body.Bytes()))
	if err != nil || cfg.Width != 480 || cfg.Height != 360 {
		t.Fatalf("expected 480x360 thumb, got %dx%d err=%v", cfg.Width, cfg.Height, err)
	}
	cacheFile := filepath.Join(store.BaseDir(), ".thumbs", "images", "big.png.jpg")
	if _, statErr := os.Stat(cacheFile); statErr != nil {
		t.Fatalf("expected disk cache file %s: %v", cacheFile, statErr)
	}
	if err := store.Delete("images", "big.png"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, statErr := os.Stat(cacheFile); !os.IsNotExist(statErr) {
		t.Fatalf("expected thumb cache removed on Delete, err=%v", statErr)
	}

	// 2. Small PNG (120x90) -> serves original PNG directly
	smallItem, err := store.Save("images", "small.png", makeGalleryTestPNG(120, 90), ItemMetadata{Prompt: "small"})
	if err != nil {
		t.Fatalf("Save small: %v", err)
	}
	recSmall := httptest.NewRecorder()
	store.HandleFile(recSmall, httptest.NewRequest(http.MethodGet, smallItem.ThumbURL, nil))
	if recSmall.Code != http.StatusOK || !strings.Contains(recSmall.Header().Get("Content-Type"), "image/png") {
		t.Fatalf("expected original png for small image, code=%d ct=%q", recSmall.Code, recSmall.Header().Get("Content-Type"))
	}

	// 3. Video thumbnail callback -> cached & never returns MP4 on failure
	vidItem, err := store.Save("videos", "clip.mp4", []byte("MOCK-MP4-BYTES"), ItemMetadata{Prompt: "vid"})
	if err != nil || vidItem.ThumbURL != "/outputs/videos/clip.mp4?thumb=1" {
		t.Fatalf("unexpected video meta: err=%v item=%+v", err, vidItem)
	}
	var calls atomic.Int32
	fakeJPG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	store.SetVideoThumbFunc(func(ctx context.Context, filename string) ([]byte, error) {
		calls.Add(1)
		if filename != "clip.mp4" {
			return nil, fmt.Errorf("missing")
		}
		return fakeJPG, nil
	})

	for i := 0; i < 2; i++ {
		vr := httptest.NewRecorder()
		store.HandleFile(vr, httptest.NewRequest(http.MethodGet, vidItem.ThumbURL, nil))
		if vr.Code != http.StatusOK || !bytes.Equal(vr.Body.Bytes(), fakeJPG) {
			t.Fatalf("video thumb call %d failed: code=%d len=%d", i, vr.Code, vr.Body.Len())
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 cached videoThumbFn call, got %d", calls.Load())
	}

	_, _ = store.Save("videos", "fail.mp4", []byte("MP4-NO-THUMB"), ItemMetadata{})
	failRec := httptest.NewRecorder()
	store.HandleFile(failRec, httptest.NewRequest(http.MethodGet, "/outputs/videos/fail.mp4?thumb=1", nil))
	if failRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when video thumb fails, got %d", failRec.Code)
	}
}
