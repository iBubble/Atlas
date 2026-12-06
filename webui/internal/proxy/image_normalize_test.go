package proxy

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/tasks"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 10), G: uint8(y * 10), B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBA{R: 220, G: 40, B: 40, A: 255}
			if x >= w/2 {
				c = color.NRGBA{R: 30, G: 80, B: 230, A: 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildExifSegment(orientation uint16) []byte {
	// TIFF little-endian header + 1 IFD entry (Orientation 0x0112)
	var tiff bytes.Buffer
	tiff.WriteString("II")
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x002A))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(1))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x0112))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(3)) // SHORT
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(1))
	_ = binary.Write(&tiff, binary.LittleEndian, orientation)
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(0))

	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	var seg bytes.Buffer
	seg.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&seg, binary.BigEndian, uint16(2+len(payload)))
	seg.Write(payload)
	return seg.Bytes()
}

func buildMPFSegment() []byte {
	payload := append([]byte("MPF\x00"), []byte("II*\x00\x08\x00\x00\x00\x00\x00")...)
	var seg bytes.Buffer
	seg.Write([]byte{0xFF, 0xE2})
	_ = binary.Write(&seg, binary.BigEndian, uint16(2+len(payload)))
	seg.Write(payload)
	return seg.Bytes()
}

func makeMPOJPEG(t *testing.T, w, h int, orientation uint16) []byte {
	t.Helper()
	base1 := makeTestJPEG(t, w, h)
	base2 := makeTestJPEG(t, w/2, h/2)
	var out bytes.Buffer
	out.Write(base1[:2]) // SOI
	out.Write(buildExifSegment(orientation))
	out.Write(buildMPFSegment())
	out.Write(base1[2:])
	out.Write(base2)
	return out.Bytes()
}

func makeAPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	raw := makeTestPNG(t, w, h)
	idatIdx := bytes.Index(raw, []byte("IDAT"))
	if idatIdx < 4 {
		t.Fatal("missing IDAT in test png")
	}
	insertAt := idatIdx - 4
	actlData := make([]byte, 8)
	binary.BigEndian.PutUint32(actlData[0:4], 2) // num_frames
	binary.BigEndian.PutUint32(actlData[4:8], 0) // num_plays
	var chunk bytes.Buffer
	_ = binary.Write(&chunk, binary.BigEndian, uint32(len(actlData)))
	chunk.WriteString("acTL")
	chunk.Write(actlData)
	crc := crc32.ChecksumIEEE(append([]byte("acTL"), actlData...))
	_ = binary.Write(&chunk, binary.BigEndian, crc)

	var out bytes.Buffer
	out.Write(raw[:insertAt])
	out.Write(chunk.Bytes())
	out.Write(raw[insertAt:])
	return out.Bytes()
}

func makeAnimatedGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	pal := color.Palette{color.Black, color.White}
	f1 := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	f2 := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{
		Image: []*image.Paletted{f1, f2},
		Delay: []int{10, 10},
	}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestWebP(animated bool) []byte {
	var body bytes.Buffer
	body.WriteString("WEBP")
	body.WriteString("VP8X")
	_ = binary.Write(&body, binary.LittleEndian, uint32(10))
	flags := byte(0x00)
	if animated {
		flags = 0x02
	}
	body.WriteByte(flags)
	body.Write(make([]byte, 9))
	var riff bytes.Buffer
	riff.WriteString("RIFF")
	_ = binary.Write(&riff, binary.LittleEndian, uint32(body.Len()))
	riff.Write(body.Bytes())
	return riff.Bytes()
}

func TestNormalizeStaticReferenceImage_Passthrough(t *testing.T) {
	jpg := makeTestJPEG(t, 16, 12)
	gotJpg, err := normalizeStaticReferenceImage(uploadedFile{Name: "photo.jpg", ContentType: "image/jpeg", Data: jpg})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(gotJpg.Data, jpg) {
		t.Fatal("plain JPEG should pass through unmodified")
	}

	pngBytes := makeTestPNG(t, 16, 12)
	gotPng, err := normalizeStaticReferenceImage(uploadedFile{Name: "pic.png", ContentType: "image/png", Data: pngBytes})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(gotPng.Data, pngBytes) {
		t.Fatal("plain PNG should pass through unmodified")
	}

	staticWebp := makeTestWebP(false)
	gotWebp, err := normalizeStaticReferenceImage(uploadedFile{Name: "static.webp", ContentType: "image/webp", Data: staticWebp})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(gotWebp.Data, staticWebp) {
		t.Fatal("static WebP should pass through unmodified")
	}
}

func TestNormalizeStaticReferenceImage_MPOAndExifOrientation(t *testing.T) {
	mpo := makeMPOJPEG(t, 20, 10, 6) // 20x10 旋转90度后应为 10x20
	got, err := normalizeStaticReferenceImage(uploadedFile{Name: "IMG_001.JPG", ContentType: "image/jpeg", Data: mpo})
	if err != nil {
		t.Fatalf("normalize MPO failed: %v", err)
	}
	if got.ContentType != "image/jpeg" || got.Name != "IMG_001.jpg" {
		t.Fatalf("unexpected output metadata: name=%q ct=%q", got.Name, got.ContentType)
	}
	if bytes.Contains(got.Data, []byte("MPF\x00")) {
		t.Fatal("normalized JPEG still contains MPF marker")
	}
	if multi, _ := inspectJPEG(got.Data); multi {
		t.Fatal("normalized JPEG still detected as multi-frame")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(got.Data))
	if err != nil {
		t.Fatalf("decode config failed: %v", err)
	}
	if cfg.Width != 10 || cfg.Height != 20 {
		t.Fatalf("expected rotated 10x20 after EXIF orientation=6, got %dx%d", cfg.Width, cfg.Height)
	}
	// 原图左半部分 (x<10) 为红色，右半部分 (x>=10) 为蓝色；顺时针旋转90°后，原左半部分在上方 (y<10)
	img, err := jpeg.Decode(bytes.NewReader(got.Data))
	if err != nil {
		t.Fatalf("decode normalized image failed: %v", err)
	}
	topR, _, topB, _ := img.At(5, 2).RGBA()
	botR, _, botB, _ := img.At(5, 17).RGBA()
	if topR <= topB || botB <= botR {
		t.Fatalf("EXIF orientation=6 pixel orientation mismatch: top=(%d,%d) bot=(%d,%d)", topR, topB, botR, botB)
	}
}

func TestNormalizeStaticReferenceImage_APNG_GIF_AnimatedWebP(t *testing.T) {
	apng := makeAPNG(t, 12, 12)
	gotAPNG, err := normalizeStaticReferenceImage(uploadedFile{Name: "anim.png", ContentType: "image/png", Data: apng})
	if err != nil {
		t.Fatalf("normalize APNG failed: %v", err)
	}
	if isAPNG(gotAPNG.Data) {
		t.Fatal("normalized PNG still contains acTL")
	}
	if _, err := png.Decode(bytes.NewReader(gotAPNG.Data)); err != nil {
		t.Fatalf("normalized APNG is not valid PNG: %v", err)
	}

	gifBytes := makeAnimatedGIF(t, 10, 8)
	gotGIF, err := normalizeStaticReferenceImage(uploadedFile{Name: "anim.gif", ContentType: "image/gif", Data: gifBytes})
	if err != nil {
		t.Fatalf("normalize GIF failed: %v", err)
	}
	if gotGIF.ContentType != "image/png" || gotGIF.Name != "anim.png" {
		t.Fatalf("unexpected GIF output meta: name=%q ct=%q", gotGIF.Name, gotGIF.ContentType)
	}
	if _, err := png.Decode(bytes.NewReader(gotGIF.Data)); err != nil {
		t.Fatalf("normalized GIF is not valid PNG: %v", err)
	}

	animWebp := makeTestWebP(true)
	if _, err := normalizeStaticReferenceImage(uploadedFile{Name: "anim.webp", ContentType: "image/webp", Data: animWebp}); err == nil || !strings.Contains(err.Error(), "动态 WebP") {
		t.Fatalf("expected animated WebP error, got %v", err)
	}
}

func TestImageProxyHandleSubmit_NormalizesMPOReference(t *testing.T) {
	var upstreamBytes []byte
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/edits" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			t.Fatalf("parse upstream multipart failed: %v", err)
		}
		fh := r.MultipartForm.File["image"]
		if len(fh) != 1 {
			t.Fatalf("expected 1 upstream image, got %d", len(fh))
		}
		f, _ := fh[0].Open()
		upstreamBytes, _ = io.ReadAll(f)
		_ = f.Close()
		b64 := base64.StdEncoding.EncodeToString([]byte("OKPNG"))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output_format": "png",
			"data":          []map[string]string{{"b64_json": b64}},
		})
	}))
	defer up.Close()

	store, _ := gallery.NewStore(t.TempDir())
	tm := tasks.NewManager(map[string]int{"image": 1})
	ip := NewImageProxy(up.URL, 16<<20, 10*time.Second, tm, store)

	mpo := makeMPOJPEG(t, 16, 12, 1)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("prompt", "change hair style")
	_ = mw.WriteField("size", "1024x1024")
	part, _ := mw.CreateFormFile("images", "iphone.jpg")
	_, _ = part.Write(mpo)
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/images/tasks", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	ip.HandleSubmit(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
	var tk tasks.Task
	_ = json.Unmarshal(rec.Body.Bytes(), &tk)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := tm.Get(tk.ID)
		if cur.Status == tasks.StatusSucceeded {
			if len(upstreamBytes) == 0 || bytes.Contains(upstreamBytes, []byte("MPF\x00")) {
				t.Fatalf("upstream received non-normalized or empty bytes (len=%d)", len(upstreamBytes))
			}
			if multi, _ := inspectJPEG(upstreamBytes); multi {
				t.Fatal("upstream JPEG still multi-frame")
			}
			return
		}
		if cur.Status == tasks.StatusFailed {
			t.Fatalf("task failed: %s", cur.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("task timed out")
}
