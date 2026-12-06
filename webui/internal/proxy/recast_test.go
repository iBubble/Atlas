package proxy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
)

func makeTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	img.Set(8, 8, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func waitRecastDone(t *testing.T, tm *tasks.Manager, id string) *tasks.Task {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		tk, ok := tm.Get(id)
		if ok && (tk.Status == tasks.StatusSucceeded || tk.Status == tasks.StatusFailed) {
			return tk
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("recast task %s did not finish in time", id)
	return nil
}

func TestRecastProxyFullAndFallback(t *testing.T) {
	tinyPNG := makeTinyPNG(t)

	subSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/whitemodel/generate" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"video_b64":           base64.StdEncoding.EncodeToString([]byte("CLAY_MP4")),
			"first_frame_png_b64": base64.StdEncoding.EncodeToString(tinyPNG),
			"clay_frame_png_b64":  base64.StdEncoding.EncodeToString(tinyPNG),
			"width":               1344,
			"height":              768,
			"fps":                 24,
			"frame_count":         120,
			"duration":            5.0,
			"has_audio":           false,
			"effective_mode":      "subject_clay",
			"elapsed_ms":          1200,
		})
	}))
	defer subSrv.Close()

	var qwenFail bool
	qwenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if qwenFail {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"4K mode active"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(tinyPNG)}},
		})
	}))
	defer qwenSrv.Close()

	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "qwen3.8-27b"}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]string{
					"content": "<Picture 1>: ref. <Picture 2>: kf. <Video 1> (source video editing): replace clay with <Subject 1>.",
				},
			}},
		})
	}))
	defer llmSrv.Close()

	var gotVideoRefs int
	var gotTask string
	vidSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(16 << 20)
		gotVideoRefs = len(r.MultipartForm.File["input_references"])
		gotTask = r.FormValue("extra_params")
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("RECAST_OUT_MP4"))
	}))
	defer vidSrv.Close()

	store, _ := gallery.NewStore(t.TempDir())
	_, _ = store.Save("videos", "src_demo.mp4", []byte("SRC_MP4"), gallery.ItemMetadata{Prompt: "src"})
	_, _ = store.Save("images", "char_demo.png", tinyPNG, gallery.ItemMetadata{Prompt: "char"})

	tm := tasks.NewManager(map[string]int{"video": 1})
	tm.BindConcurrencyGroup("npu5", 1, "z_image", "qwen_edit", "image")
	tm.BindConcurrencyGroup("npu67", 1, "video", "recast")
	rp := NewRecastProxy(vidSrv.URL, qwenSrv.URL, "/tmp/ref2v_8step.safetensors", 32<<20, 10*time.Second, tm, store)
	rp.SetPromptExpander(NewPromptExpander(llmSrv.URL))
	rp.SetSubtitleClient(subtitle.NewClient(subSrv.URL, 5*time.Second))

	// 1. 路径穿越拦截
	var badBuf bytes.Buffer
	mwBad := multipart.NewWriter(&badBuf)
	_ = mwBad.WriteField("source_video_gallery", "../secret.mp4")
	_ = mwBad.WriteField("character_gallery", "char_demo.png")
	_ = mwBad.Close()
	badReq := httptest.NewRequest(http.MethodPost, "/api/recast/tasks", &badBuf)
	badReq.Header.Set("Content-Type", mwBad.FormDataContentType())
	badRec := httptest.NewRecorder()
	rp.HandleSubmit(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for path traversal, got %d", badRec.Code)
	}

	// 2. 全链路画廊直选（白模 + Qwen-Edit 首帧定妆 + Qwen3.8 + H3 Ref2VA）
	var okBuf bytes.Buffer
	mwOK := multipart.NewWriter(&okBuf)
	_ = mwOK.WriteField("source_video_gallery", "src_demo.mp4")
	_ = mwOK.WriteField("character_gallery", "char_demo.png")
	_ = mwOK.WriteField("clay_mode", "subject_clay")
	_ = mwOK.WriteField("keyframe_makeup", "true")
	_ = mwOK.Close()
	okReq := httptest.NewRequest(http.MethodPost, "/api/recast/tasks", &okBuf)
	okReq.Header.Set("Content-Type", mwOK.FormDataContentType())
	okRec := httptest.NewRecorder()
	rp.HandleSubmit(okRec, okReq)
	if okRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d %s", okRec.Code, okRec.Body.String())
	}
	var tk1 tasks.Task
	_ = json.Unmarshal(okRec.Body.Bytes(), &tk1)
	done1 := waitRecastDone(t, tm, tk1.ID)
	if done1.Status != tasks.StatusSucceeded {
		t.Fatalf("expected succeeded, got %s (%s)", done1.Status, done1.Error)
	}
	if gotVideoRefs != 3 || !strings.Contains(gotTask, `"ref2va"`) {
		t.Fatalf("expected 3 input_references (char+kf+clay) and ref2va task, got refs=%d extra=%s", gotVideoRefs, gotTask)
	}
	if done1.Params["whitemodel_url"] == "" || done1.Params["keyframe_url"] == "" {
		t.Fatalf("expected intermediate urls in params, got %#v", done1.Params)
	}

	// 3. NPU 5 不可用时首帧定妆优雅降级跳过（2 refs: char + clay）
	qwenFail = true
	var fbBuf bytes.Buffer
	mwFB := multipart.NewWriter(&fbBuf)
	_ = mwFB.WriteField("source_video_gallery", "src_demo.mp4")
	_ = mwFB.WriteField("character_gallery", "char_demo.png")
	_ = mwFB.Close()
	fbReq := httptest.NewRequest(http.MethodPost, "/api/recast/tasks", &fbBuf)
	fbReq.Header.Set("Content-Type", mwFB.FormDataContentType())
	fbRec := httptest.NewRecorder()
	rp.HandleSubmit(fbRec, fbReq)
	var tk2 tasks.Task
	_ = json.Unmarshal(fbRec.Body.Bytes(), &tk2)
	done2 := waitRecastDone(t, tm, tk2.ID)
	if done2.Status != tasks.StatusSucceeded || done2.Params["keyframe_status"] != "skipped" {
		t.Fatalf("expected keyframe_status=skipped fallback, got status=%s params=%#v", done2.Status, done2.Params)
	}
	if gotVideoRefs != 2 {
		t.Fatalf("expected 2 input_references after keyframe fallback, got %d", gotVideoRefs)
	}
}
