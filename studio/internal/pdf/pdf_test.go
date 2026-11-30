package pdf

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCropAndResizeJPEGDataURL(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "page_001.png")
	dst := filepath.Join(dir, "crop.png")

	img := image.NewRGBA(image.Rect(0, 0, 2000, 1000))
	for y := 0; y < 1000; y++ {
		for x := 0; x < 2000; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 40, G: 120, B: 200, A: 255})
		}
	}
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	if err := CropImage(src, dst, 0.25, 0.2, 0.5, 0.5); err != nil {
		t.Fatalf("裁切失败: %v", err)
	}
	cf, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer cf.Close()
	cfg, err := png.DecodeConfig(cf)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 1000 || cfg.Height != 500 {
		t.Fatalf("期望裁切尺寸 1000x500, 实际 %dx%d", cfg.Width, cfg.Height)
	}

	if err := CropImage(src, dst, 0.1, 0.1, 0.001, 0.2); err == nil {
		t.Fatalf("过小选区应返回错误")
	}

	dataURL, err := ResizeToJPEGDataURL(src, 1024, 80)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dataURL, "data:image/jpeg;base64,") {
		t.Fatalf("JPEG DataURL 前缀错误")
	}
}
