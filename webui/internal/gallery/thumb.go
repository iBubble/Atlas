package gallery

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	thumbMaxSide      = 480
	thumbJPEGQuality  = 80
	thumbSkipMaxBytes = 80 * 1024
)

type thumbCall struct {
	done    chan struct{}
	useOrig bool
	err     error
}

func (s *Store) handleThumb(w http.ResponseWriter, r *http.Request, mediaType, filename, srcPath string) {
	srcInfo, err := os.Stat(srcPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	cachePath := filepath.Join(s.baseDir, ".thumbs", mediaType, filename+".jpg")
	if fi, err := os.Stat(cachePath); err == nil && !fi.ModTime().Before(srcInfo.ModTime()) && fi.Size() > 0 {
		w.Header().Set("Cache-Control", "private, max-age=604800")
		w.Header().Set("Content-Type", "image/jpeg")
		http.ServeFile(w, r, cachePath)
		return
	}

	useOrig, err := s.ensureThumb(r.Context(), mediaType, filename, srcPath, srcInfo, cachePath)
	if err != nil {
		if mediaType == "images" {
			http.ServeFile(w, r, srcPath)
			return
		}
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=604800")
	if useOrig {
		http.ServeFile(w, r, srcPath)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeFile(w, r, cachePath)
}

func (s *Store) ensureThumb(ctx context.Context, mediaType, filename, srcPath string, srcInfo os.FileInfo, cachePath string) (bool, error) {
	key := mediaType + "/" + filename
	s.thumbMu.Lock()
	if s.thumbInflight == nil {
		s.thumbInflight = make(map[string]*thumbCall)
	}
	if in, ok := s.thumbInflight[key]; ok {
		s.thumbMu.Unlock()
		select {
		case <-in.done:
			return in.useOrig, in.err
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	call := &thumbCall{done: make(chan struct{})}
	s.thumbInflight[key] = call
	videoFn := s.videoThumbFn
	s.thumbMu.Unlock()

	defer func() {
		s.thumbMu.Lock()
		delete(s.thumbInflight, key)
		s.thumbMu.Unlock()
		close(call.done)
	}()

	if fi, err := os.Stat(cachePath); err == nil && !fi.ModTime().Before(srcInfo.ModTime()) && fi.Size() > 0 {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o750); err != nil {
		call.err = err
		return false, err
	}

	var thumbBytes []byte
	if mediaType == "images" {
		raw, err := os.ReadFile(srcPath)
		if err != nil {
			call.err = err
			return false, err
		}
		jpg, orig, err := buildImageThumbnail(raw, srcInfo.Size())
		if err != nil {
			call.err = err
			return false, err
		}
		if orig {
			call.useOrig = true
			return true, nil
		}
		thumbBytes = jpg
	} else {
		if videoFn == nil {
			call.err = fmt.Errorf("video thumbnail generator unconfigured")
			return false, call.err
		}
		jpg, err := videoFn(ctx, filename)
		if err != nil || len(jpg) < 4 || jpg[0] != 0xFF || jpg[1] != 0xD8 {
			if err == nil {
				err = fmt.Errorf("invalid video thumbnail bytes")
			}
			call.err = err
			return false, err
		}
		thumbBytes = jpg
	}

	tmpPath := fmt.Sprintf("%s.tmp.%d", cachePath, time.Now().UnixNano())
	if err := os.WriteFile(tmpPath, thumbBytes, 0o640); err != nil {
		call.err = err
		return false, err
	}
	if err := os.Rename(tmpPath, cachePath); err != nil {
		_ = os.Remove(tmpPath)
		call.err = err
		return false, err
	}
	return false, nil
}

func buildImageThumbnail(raw []byte, origSize int64) ([]byte, bool, error) {
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		// Unregistered format such as static WebP falls back gracefully to original bytes.
		return nil, true, nil
	}
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, true, nil
	}
	if srcW <= thumbMaxSide && srcH <= thumbMaxSide && origSize <= thumbSkipMaxBytes {
		return nil, true, nil
	}

	dstW, dstH := srcW, srcH
	if srcW > thumbMaxSide || srcH > thumbMaxSide {
		if srcW >= srcH {
			dstW = thumbMaxSide
			dstH = max(1, (srcH*thumbMaxSide+srcW/2)/srcW)
		} else {
			dstH = thumbMaxSide
			dstW = max(1, (srcW*thumbMaxSide+srcH/2)/srcH)
		}
	}

	rgba := image.NewRGBA(b)
	draw.Draw(rgba, b, &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.Draw(rgba, b, src, b.Min, draw.Over)

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xRatio := float64(srcW) / float64(dstW)
	yRatio := float64(srcH) / float64(dstH)
	for dy := 0; dy < dstH; dy++ {
		sy := (float64(dy)+0.5)*yRatio - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := min(y0+1, srcH-1)
		wy := sy - float64(y0)
		for dx := 0; dx < dstW; dx++ {
			sx := (float64(dx)+0.5)*xRatio - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := min(x0+1, srcW-1)
			wx := sx - float64(x0)

			c00 := rgba.RGBAAt(b.Min.X+x0, b.Min.Y+y0)
			c10 := rgba.RGBAAt(b.Min.X+x1, b.Min.Y+y0)
			c01 := rgba.RGBAAt(b.Min.X+x0, b.Min.Y+y1)
			c11 := rgba.RGBAAt(b.Min.X+x1, b.Min.Y+y1)

			off := dst.PixOffset(dx, dy)
			dst.Pix[off+0] = lerpU8(c00.R, c10.R, c01.R, c11.R, wx, wy)
			dst.Pix[off+1] = lerpU8(c00.G, c10.G, c01.G, c11.G, wx, wy)
			dst.Pix[off+2] = lerpU8(c00.B, c10.B, c01.B, c11.B, wx, wy)
			dst.Pix[off+3] = 255
		}
	}

	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: thumbJPEGQuality}); err != nil {
		return nil, false, err
	}
	return out.Bytes(), false, nil
}

func lerpU8(c00, c10, c01, c11 uint8, wx, wy float64) uint8 {
	top := float64(c00)*(1-wx) + float64(c10)*wx
	bot := float64(c01)*(1-wx) + float64(c11)*wx
	v := top*(1-wy) + bot*wy + 0.5
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}
