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
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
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
