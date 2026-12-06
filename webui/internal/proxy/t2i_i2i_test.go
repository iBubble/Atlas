package proxy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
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

func TestT2IAndI2IWithLora(t *testing.T) {
	lorasDir := t.TempDir()
	t2iDir := filepath.Join(lorasDir, "z-image", "zit-detail-slider")
	i2iDir := filepath.Join(lorasDir, "qwen-edit-2511", "qwen-angles")
	for _, d := range []string{t2iDir, i2iDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(d, "adapter_config.json"), []byte(`{"r":16}`), 0o644)
		_ = os.WriteFile(filepath.Join(d, "adapter_model.safetensors"), []byte("W"), 0o644)
	}
	cat := map[string]any{
		"version": 1,
		"loras": []map[string]any{
			{
				"id": "zit-detail-slider", "target": "t2i", "name": "Detail Slider",
				"effect": "精细增减纹理", "kind": "peft",
				"host_path": t2iDir, "local_path": "/cache/z/zit-detail-slider",
				"recommended_scale": 0.8, "min_scale": -2.0, "max_scale": 2.0, "enabled": true,
			},
			{
				"id": "qwen-angles", "target": "i2i", "name": "Multiple Angles",
				"effect": "96机位视角", "kind": "peft",
				"host_path": i2iDir, "local_path": "/cache/i2i/qwen-angles",
				"recommended_scale": 0.9, "min_scale": 0.0, "max_scale": 1.5, "enabled": true,
			},
		},
	}
	rawCat, _ := json.Marshal(cat)
	_ = os.WriteFile(filepath.Join(lorasDir, "catalog.json"), rawCat, 0o644)
	reg := loras.NewRegistry(lorasDir, "", "")

	var seenT2I []map[string]any
	zUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenT2I = append(seenT2I, body)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output_format": "png",
			"data":          []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("Z"))}},
		})
	}))
	defer zUp.Close()

	var seenI2ILora string
	qUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(4 << 20)
		seenI2ILora = r.FormValue("lora")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output_format": "png",
			"data":          []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("Q"))}},
		})
	}))
	defer qUp.Close()

	store, _ := gallery.NewStore(t.TempDir())
	tm := tasks.NewManager(map[string]int{"video": 1})
	t2iP := NewT2IProxy(zUp.URL, 16<<20, 10*time.Second, tm, store)
	t2iP.SetLoraRegistry(reg)
	i2iP := NewI2IProxy(qUp.URL, 16<<20, 10*time.Second, tm, store)
	i2iP.SetLoraRegistry(reg)

	// 1. 未知 lora_id -> 400
	recBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPost, "/api/t2i/tasks", strings.NewReader(`{"prompt":"test","lora_id":"not-exist"}`))
	reqBad.Header.Set("Content-Type", "application/json")
	t2iP.HandleSubmit(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown lora_id, got %d", recBad.Code)
	}

	// 2. 合法负 scale (-1.25) 与越界 scale 回退推荐值 (0.8)
	req1 := httptest.NewRequest(http.MethodPost, "/api/t2i/tasks", strings.NewReader(`{"prompt":"neg scale","lora_id":"zit-detail-slider","lora_scale":-1.25}`))
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	t2iP.HandleSubmit(rec1, req1)
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d %s", rec1.Code, rec1.Body.String())
	}
	var tk1 tasks.Task
	_ = json.Unmarshal(rec1.Body.Bytes(), &tk1)

	req2 := httptest.NewRequest(http.MethodPost, "/api/t2i/tasks", strings.NewReader(`{"prompt":"out of range","lora_id":"zit-detail-slider","lora_scale":9.9}`))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	t2iP.HandleSubmit(rec2, req2)
	var tk2 tasks.Task
	_ = json.Unmarshal(rec2.Body.Bytes(), &tk2)

	// 3. I2I form 提交 lora_id
	var ibuf bytes.Buffer
	imw := multipart.NewWriter(&ibuf)
	_ = imw.WriteField("prompt", "换视角")
	_ = imw.WriteField("lora_id", "qwen-angles")
	_ = imw.WriteField("lora_scale", "0.95")
	pf, _ := imw.CreateFormFile("images", "ref.png")
	_, _ = pf.Write([]byte("IMG"))
	_ = imw.Close()
	reqI := httptest.NewRequest(http.MethodPost, "/api/i2i/tasks", &ibuf)
	reqI.Header.Set("Content-Type", imw.FormDataContentType())
	recI := httptest.NewRecorder()
	i2iP.HandleSubmit(recI, reqI)
	if recI.Code != http.StatusAccepted {
		t.Fatalf("i2i lora submit failed: %d %s", recI.Code, recI.Body.String())
	}
	var tkI tasks.Task
	_ = json.Unmarshal(recI.Body.Bytes(), &tkI)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s1, _ := tm.Get(tk1.ID)
		s2, _ := tm.Get(tk2.ID)
		sI, _ := tm.Get(tkI.ID)
		if s1.Status == tasks.StatusSucceeded && s2.Status == tasks.StatusSucceeded && sI.Status == tasks.StatusSucceeded {
			if s1.Params["lora_id"] != "zit-detail-slider" || s1.Params["lora_scale"] != -1.25 || s1.Params["lora_effect"] != "精细增减纹理" {
				t.Fatalf("unexpected t2i metaParams: %#v", s1.Params)
			}
			lora1, _ := seenT2I[0]["lora"].(map[string]any)
			lora2, _ := seenT2I[1]["lora"].(map[string]any)
			if lora1["local_path"] != "/cache/z/zit-detail-slider" || lora1["scale"] != -1.25 || lora2["scale"] != 0.8 {
				t.Fatalf("unexpected t2i upstream lora payloads: %#v %#v", lora1, lora2)
			}
			if !strings.Contains(seenI2ILora, `"/cache/i2i/qwen-angles"`) || !strings.Contains(seenI2ILora, `"scale":0.95`) {
				t.Fatalf("unexpected i2i upstream lora field: %q", seenI2ILora)
			}
			if sI.Params["lora_id"] != "qwen-angles" || sI.Params["lora_name"] != "Multiple Angles" {
				t.Fatalf("unexpected i2i metaParams: %#v", sI.Params)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("lora tasks did not finish in time")
}
