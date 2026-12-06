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
	"sync/atomic"
	"testing"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/loras"
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
	"srvor-webui/internal/voiceclone"
)

func submitVideoForm(t *testing.T, vp *VideoProxy, fields map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/videos/tasks", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	vp.HandleSubmit(rec, req)
	return rec
}

func waitVideoTaskDone(t *testing.T, tm *tasks.Manager, id string) *tasks.Task {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tk, ok := tm.Get(id)
		if ok && (tk.Status == tasks.StatusSucceeded || tk.Status == tasks.StatusFailed) {
			return tk
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("task %s did not finish in time", id)
	return nil
}

func TestVideoProxySubtitleScenarios(t *testing.T) {
	vidUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("RAW_MP4"))
	}))
	defer vidUp.Close()

	subSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(4 << 20)
		prompt := r.FormValue("prompt")
		langs := r.FormValue("langs")
		if strings.Contains(prompt, "silent") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "no_speech", "message": "未检测到有效人声对白"})
			return
		}
		if strings.Contains(prompt, "suberr") {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"detail":"burn boom"}`))
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("X-Subtitle-Status", "burned")
		w.Header().Set("X-Subtitle-Langs", langs)
		w.Header().Set("X-Subtitle-Count", "1")
		w.Header().Set("X-Subtitle-Elapsed-Ms", "500")
		w.Header().Set("X-Subtitle-Preview-B64", base64.StdEncoding.EncodeToString([]byte("[0.0s-2.0s] 测试字幕")))
		_, _ = w.Write([]byte("BURNED_" + langs))
	}))
	defer subSrv.Close()

	outDir := t.TempDir()
	store, _ := gallery.NewStore(outDir)
	tm := tasks.NewManager(map[string]int{"video": 2})
	vp := NewVideoProxy(vidUp.URL, "", "", 16<<20, 10*time.Second, tm, store)
	vp.SetSubtitleClient(subtitle.NewClient(subSrv.URL, 5*time.Second))

	// 1. 勾选字幕但未选语言 -> 400
	badRec := submitVideoForm(t, vp, map[string]string{
		"task": "t2va", "prompt": "hello", "subtitle_enabled": "true",
		"subtitle_zh": "false", "subtitle_en": "false",
	})
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when subtitle enabled without language, got %d", badRec.Code)
	}

	// 2. 勾选单中文烧录成功，磁盘 MP4 被替换为烧录版
	recZh := submitVideoForm(t, vp, map[string]string{
		"task": "t2va", "prompt": "中文播报", "subtitle_enabled": "true",
		"subtitle_zh": "true", "subtitle_en": "false",
	})
	if recZh.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", recZh.Code)
	}
	var tkZh tasks.Task
	_ = json.Unmarshal(recZh.Body.Bytes(), &tkZh)
	doneZh := waitVideoTaskDone(t, tm, tkZh.ID)
	if doneZh.Status != tasks.StatusSucceeded || doneZh.Params["subtitle_status"] != "burned" {
		t.Fatalf("expected burned zh task, got status=%s params=%#v", doneZh.Status, doneZh.Params)
	}
	itemZh := doneZh.Result["item"].(gallery.ItemMetadata)
	bZh, _ := os.ReadFile(filepath.Join(outDir, "videos", itemZh.Filename))
	if string(bZh) != "BURNED_zh" {
		t.Fatalf("expected BURNED_zh on disk, got %q", string(bZh))
	}

	// 3. 勾选中英双语烧录成功
	recBi := submitVideoForm(t, vp, map[string]string{
		"task": "t2va", "prompt": "双语对白", "subtitle_enabled": "true",
		"subtitle_zh": "true", "subtitle_en": "true",
	})
	var tkBi tasks.Task
	_ = json.Unmarshal(recBi.Body.Bytes(), &tkBi)
	doneBi := waitVideoTaskDone(t, tm, tkBi.ID)
	itemBi := doneBi.Result["item"].(gallery.ItemMetadata)
	bBi, _ := os.ReadFile(filepath.Join(outDir, "videos", itemBi.Filename))
	if string(bBi) != "BURNED_zh,en" {
		t.Fatalf("expected BURNED_zh,en on disk, got %q", string(bBi))
	}

	// 4. 无人声 no_speech 自动降级保留原始 MP4
	recSilent := submitVideoForm(t, vp, map[string]string{
		"task": "t2va", "prompt": "silent ocean", "subtitle_enabled": "true",
		"subtitle_zh": "true",
	})
	var tkSilent tasks.Task
	_ = json.Unmarshal(recSilent.Body.Bytes(), &tkSilent)
	doneSilent := waitVideoTaskDone(t, tm, tkSilent.ID)
	if doneSilent.Status != tasks.StatusSucceeded || doneSilent.Params["subtitle_status"] != "no_speech" {
		t.Fatalf("expected no_speech fallback, got %#v", doneSilent.Params)
	}
	itemSilent := doneSilent.Result["item"].(gallery.ItemMetadata)
	bSilent, _ := os.ReadFile(filepath.Join(outDir, "videos", itemSilent.Filename))
	if string(bSilent) != "RAW_MP4" {
		t.Fatalf("expected RAW_MP4 preserved on no_speech, got %q", string(bSilent))
	}

	// 5. 边车 500 报错自动降级保留原始 MP4，不丢视频
	recErr := submitVideoForm(t, vp, map[string]string{
		"task": "t2va", "prompt": "suberr test", "subtitle_enabled": "true",
		"subtitle_en": "true",
	})
	var tkErr tasks.Task
	_ = json.Unmarshal(recErr.Body.Bytes(), &tkErr)
	doneErr := waitVideoTaskDone(t, tm, tkErr.ID)
	if doneErr.Status != tasks.StatusSucceeded || doneErr.Params["subtitle_status"] != "failed" {
		t.Fatalf("expected failed subtitle fallback, got %#v", doneErr.Params)
	}
	itemErr := doneErr.Result["item"].(gallery.ItemMetadata)
	bErr, _ := os.ReadFile(filepath.Join(outDir, "videos", itemErr.Filename))
	if string(bErr) != "RAW_MP4" {
		t.Fatalf("expected RAW_MP4 preserved on subtitle error, got %q", string(bErr))
	}
}

func TestVideoProxyEnforcesFixedFPSAndDurationRange(t *testing.T) {
	var upstreamCalls atomic.Int32
	var lastFPS atomic.Value
	vidUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		_ = r.ParseMultipartForm(4 << 20)
		fps := r.FormValue("fps")
		lastFPS.Store(fps)
		if fps != "24" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("Video generation failed: MiniMax H3 output fps is fixed at 24"))
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("OK_MP4"))
	}))
	defer vidUp.Close()

	store, _ := gallery.NewStore(t.TempDir())
	tm := tasks.NewManager(map[string]int{"video": 2})
	vp := NewVideoProxy(vidUp.URL, "", "", 16<<20, 10*time.Second, tm, store)

	// 1. 传入 fps=30 时自动归一化为 24，不报上游 500
	rec := submitVideoForm(t, vp, map[string]string{
		"task": "t2va", "prompt": "fps clamp test", "fps": "30", "duration": "5",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d body=%s", rec.Code, rec.Body.String())
	}
	var tk tasks.Task
	_ = json.Unmarshal(rec.Body.Bytes(), &tk)
	done := waitVideoTaskDone(t, tm, tk.ID)
	if done.Status != tasks.StatusSucceeded {
		t.Fatalf("expected succeeded, got %s err=%s", done.Status, done.Error)
	}
	if gotFPS, _ := lastFPS.Load().(string); gotFPS != "24" {
		t.Fatalf("expected upstream fps=24, got %q", gotFPS)
	}
	if done.Params["fps"] != 24 {
		t.Fatalf("expected task params fps=24, got %#v", done.Params["fps"])
	}

	// 2. 越界或非法 duration 在入队前直接返回 400，不调用上游
	beforeBad := upstreamCalls.Load()
	for _, badDur := range []string{"2", "16", "0", "abc"} {
		badRec := submitVideoForm(t, vp, map[string]string{
			"task": "t2va", "prompt": "bad duration", "duration": badDur,
		})
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("duration=%q expected 400, got %d body=%s", badDur, badRec.Code, badRec.Body.String())
		}
	}
	if upstreamCalls.Load() != beforeBad {
		t.Fatalf("invalid duration should not call upstream, delta=%d", upstreamCalls.Load()-beforeBad)
	}

	// 3. 边界值 4 与 15 正常入队并完成
	for _, okDur := range []string{"4", "15"} {
		okRec := submitVideoForm(t, vp, map[string]string{
			"task": "t2va", "prompt": "boundary duration " + okDur, "duration": okDur,
		})
		if okRec.Code != http.StatusAccepted {
			t.Fatalf("duration=%q expected 202, got %d body=%s", okDur, okRec.Code, okRec.Body.String())
		}
		var btk tasks.Task
		_ = json.Unmarshal(okRec.Body.Bytes(), &btk)
		bdone := waitVideoTaskDone(t, tm, btk.ID)
		if bdone.Status != tasks.StatusSucceeded {
			t.Fatalf("boundary duration=%q failed: %s", okDur, bdone.Error)
		}
	}
}

func TestVideoProxyWithLoraRegistry(t *testing.T) {
	lorasDir := t.TempDir()
	fl2vPath := filepath.Join(lorasDir, "fl2v.safetensors")
	_ = os.WriteFile(fl2vPath, []byte("FL2V"), 0o644)
	peftDir := filepath.Join(lorasDir, "minimax-h3", "h3-realism-slider")
	_ = os.MkdirAll(peftDir, 0o755)
	_ = os.WriteFile(filepath.Join(peftDir, "adapter_config.json"), []byte(`{"r":16}`), 0o644)
	_ = os.WriteFile(filepath.Join(peftDir, "adapter_model.safetensors"), []byte("W"), 0o644)

	cat := map[string]any{
		"version": 1,
		"loras": []map[string]any{{
			"id": "h3-realism-slider", "target": "video", "name": "Realism Slider",
			"effect": "提升皮肤自然度", "kind": "peft",
			"host_path": peftDir, "local_path": "/root/.cache/vllm/loras/minimax-h3/h3-realism-slider",
			"recommended_scale": 1.2, "min_scale": 0.25, "max_scale": 2.0,
			"tasks": []string{"t2va", "fl2va"}, "enabled": true,
		}},
	}
	rawCat, _ := json.Marshal(cat)
	_ = os.WriteFile(filepath.Join(lorasDir, "catalog.json"), rawCat, 0o644)
	reg := loras.NewRegistry(lorasDir, fl2vPath, "")

	var lastExtra, lastLora string
	vidUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(4 << 20)
		lastExtra = r.FormValue("extra_params")
		lastLora = r.FormValue("lora")
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("OK_MP4"))
	}))
	defer vidUp.Close()

	store, _ := gallery.NewStore(t.TempDir())
	tm := tasks.NewManager(map[string]int{"video": 1})
	vp := NewVideoProxy(vidUp.URL, fl2vPath, "", 16<<20, 10*time.Second, tm, store)
	vp.SetLoraRegistry(reg)

	// 1. 社区 PEFT LoRA（即使同时误传 turbo_mode 也禁用 turbo 并保留 sampler_mode）
	rec := submitVideoForm(t, vp, map[string]string{
		"task": "t2va", "prompt": "portrait", "turbo_mode": "fl2v_4step",
		"sampler_mode": "euler", "lora_id": "h3-realism-slider", "lora_scale": "1.35",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d %s", rec.Code, rec.Body.String())
	}
	var tk tasks.Task
	_ = json.Unmarshal(rec.Body.Bytes(), &tk)
	done := waitVideoTaskDone(t, tm, tk.ID)
	if done.Status != tasks.StatusSucceeded {
		t.Fatalf("expected succeeded, got %s err=%s", done.Status, done.Error)
	}
	if done.Params["turbo_mode"] != "none" || done.Params["lora_id"] != "h3-realism-slider" || done.Params["lora_scale"] != 1.35 {
		t.Fatalf("unexpected video params: %#v", done.Params)
	}
	if !strings.Contains(lastExtra, `"sampler_mode":"euler"`) {
		t.Fatalf("expected sampler_mode kept for peft lora, got %s", lastExtra)
	}
	if !strings.Contains(lastLora, `"local_path":"/root/.cache/vllm/loras/minimax-h3/h3-realism-slider"`) || !strings.Contains(lastLora, `"scale":1.35`) {
		t.Fatalf("unexpected upstream lora: %s", lastLora)
	}

	// 2. turbo4 匹配 task=t2va 应 400 拒绝（turbo4 仅限 fl2va）
	badTurbo := submitVideoForm(t, vp, map[string]string{
		"task": "t2va", "prompt": "wrong task", "lora_id": "turbo4",
	})
	if badTurbo.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when turbo4 used with t2va, got %d", badTurbo.Code)
	}

	// 3. 未知 lora_id -> 400
	badUnknown := submitVideoForm(t, vp, map[string]string{
		"task": "t2va", "prompt": "unknown", "lora_id": "no-such-lora",
	})
	if badUnknown.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown video lora_id, got %d", badUnknown.Code)
	}

	// 4. lora_id=turbo4 搭配 task=fl2va 等效开启 fl2v_4step（不含 sampler_mode）
	var tBuf bytes.Buffer
	tmw := multipart.NewWriter(&tBuf)
	_ = tmw.WriteField("task", "fl2va")
	_ = tmw.WriteField("prompt", "turbo fl2v test")
	_ = tmw.WriteField("lora_id", "turbo4")
	tf, _ := tmw.CreateFormFile("references", "first.png")
	_, _ = tf.Write([]byte("IMG1"))
	_ = tmw.Close()
	tReq := httptest.NewRequest(http.MethodPost, "/api/videos/tasks", &tBuf)
	tReq.Header.Set("Content-Type", tmw.FormDataContentType())
	tRec := httptest.NewRecorder()
	vp.HandleSubmit(tRec, tReq)
	if tRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on turbo4 fl2va, got %d %s", tRec.Code, tRec.Body.String())
	}
	var tTk tasks.Task
	_ = json.Unmarshal(tRec.Body.Bytes(), &tTk)
	tDone := waitVideoTaskDone(t, tm, tTk.ID)
	if tDone.Status != tasks.StatusSucceeded || tDone.Params["turbo_mode"] != "fl2v_4step" || tDone.Params["lora_id"] != "turbo4" {
		t.Fatalf("unexpected turbo4 task result: status=%s params=%#v", tDone.Status, tDone.Params)
	}
	if strings.Contains(lastExtra, "sampler_mode") || !strings.Contains(lastLora, `"name":"turbo4"`) {
		t.Fatalf("unexpected turbo4 upstream payload: extra=%s lora=%s", lastExtra, lastLora)
	}
}

func TestVideoProxyLipSyncBeforeSubtitle(t *testing.T) {
	vidUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/videos/sync":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("RAW_H3_MP4"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer vidUp.Close()

	var order []string
	vcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/voices/separate-vocals":
			order = append(order, "separate")
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write([]byte("VOCALS_16K"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer vcSrv.Close()

	subSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/videos/lip-sync":
			_ = r.ParseMultipartForm(4 << 20)
			if r.FormValue("no_face") == "1" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"no_face_or_speech","synced_frames":0,"total_frames":24,"message":"无正脸"}`))
				return
			}
			f, _, _ := r.FormFile("video")
			vidIn, _ := io.ReadAll(f)
			_ = f.Close()
			if string(vidIn) == "RAW_H3_NO_FACE" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"no_face_or_speech","synced_frames":0,"total_frames":24,"message":"未检测到正脸"}`))
				return
			}
			vf, _, vErr := r.FormFile("vocals")
			if vErr != nil {
				http.Error(w, "missing vocals", http.StatusBadRequest)
				return
			}
			_ = vf.Close()
			order = append(order, "lipsync")
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("X-LipSync-Status", "synced")
			w.Header().Set("X-LipSync-Frames", "42")
			w.Header().Set("X-LipSync-Total-Frames", "60")
			_, _ = w.Write([]byte("LIPSYNCED_MP4"))
		case "/v1/subtitles/burn":
			_ = r.ParseMultipartForm(4 << 20)
			f, _, _ := r.FormFile("video")
			vidIn, _ := io.ReadAll(f)
			_ = f.Close()
			if string(vidIn) != "LIPSYNCED_MP4" {
				http.Error(w, "expected lip-synced video before burn", http.StatusBadRequest)
				return
			}
			order = append(order, "burn")
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("X-Subtitle-Status", "burned")
			w.Header().Set("X-Subtitle-Langs", r.FormValue("langs"))
			w.Header().Set("X-Subtitle-Count", "1")
			_, _ = w.Write([]byte("FINAL_LIP_SUB_MP4"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer subSrv.Close()

	outDir := t.TempDir()
	store, _ := gallery.NewStore(outDir)
	tm := tasks.NewManager(map[string]int{"video": 1})
	vp := NewVideoProxy(vidUp.URL, "", "", 16<<20, 10*time.Second, tm, store)
	vp.SetSubtitleClient(subtitle.NewClient(subSrv.URL, 5*time.Second))
	vp.SetVoiceCloneClient(voiceclone.NewClient(vcSrv.URL, 5*time.Second))

	rec := submitVideoForm(t, vp, map[string]string{
		"task": "t2va", "prompt": "singer close up", "lip_sync": "true",
		"subtitle_enabled": "true", "subtitle_zh": "true",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
	var tk tasks.Task
	_ = json.Unmarshal(rec.Body.Bytes(), &tk)
	done := waitVideoTaskDone(t, tm, tk.ID)
	if done.Status != tasks.StatusSucceeded || done.Params["lipsync_status"] != "synced" || done.Result["lipsync_frames"] != 42 {
		t.Fatalf("unexpected synced task: status=%s params=%#v res=%#v err=%s", done.Status, done.Params, done.Result, done.Error)
	}
	if strings.Join(order, ",") != "separate,lipsync,burn" {
		t.Fatalf("expected order separate,lipsync,burn, got %v", order)
	}
	item := done.Result["item"].(gallery.ItemMetadata)
	b, _ := os.ReadFile(filepath.Join(outDir, "videos", item.Filename))
	if string(b) != "FINAL_LIP_SUB_MP4" {
		t.Fatalf("expected FINAL_LIP_SUB_MP4 on disk, got %q", string(b))
	}

	// 验证 no_face_or_speech 场景自动保留原片，不中断视频任务
	vidNoFaceUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("RAW_H3_NO_FACE"))
	}))
	defer vidNoFaceUp.Close()
	vpNF := NewVideoProxy(vidNoFaceUp.URL, "", "", 16<<20, 10*time.Second, tm, store)
	vpNF.SetSubtitleClient(subtitle.NewClient(subSrv.URL, 5*time.Second))
	recNF := submitVideoForm(t, vpNF, map[string]string{"task": "t2va", "prompt": "landscape sunset", "lip_sync": "true"})
	var tkNF tasks.Task
	_ = json.Unmarshal(recNF.Body.Bytes(), &tkNF)
	doneNF := waitVideoTaskDone(t, tm, tkNF.ID)
	if doneNF.Status != tasks.StatusSucceeded || doneNF.Params["lipsync_status"] != "no_face_or_speech" {
		t.Fatalf("expected no_face_or_speech fallback, got status=%s params=%#v", doneNF.Status, doneNF.Params)
	}
	itemNF := doneNF.Result["item"].(gallery.ItemMetadata)
	bNF, _ := os.ReadFile(filepath.Join(outDir, "videos", itemNF.Filename))
	if string(bNF) != "RAW_H3_NO_FACE" {
		t.Fatalf("expected RAW_H3_NO_FACE preserved, got %q", string(bNF))
	}
}
