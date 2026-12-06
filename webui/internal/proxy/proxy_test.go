package proxy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/loras"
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
			if strings.Contains(capturedExtra, `"anti_liquify"`) {
				t.Fatalf("expected default anti_liquify omitted/false, got extra=%s", capturedExtra)
			}
			// Also verify anti_liquify=true propagation
			var abuf bytes.Buffer
			amw := multipart.NewWriter(&abuf)
			_ = amw.WriteField("task", "t2va")
			_ = amw.WriteField("prompt", "palace dance")
			_ = amw.WriteField("anti_liquify", "true")
			_ = amw.Close()
			areq := httptest.NewRequest(http.MethodPost, "/api/videos/tasks", &abuf)
			areq.Header.Set("Content-Type", amw.FormDataContentType())
			arec := httptest.NewRecorder()
			vp.HandleSubmit(arec, areq)
			if arec.Code != http.StatusAccepted {
				t.Fatalf("expected 202 for anti_liquify task, got %d", arec.Code)
			}
			var atask tasks.Task
			_ = json.Unmarshal(arec.Body.Bytes(), &atask)
			for time.Now().Before(time.Now().Add(2 * time.Second)) {
				at, _ := tm.Get(atask.ID)
				if at.Status == tasks.StatusSucceeded {
					if !strings.Contains(capturedExtra, `"anti_liquify":true`) {
						t.Fatalf("expected anti_liquify:true in extra_params, got %s", capturedExtra)
					}
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Fatal("anti_liquify task did not succeed in time")
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("tasks did not succeed in time")
}

func TestImageProxyWithLora(t *testing.T) {
	lorasDir := t.TempDir()
	peftDir := filepath.Join(lorasDir, "minimax-h3-image", "h3img-super-detail")
	if err := os.MkdirAll(peftDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(peftDir, "adapter_config.json"), []byte(`{"r":16}`), 0o644)
	_ = os.WriteFile(filepath.Join(peftDir, "adapter_model.safetensors"), []byte("W"), 0o644)
	cat := map[string]any{
		"version": 1,
		"loras": []map[string]any{{
			"id": "h3img-super-detail", "target": "image", "name": "Super-Detail 4MP",
			"effect": "锐化微纹理", "kind": "peft",
			"host_path": peftDir, "local_path": peftDir,
			"recommended_scale": 0.8, "min_scale": 0.0, "max_scale": 1.5, "enabled": true,
		}},
	}
	rawCat, _ := json.Marshal(cat)
	_ = os.WriteFile(filepath.Join(lorasDir, "catalog.json"), rawCat, 0o644)
	reg := loras.NewRegistry(lorasDir, "", "")

	var t2iBody map[string]any
	var editLora string
	imgUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/images/generations":
			_ = json.NewDecoder(r.Body).Decode(&t2iBody)
		case "/v1/images/edits":
			_ = r.ParseMultipartForm(4 << 20)
			editLora = r.FormValue("lora")
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output_format": "png",
			"data":          []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("PNG"))}},
		})
	}))
	defer imgUp.Close()

	store, _ := gallery.NewStore(t.TempDir())
	tm := tasks.NewManager(map[string]int{"image": 1})
	ip := NewImageProxy(imgUp.URL, 16<<20, 10*time.Second, tm, store)
	ip.SetLoraRegistry(reg)

	// 1. 未知 lora_id -> 400
	var bBuf bytes.Buffer
	bmw := multipart.NewWriter(&bBuf)
	_ = bmw.WriteField("prompt", "test")
	_ = bmw.WriteField("lora_id", "missing")
	_ = bmw.Close()
	breq := httptest.NewRequest(http.MethodPost, "/api/images/tasks", &bBuf)
	breq.Header.Set("Content-Type", bmw.FormDataContentType())
	brec := httptest.NewRecorder()
	ip.HandleSubmit(brec, breq)
	if brec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown image lora_id, got %d", brec.Code)
	}

	// 2. 无参考图 (buildT2IRequest JSON)
	var tBuf bytes.Buffer
	tmw := multipart.NewWriter(&tBuf)
	_ = tmw.WriteField("prompt", "4k portrait")
	_ = tmw.WriteField("lora_id", "h3img-super-detail")
	_ = tmw.WriteField("lora_scale", "1.1")
	_ = tmw.Close()
	treq := httptest.NewRequest(http.MethodPost, "/api/images/tasks", &tBuf)
	treq.Header.Set("Content-Type", tmw.FormDataContentType())
	trec := httptest.NewRecorder()
	ip.HandleSubmit(trec, treq)
	if trec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d %s", trec.Code, trec.Body.String())
	}
	var tkT tasks.Task
	_ = json.Unmarshal(trec.Body.Bytes(), &tkT)

	// 3. 带参考图 (buildEditRequest multipart) - 1x1 PNG
	png1x1, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	var eBuf bytes.Buffer
	emw := multipart.NewWriter(&eBuf)
	_ = emw.WriteField("prompt", "enhance cloth")
	_ = emw.WriteField("lora_id", "h3img-super-detail")
	ep, _ := emw.CreateFormFile("images", "in.png")
	_, _ = ep.Write(png1x1)
	_ = emw.Close()
	ereq := httptest.NewRequest(http.MethodPost, "/api/images/tasks", &eBuf)
	ereq.Header.Set("Content-Type", emw.FormDataContentType())
	erec := httptest.NewRecorder()
	ip.HandleSubmit(erec, ereq)
	if erec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on edit, got %d %s", erec.Code, erec.Body.String())
	}
	var tkE tasks.Task
	_ = json.Unmarshal(erec.Body.Bytes(), &tkE)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		stT, _ := tm.Get(tkT.ID)
		stE, _ := tm.Get(tkE.ID)
		if stT.Status == tasks.StatusSucceeded && stE.Status == tasks.StatusSucceeded {
			loraMap, _ := t2iBody["lora"].(map[string]any)
			if loraMap == nil || loraMap["name"] != "h3img-super-detail" || loraMap["scale"] != 1.1 {
				t.Fatalf("unexpected t2i lora body: %#v", t2iBody["lora"])
			}
			if !strings.Contains(editLora, `"name":"h3img-super-detail"`) || !strings.Contains(editLora, `"scale":0.8`) {
				t.Fatalf("unexpected edit lora field: %q", editLora)
			}
			if stT.Params["lora_id"] != "h3img-super-detail" || stE.Params["lora_scale"] != 0.8 {
				t.Fatalf("unexpected image lora metadata: t=%#v e=%#v", stT.Params, stE.Params)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("image lora tasks did not finish in time")
}
