package proxy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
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

func TestChatProxySSEStreaming(t *testing.T) {
	var upstreamReq map[string]any
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&upstreamReq)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"reasoning\":\"想\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"答\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":8,\"total_tokens\":20}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer up.Close()

	cp := NewChatProxy(up.URL, 16<<20)
	req := httptest.NewRequest(http.MethodPost, "/api/chat/completions", strings.NewReader(`{"model":"qwen3.8-27b","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	cp.HandleChat(rec, req)
	so, _ := upstreamReq["stream_options"].(map[string]any)
	if so == nil || so["include_usage"] != true {
		t.Fatalf("expected stream_options.include_usage=true forwarded, got %#v", upstreamReq["stream_options"])
	}
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"reasoning":"想"`) || !strings.Contains(rec.Body.String(), `"content":"答"`) || !strings.Contains(rec.Body.String(), `"completion_tokens":8`) {
		t.Fatalf("unexpected sse response: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestImageAndVideoAsyncTasks(t *testing.T) {
	imgUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/images/generations" {
			b64 := base64.StdEncoding.EncodeToString([]byte("PNGDATA"))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"output_format": "png",
				"data":          []map[string]string{{"b64_json": b64}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer imgUp.Close()

	var capturedExtra, capturedLora string
	var capturedRefs int
	vidUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/videos/sync" {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseMultipartForm(10 << 20)
		capturedExtra = r.FormValue("extra_params")
		capturedLora = r.FormValue("lora")
		capturedRefs = len(r.MultipartForm.File["input_references"])
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("X-Inference-Time-S", "12.34")
		_, _ = w.Write([]byte("MP4BYTES"))
	}))
	defer vidUp.Close()

	store, _ := gallery.NewStore(t.TempDir())
	tm := tasks.NewManager(map[string]int{"image": 1, "video": 1})
	ip := NewImageProxy(imgUp.URL, 16<<20, 10*time.Second, tm, store)
	vp := NewVideoProxy(vidUp.URL, "/path/fl2v.safetensors", "/path/ref2v.safetensors", 16<<20, 10*time.Second, tm, store)

	// Submit T2I image task
	var ibuf bytes.Buffer
	imw := multipart.NewWriter(&ibuf)
	_ = imw.WriteField("prompt", "modern city skyline")
	_ = imw.WriteField("size", "2048x2048")
	_ = imw.Close()
	ireq := httptest.NewRequest(http.MethodPost, "/api/images/tasks", &ibuf)
	ireq.Header.Set("Content-Type", imw.FormDataContentType())
	irec := httptest.NewRecorder()
	ip.HandleSubmit(irec, ireq)
	if irec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for image task, got %d: %s", irec.Code, irec.Body.String())
	}
	var itask tasks.Task
	_ = json.Unmarshal(irec.Body.Bytes(), &itask)

	// Submit FL2VA 2-image + Turbo video task
	var vbuf bytes.Buffer
	vmw := multipart.NewWriter(&vbuf)
	_ = vmw.WriteField("task", "fl2va")
	_ = vmw.WriteField("prompt", "lighthouse ocean")
	_ = vmw.WriteField("turbo_mode", "fl2v_4step")
	_ = vmw.WriteField("num_inference_steps", "5")
	_ = vmw.WriteField("flow_shift", "6")
	p1, _ := vmw.CreateFormFile("references", "first.png")
	_, _ = p1.Write([]byte("IMG1"))
	p2, _ := vmw.CreateFormFile("references", "last.png")
	_, _ = p2.Write([]byte("IMG2"))
	_ = vmw.Close()
	vreq := httptest.NewRequest(http.MethodPost, "/api/videos/tasks", &vbuf)
	vreq.Header.Set("Content-Type", vmw.FormDataContentType())
	vrec := httptest.NewRecorder()
	vp.HandleSubmit(vrec, vreq)
	if vrec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for video task, got %d: %s", vrec.Code, vrec.Body.String())
	}
	var vtask tasks.Task
	_ = json.Unmarshal(vrec.Body.Bytes(), &vtask)

	// Wait for both tasks to complete
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		it, _ := tm.Get(itask.ID)
		vt, _ := tm.Get(vtask.ID)
		if it.Status == tasks.StatusSucceeded && vt.Status == tasks.StatusSucceeded {
			if capturedRefs != 2 || !strings.Contains(capturedExtra, `"frame_indices":[0,-1]`) || !strings.Contains(capturedLora, `/path/fl2v.safetensors`) {
				t.Fatalf("unexpected video protocol: refs=%d extra=%s lora=%s", capturedRefs, capturedExtra, capturedLora)
			}
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("tasks did not succeed in time")
}
