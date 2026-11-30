package pdf

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

// CropImage 按归一化坐标 (x, y, w, h ∈ [0,1]) 裁切原图并保存为 PNG 参考图。
func CropImage(srcPath, dstPath string, x, y, w, h float64) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("打开源页面图片失败: %w", err)
	}
	defer f.Close()

	src, _, err := image.Decode(f)
	if err != nil {
		return fmt.Errorf("解码源页面图片失败: %w", err)
	}

	b := src.Bounds()
	iw, ih := b.Dx(), b.Dy()
	if iw <= 0 || ih <= 0 {
		return fmt.Errorf("源图片尺寸无效")
	}

	x = clamp01(x)
	y = clamp01(y)
	w = clamp01(w)
	h = clamp01(h)
	if x+w > 1 {
		w = 1 - x
	}
	if y+h > 1 {
		h = 1 - y
	}
	if w < 0.01 || h < 0.01 {
		return fmt.Errorf("裁切选区过小，请框选更大区域")
	}

	px := b.Min.X + int(math.Round(x*float64(iw)))
	py := b.Min.Y + int(math.Round(y*float64(ih)))
	pw := max(1, int(math.Round(w*float64(iw))))
	ph := max(1, int(math.Round(h*float64(ih))))
	rect := image.Rect(px, py, min(b.Max.X, px+pw), min(b.Max.Y, py+ph))

	dstImg := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	for dy := 0; dy < rect.Dy(); dy++ {
		for dx := 0; dx < rect.Dx(); dx++ {
			dstImg.Set(dx, dy, src.At(rect.Min.X+dx, rect.Min.Y+dy))
		}
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return fmt.Errorf("创建裁切输出目录失败: %w", err)
	}
	out, err := os.Create(dstPath)
	if err != nil {
		return fmt.Errorf("创建裁切图片失败: %w", err)
	}
	defer out.Close()
	if err := png.Encode(out, dstImg); err != nil {
		return fmt.Errorf("编码裁切 PNG 失败: %w", err)
	}
	return nil
}

// ResizeToJPEGDataURL 将图片等比缩放至长边不超过 maxSide 并编码为 JPEG Base64 Data URL。
func ResizeToJPEGDataURL(imgPath string, maxSide int, quality int) (string, error) {
	f, err := os.Open(imgPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	img, _, err := image.Decode(f)
	if err != nil {
		return "", err
	}
	resized := downsampleMaxSide(img, maxSide)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, resized, &jpeg.Options{Quality: quality}); err != nil {
		return "", err
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func downsampleImage(src image.Image, maxWidth int) image.Image {
	b := src.Bounds()
	if maxWidth <= 0 || b.Dx() <= maxWidth {
		return src
	}
	nh := max(1, b.Dy()*maxWidth/b.Dx())
	return scaleNearest(src, maxWidth, nh)
}

func downsampleMaxSide(src image.Image, maxSide int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if maxSide <= 0 || (w <= maxSide && h <= maxSide) {
		return src
	}
	if w >= h {
		return scaleNearest(src, maxSide, max(1, h*maxSide/w))
	}
	return scaleNearest(src, max(1, w*maxSide/h), maxSide)
}

func scaleNearest(src image.Image, dstW, dstH int) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		sy := b.Min.Y + y*sh/dstH
		for x := 0; x < dstW; x++ {
			sx := b.Min.X + x*sw/dstW
			c := color.RGBAModel.Convert(src.At(sx, sy)).(color.RGBA)
			dst.SetRGBA(x, y, c)
		}
	}
	return dst
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
