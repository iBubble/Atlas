package proxy

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"strings"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/promptexpand"
)

// HandleComposeFromImage serves POST /api/music/compose-from-image using Qwen3.8 multimodal vision understanding.
func (p *MusicProxy) HandleComposeFromImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	if p.expander == nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "未配置 Qwen3.8 多模态作曲助手"})
		return
	}
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if !strings.HasPrefix(ct, "multipart/form-data") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请使用 multipart/form-data 上传或选择图片"})
		return
	}

	limit := max(p.maxBytes, 64<<20)
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "表单解析失败或超出上传限制: " + err.Error()})
		return
	}

	uploaded, err := readMultipartFilesWithLimit(r, "images", 4, limit)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	galImgs, _, err := collectGalleryImages(p.store, r.MultipartForm.Value["image_gallery"], len(uploaded), 4, false)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	combined := append(uploaded, galImgs...)
	if len(combined) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请至少上传或从作品画廊选择 1 张图片"})
		return
	}
	if len(combined) > 4 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "本地上传与画廊选图合计最多支持 4 张图片"})
		return
	}

	visionInputs := make([]promptexpand.MusicImageInput, 0, len(combined))
	for _, rawFile := range combined {
		norm, normErr := normalizeStaticReferenceImage(rawFile)
		if normErr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": normErr.Error()})
			return
		}
		scaled := downscaleImageForVision(norm, 1024)
		visionInputs = append(visionInputs, promptexpand.MusicImageInput{
			Name:        scaled.Name,
			ContentType: scaled.ContentType,
			Data:        scaled.Data,
		})
	}

	res, err := p.expander.ComposeMusicFromImages(r.Context(), promptexpand.MusicFromImageRequest{
		Images:    visionInputs,
		Hint:      strings.TrimSpace(r.FormValue("hint")),
		Target:    strings.TrimSpace(r.FormValue("target")),
		Lang:      strings.TrimSpace(r.FormValue("lang")),
		VocalPref: strings.TrimSpace(r.FormValue("vocal_pref")),
	})
	if err != nil {
		code := http.StatusBadGateway
		if strings.Contains(err.Error(), "请至少") || strings.Contains(err.Error(), "最多支持") {
			code = http.StatusBadRequest
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func collectGalleryImages(store *gallery.Store, rawEntries []string, existingCount, maxCount int, truncate bool) ([]uploadedFile, []string, error) {
	var names []string
	seen := make(map[string]struct{})
	for _, entry := range rawEntries {
		for _, fn := range strings.Split(entry, ",") {
			fn = strings.TrimSpace(fn)
			if fn == "" {
				continue
			}
			if _, dup := seen[fn]; dup {
				continue
			}
			seen[fn] = struct{}{}
			names = append(names, fn)
		}
	}
	if len(names) == 0 {
		return nil, nil, nil
	}
	if maxCount > 0 && existingCount+len(names) > maxCount {
		if !truncate {
			return nil, nil, fmt.Errorf("本地上传与画廊选图合计最多支持 %d 张图片", maxCount)
		}
		allow := max(0, maxCount-existingCount)
		names = names[:allow]
	}
	if len(names) == 0 {
		return nil, nil, nil
	}
	if store == nil {
		return nil, nil, fmt.Errorf("未初始化作品画廊存储")
	}
	files := make([]uploadedFile, 0, len(names))
	for _, fn := range names {
		data, _, err := store.ReadFile("images", fn)
		if err != nil {
			return nil, nil, fmt.Errorf("无法读取作品画廊图片 %s: %w", fn, err)
		}
		files = append(files, uploadedFile{
			Name:        fn,
			ContentType: detectImageContentType(fn, data),
			Data:        data,
		})
	}
	return files, names, nil
}

func downscaleImageForVision(f uploadedFile, maxSide int) uploadedFile {
	if maxSide <= 0 || len(f.Data) == 0 {
		return f
	}
	src, _, err := image.Decode(bytes.NewReader(f.Data))
	if err != nil {
		return f
	}
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 || (srcW <= maxSide && srcH <= maxSide) {
		return f
	}
	dstW, dstH := maxSide, maxSide
	if srcW >= srcH {
		dstH = max(1, (srcH*maxSide+srcW/2)/srcW)
	} else {
		dstW = max(1, (srcW*maxSide+srcH/2)/srcH)
	}
	rgba := image.NewRGBA(src.Bounds())
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)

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
			dst.Pix[off+0] = bilerpByte(c00.R, c10.R, c01.R, c11.R, wx, wy)
			dst.Pix[off+1] = bilerpByte(c00.G, c10.G, c01.G, c11.G, wx, wy)
			dst.Pix[off+2] = bilerpByte(c00.B, c10.B, c01.B, c11.B, wx, wy)
			dst.Pix[off+3] = 255
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85}); err != nil {
		return f
	}
	return uploadedFile{
		Name:        replaceExt(f.Name, ".jpg"),
		ContentType: "image/jpeg",
		Data:        out.Bytes(),
	}
}

func bilerpByte(c00, c10, c01, c11 uint8, wx, wy float64) uint8 {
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
