package proxy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/tasks"
)

func TestT2IAndI2IProxies(t *testing.T) {
	var t2iSeen map[string]any
	zUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/generations" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&t2iSeen)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output_format": "png",
			"data":          []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("ZIMG"))}},
		})
	}))
	defer zUp.Close()

	var i2iRefs int
	var i2iPrompt string
	qUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/edits" {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseMultipartForm(10 << 20)
		i2iRefs = len(r.MultipartForm.File["image"])
		i2iPrompt = r.FormValue("prompt")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output_format": "png",
			"data":          []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("QEDIT"))}},
		})
	}))
	defer qUp.Close()

	store, _ := gallery.NewStore(t.TempDir())
	tm := tasks.NewManager(map[string]int{"video": 1})
	tm.BindConcurrencyGroup("npu5", 1, "z_image", "qwen_edit", "image")

	t2iP := NewT2IProxy(zUp.URL, 16<<20, 10*time.Second, tm, store)
	i2iP := NewI2IProxy(qUp.URL, 16<<20, 10*time.Second, tm, store)

	// 1. T2I JSON submit -> defaults steps=9, guidance_scale=0.0, auto random seed, saved as zimg_*.png
	reqT := httptest.NewRequest(http.MethodPost, "/api/t2i/tasks", strings.NewReader(`{"prompt":"杭州西湖断桥残雪"}`))
	reqT.Header.Set("Content-Type", "application/json")
	recT := httptest.NewRecorder()
	t2iP.HandleSubmit(recT, reqT)
	if recT.Code != http.StatusAccepted {
		t.Fatalf("t2i submit failed: %d %s", recT.Code, recT.Body.String())
	}
	var tkT tasks.Task
	_ = json.Unmarshal(recT.Body.Bytes(), &tkT)

	// 2. I2I without image -> 400
	var badBuf bytes.Buffer
	badMW := multipart.NewWriter(&badBuf)
	_ = badMW.WriteField("prompt", "改背景")
	_ = badMW.Close()
	reqBad := httptest.NewRequest(http.MethodPost, "/api/i2i/tasks", &badBuf)
	reqBad.Header.Set("Content-Type", badMW.FormDataContentType())
	recBad := httptest.NewRecorder()
	i2iP.HandleSubmit(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without ref image, got %d", recBad.Code)
	}

	// 3. I2I with 2 reference images -> saved as qedit_*.png
	var okBuf bytes.Buffer
	okMW := multipart.NewWriter(&okBuf)
	_ = okMW.WriteField("prompt", "将两张图融合为夕阳海滩")
	p1, _ := okMW.CreateFormFile("images", "a.png")
	_, _ = p1.Write([]byte("IMG_A"))
	p2, _ := okMW.CreateFormFile("images", "b.png")
	_, _ = p2.Write([]byte("IMG_B"))
	_ = okMW.Close()
	reqI := httptest.NewRequest(http.MethodPost, "/api/i2i/tasks", &okBuf)
	reqI.Header.Set("Content-Type", okMW.FormDataContentType())
	recI := httptest.NewRecorder()
	i2iP.HandleSubmit(recI, reqI)
	if recI.Code != http.StatusAccepted {
		t.Fatalf("i2i submit failed: %d %s", recI.Code, recI.Body.String())
	}
	var tkI tasks.Task
	_ = json.Unmarshal(recI.Body.Bytes(), &tkI)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		stT, _ := tm.Get(tkT.ID)
		stI, _ := tm.Get(tkI.ID)
		if stT.Status == tasks.StatusSucceeded && stI.Status == tasks.StatusSucceeded {
			if t2iSeen["num_inference_steps"] != float64(9) || t2iSeen["guidance_scale"] != float64(0) {
				t.Fatalf("unexpected t2i payload: %#v", t2iSeen)
			}
			if i2iRefs != 2 || i2iPrompt != "将两张图融合为夕阳海滩" {
				t.Fatalf("unexpected i2i upstream: refs=%d prompt=%q", i2iRefs, i2iPrompt)
			}
			items, _ := store.List("images")
			var hasZ, hasQ bool
			for _, it := range items {
				if strings.HasPrefix(it.Filename, "zimg_") {
					hasZ = true
				}
				if strings.HasPrefix(it.Filename, "qedit_") {
					hasQ = true
				}
			}
			if !hasZ || !hasQ {
				t.Fatalf("expected zimg_ and qedit_ saved in gallery, got %+v", items)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("t2i/i2i tasks did not finish in time")
}
