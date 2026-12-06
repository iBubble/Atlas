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
	"sync/atomic"
	"testing"
	"time"

	"srvor-webui/internal/gallery"
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
	"srvor-webui/internal/voiceclone"
)

func TestMTVStoryboardAndFL2VAPipeline(t *testing.T) {
	store, err := gallery.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	savedSong, err := store.Save("music", "yue2_song_01.flac", []byte("fLaC-AUDIO"), gallery.ItemMetadata{
		Prompt: "melancholic mandopop",
		Style:  "melancholic mandopop ballad, piano, 76 bpm",
		Lyrics: "[verse]\n窗外的雨\n[chorus]\n告别城市",
	})
	if err != nil {
		t.Fatalf("Save music: %v", err)
	}

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.8-27b"}]}`))
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"content": `{"scenes":["Rainy street neon reflection","Train departing twilight"]}`}},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockLLM.Close()

	zImgCount := 0
	mockZImg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		zImgCount++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString([]byte("PNG_KEYFRAME")) + `"}]}`))
	}))
	defer mockZImg.Close()

	h3Calls := 0
	mockH3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h3Calls++
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			t.Fatalf("H3 ParseMultipartForm: %v", err)
		}
		if r.FormValue("extra_params") == "" || len(r.MultipartForm.File["input_reference"]) != 1 {
			t.Fatalf("expected extra_params and 1 input_reference in fl2va clip call")
		}
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("MP4-CLIP"))
	}))
	defer mockH3.Close()

	mockSub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/mtv/compose" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			t.Fatalf("Sub ParseMultipartForm: %v", err)
		}
		if len(r.MultipartForm.File["clips"]) != 2 || len(r.MultipartForm.File["audio"]) != 1 {
			t.Fatalf("expected 2 clips and 1 audio in mtv compose")
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("X-MTV-Duration", "18.5")
		w.Header().Set("X-MTV-Clip-Count", "2")
		w.Header().Set("X-MTV-Timeline-Segments", "2")
		_, _ = w.Write([]byte("FINAL-MTV-MP4"))
	}))
	defer mockSub.Close()

	tm := tasks.NewManager(map[string]int{"video": 1, "music": 1})
	tm.BindConcurrencyGroup("npu5", 1, "z_image", "qwen_edit", "image")
	tm.BindConcurrencyGroup("npu67", 1, "video", "recast", "mtv")

	mtv := NewMTVProxy(mockH3.URL, mockZImg.URL, "/lora/fl2v.safetensors", "", 32<<20, 15*time.Second, tm, store)
	mtv.SetPromptExpander(NewPromptExpander(mockLLM.URL))
	mtv.SetSubtitleClient(subtitle.NewClient(mockSub.URL, 10*time.Second))

	// 1. Storyboard endpoint
	sbRec := httptest.NewRecorder()
	sbReq := httptest.NewRequest(http.MethodPost, "/api/music/mtv/storyboard", bytes.NewBufferString(`{"style":"ballad","clip_count":2,"video_mode":"fl2va"}`))
	mtv.HandleStoryboard(sbRec, sbReq)
	if sbRec.Code != http.StatusOK || !strings.Contains(sbRec.Body.String(), "Rainy street") {
		t.Fatalf("storyboard failed: %d %s", sbRec.Code, sbRec.Body.String())
	}

	// 2. Validation: fl2va without refs and auto_keyframes=false -> 400
	var badBuf bytes.Buffer
	badMW := multipart.NewWriter(&badBuf)
	_ = badMW.WriteField("music_filename", savedSong.Filename)
	_ = badMW.WriteField("video_mode", "fl2va")
	_ = badMW.Close()
	badReq := httptest.NewRequest(http.MethodPost, "/api/music/mtv/tasks", &badBuf)
	badReq.Header.Set("Content-Type", badMW.FormDataContentType())
	badRec := httptest.NewRecorder()
	mtv.HandleSubmit(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when fl2va has no refs or auto_keyframes, got %d", badRec.Code)
	}

	// 3. Full pipeline: fl2va + auto_keyframes=true
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("music_filename", savedSong.Filename)
	_ = mw.WriteField("video_mode", "fl2va")
	_ = mw.WriteField("clip_count", "2")
	_ = mw.WriteField("clip_duration", "10")
	_ = mw.WriteField("turbo", "fl2v_4step")
	_ = mw.WriteField("auto_keyframes", "true")
	_ = mw.WriteField("burn_lyrics", "true")
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/music/mtv/tasks", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	mtv.HandleSubmit(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("submit failed: %d %s", rec.Code, rec.Body.String())
	}
	var submitted tasks.Task
	_ = json.Unmarshal(rec.Body.Bytes(), &submitted)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tk, ok := tm.Get(submitted.ID)
		if ok && tk.Status == tasks.StatusSucceeded {
			if zImgCount != 2 || h3Calls != 2 {
				t.Fatalf("expected 2 keyframes & 2 H3 calls, got zImg=%d h3=%d", zImgCount, h3Calls)
			}
			return
		}
		if ok && tk.Status == tasks.StatusFailed {
			t.Fatalf("MTV task failed: %s", tk.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timeout waiting for MTV task completion")
}

func TestMTVExtractLyricsAndCustomSegments(t *testing.T) {
	store, _ := gallery.NewStore(t.TempDir())
	song, err := store.Save("music", "yue2_test_02.flac", []byte("fLaC-AUDIO"), gallery.ItemMetadata{
		Style:     "synthwave night drive",
		Lyrics:    "[verse]\n深夜街头霓虹闪烁\n[chorus]\n奔赴黎明的光",
		DurationS: 42.0,
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen"}]}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": `{"segments":[{"section":"[verse]","lyric_excerpt":"深夜街头","duration":15,"prompt":"Neon highway night drive"},{"section":"[chorus]","lyric_excerpt":"奔赴黎明","duration":15,"prompt":"Dawn skyline wide aerial"}]}`}},
			},
		})
	}))
	defer mockLLM.Close()

	mockSub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/mtv/extract-lyrics" {
			t.Fatalf("unexpected subtitle path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"duration_s":30.0,"cue_count":2,"formatted_lyrics":"[verse]\n本地识别测试歌词","segments":[{"section":"[verse]","start_s":0,"end_s":15,"duration":15,"lyric_excerpt":"本地识别测试歌词"}],"elapsed_ms":12}`))
	}))
	defer mockSub.Close()

	tm := tasks.NewManager(map[string]int{"video": 1, "music": 1})
	mtv := NewMTVProxy("http://127.0.0.1:1", "http://127.0.0.1:1", "", "", 16<<20, 10*time.Second, tm, store)
	mtv.SetPromptExpander(NewPromptExpander(mockLLM.URL))
	mtv.SetSubtitleClient(subtitle.NewClient(mockSub.URL, 10*time.Second))

	// 1. Gallery song direct read + auto_storyboard
	var gBuf bytes.Buffer
	gMW := multipart.NewWriter(&gBuf)
	_ = gMW.WriteField("music_filename", song.Filename)
	_ = gMW.WriteField("auto_storyboard", "true")
	_ = gMW.WriteField("clip_count", "2")
	_ = gMW.Close()
	gReq := httptest.NewRequest(http.MethodPost, "/api/music/mtv/extract-lyrics", &gBuf)
	gReq.Header.Set("Content-Type", gMW.FormDataContentType())
	gRec := httptest.NewRecorder()
	mtv.HandleExtractLyrics(gRec, gReq)
	if gRec.Code != http.StatusOK || !strings.Contains(gRec.Body.String(), `"source":"gallery"`) || !strings.Contains(gRec.Body.String(), "Neon highway") {
		t.Fatalf("gallery extract-lyrics failed: %d %s", gRec.Code, gRec.Body.String())
	}

	// 2. Local audio Whisper ASR path + auto_storyboard
	var lBuf bytes.Buffer
	lMW := multipart.NewWriter(&lBuf)
	ap, _ := lMW.CreateFormFile("audio", "local.mp3")
	_, _ = ap.Write([]byte("ID3-AUDIO"))
	_ = lMW.WriteField("auto_storyboard", "true")
	_ = lMW.Close()
	lReq := httptest.NewRequest(http.MethodPost, "/api/music/mtv/extract-lyrics", &lBuf)
	lReq.Header.Set("Content-Type", lMW.FormDataContentType())
	lRec := httptest.NewRecorder()
	mtv.HandleExtractLyrics(lRec, lReq)
	if lRec.Code != http.StatusOK || !strings.Contains(lRec.Body.String(), `"source":"whisper"`) || !strings.Contains(lRec.Body.String(), "本地识别测试歌词") {
		t.Fatalf("local audio extract-lyrics failed: %d %s", lRec.Code, lRec.Body.String())
	}
}

func makeMTVTestPNG(t *testing.T, r, g, b uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	img.Set(4, 4, color.RGBA{R: r, G: g, B: b, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMTVGalleryReferenceImages(t *testing.T) {
	store, err := gallery.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	song, err := store.Save("music", "yue2_gal_ref.flac", []byte("fLaC-AUDIO"), gallery.ItemMetadata{
		Style: "dreamy synth ballad", Lyrics: "[verse]\n星海微光", DurationS: 16.0,
	})
	if err != nil {
		t.Fatalf("Save music: %v", err)
	}
	png1 := makeMTVTestPNG(t, 220, 80, 60)
	png2 := makeMTVTestPNG(t, 60, 140, 230)
	img1, err := store.Save("images", "gal_ref_1.png", png1, gallery.ItemMetadata{Prompt: "sunset coast"})
	if err != nil {
		t.Fatalf("Save img1: %v", err)
	}
	img2, err := store.Save("images", "gal_ref_2.png", png2, gallery.ItemMetadata{Prompt: "neon harbor"})
	if err != nil {
		t.Fatalf("Save img2: %v", err)
	}

	var zImgCount atomic.Int32
	mockZImg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		zImgCount.Add(1)
		http.Error(w, "should not call z-image", http.StatusInternalServerError)
	}))
	defer mockZImg.Close()

	var lastRefCount atomic.Int32
	var lastExtra atomic.Value
	mockH3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/videos/sync" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			t.Fatalf("ParseMultipartForm: %v", err)
		}
		cnt := len(r.MultipartForm.File["input_reference"]) + len(r.MultipartForm.File["input_references"])
		lastRefCount.Store(int32(cnt))
		lastExtra.Store(r.FormValue("extra_params"))
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("MP4-CLIP"))
	}))
	defer mockH3.Close()

	mockSub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("X-MTV-Duration", "10.0")
		w.Header().Set("X-MTV-Clip-Count", "1")
		_, _ = w.Write([]byte("FINAL-MTV-MP4"))
	}))
	defer mockSub.Close()

	tm := tasks.NewManager(map[string]int{"video": 1, "music": 1})
	tm.BindConcurrencyGroup("npu67", 1, "video", "recast", "mtv")
	mtv := NewMTVProxy(mockH3.URL, mockZImg.URL, "/lora/fl2v.safetensors", "/lora/ref2v.safetensors", 32<<20, 15*time.Second, tm, store)
	mtv.SetSubtitleClient(subtitle.NewClient(mockSub.URL, 10*time.Second))

	submitAndWait := func(name string, fields map[string]string, galRefs []string, localCount int, wantRefs int, wantFrameIdx bool) {
		t.Helper()
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("music_filename", song.Filename)
		_ = mw.WriteField("clip_count", "1")
		_ = mw.WriteField("clip_duration", "5")
		_ = mw.WriteField("auto_keyframes", "false")
		_ = mw.WriteField("scene_prompts", `["starlight ocean breeze"]`)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		for _, fn := range galRefs {
			_ = mw.WriteField("ref_gallery", fn)
		}
		for i := 0; i < localCount; i++ {
			part, _ := mw.CreateFormFile("refs", "local_ref.png")
			_, _ = part.Write(png1)
		}
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/music/mtv/tasks", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		mtv.HandleSubmit(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("[%s] 期望 202, 实际 %d: %s", name, rec.Code, rec.Body.String())
		}
		var tk tasks.Task
		_ = json.Unmarshal(rec.Body.Bytes(), &tk)
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			cur, ok := tm.Get(tk.ID)
			if ok && cur.Status == tasks.StatusSucceeded {
				if int(lastRefCount.Load()) != wantRefs {
					t.Fatalf("[%s] 期望 H3 收到 %d 张参考图, 实际 %d", name, wantRefs, lastRefCount.Load())
				}
				extra, _ := lastExtra.Load().(string)
				if wantFrameIdx && !strings.Contains(extra, `"frame_indices":[0,-1]`) {
					t.Fatalf("[%s] 双图 fl2va 缺少 frame_indices, extra=%s", name, extra)
				}
				return
			}
			if ok && cur.Status == tasks.StatusFailed {
				t.Fatalf("[%s] 任务意外失败: %s", name, cur.Error)
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("[%s] 等待任务完成超时", name)
	}

	// 1. 仅传 ref_gallery（1 张 fl2va & 2 张 ref2va）+ auto_keyframes=false
	submitAndWait("fl2va_1_gal", map[string]string{"video_mode": "fl2va"}, []string{img1.Filename}, 0, 1, false)
	submitAndWait("ref2va_2_gal", map[string]string{"video_mode": "ref2va"}, []string{img1.Filename, img2.Filename}, 0, 2, false)
	if zImgCount.Load() != 0 {
		t.Fatalf("已有画廊参考图时不应触发 Z-Image 生图, 实际=%d", zImgCount.Load())
	}

	// 2. 本地 1 张 + 画廊 1 张混选（fl2va 收到 2 张与 frame_indices）
	submitAndWait("fl2va_mixed", map[string]string{"video_mode": "fl2va"}, []string{img2.Filename}, 1, 2, true)

	// 3. 本地 1 张 + 画廊 2 张超限（>2 张）-> 400
	expectBad := func(name string, galRefs []string, localCount int) {
		t.Helper()
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("music_filename", song.Filename)
		_ = mw.WriteField("video_mode", "fl2va")
		_ = mw.WriteField("auto_keyframes", "false")
		for _, fn := range galRefs {
			_ = mw.WriteField("ref_gallery", fn)
		}
		for i := 0; i < localCount; i++ {
			part, _ := mw.CreateFormFile("refs", "local_ref.png")
			_, _ = part.Write(png1)
		}
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/music/mtv/tasks", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		mtv.HandleSubmit(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("[%s] 期望 400, 实际 %d: %s", name, rec.Code, rec.Body.String())
		}
	}

	expectBad("over_limit", []string{img1.Filename, img2.Filename}, 1)
	// 4. 路径穿越与不存在文件名 -> 400
	expectBad("path_traversal", []string{"../secret.png"}, 0)
	expectBad("missing_file", []string{"not_exist_999.png"}, 0)
}

func TestMTVProxyLipSyncWithVocalSeparation(t *testing.T) {
	store, err := gallery.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("gallery init failed: %v", err)
	}
	song, err := store.Save("music", "vocal_song.flac", []byte("FLACDATA"), gallery.ItemMetadata{
		Model: "YuE2", Style: "emotional mandopop", Lyrics: "[verse]\n夜色微凉微风起", DurationS: 12.0,
	})
	if err != nil {
		t.Fatalf("save song: %v", err)
	}

	h3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/videos/sync":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("CLIPMP4"))
		case "/v1/videos":
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer h3Srv.Close()

	var sepCalls atomic.Int32
	vcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/voices/separate-vocals":
			sepCalls.Add(1)
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write([]byte("RIFF_16K_VOCALS"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer vcSrv.Close()

	var seenLip, seenVocals atomic.Bool
	subSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/mtv/compose":
			_ = r.ParseMultipartForm(4 << 20)
			seenLip.Store(r.FormValue("lip_sync") == "true")
			_, _, vErr := r.FormFile("vocals")
			seenVocals.Store(vErr == nil)
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("X-MTV-Duration", "12.0")
			w.Header().Set("X-MTV-Clip-Count", "1")
			w.Header().Set("X-MTV-Timeline-Segments", "1")
			w.Header().Set("X-MTV-Cue-Count", "1")
			w.Header().Set("X-MTV-LipSync-Frames", "64")
			_, _ = w.Write([]byte("FINAL_LIPSYNC_MTV"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer subSrv.Close()

	tm := tasks.NewManager(map[string]int{"mtv": 1})
	mtv := NewMTVProxy(h3Srv.URL, "", "", "", 16<<20, 10*time.Second, tm, store)
	mtv.SetSubtitleClient(subtitle.NewClient(subSrv.URL, 5*time.Second))
	mtv.SetVoiceCloneClient(voiceclone.NewClient(vcSrv.URL, 5*time.Second))

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("music_filename", song.Filename)
	_ = mw.WriteField("video_mode", "t2va")
	_ = mw.WriteField("clip_count", "1")
	_ = mw.WriteField("clip_duration", "12")
	_ = mw.WriteField("lip_sync", "true")
	segBytes, _ := json.Marshal([]map[string]any{
		{"section": "[verse]", "lyric_excerpt": "夜色微凉微风起", "duration": 12, "prompt": "Lead singer close-up facing camera under warm light"},
	})
	_ = mw.WriteField("segments", string(segBytes))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/music/mtv/tasks", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	mtv.HandleSubmit(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
	var task tasks.Task
	_ = json.Unmarshal(rec.Body.Bytes(), &task)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		cur, ok := tm.Get(task.ID)
		if ok && cur.Status == tasks.StatusSucceeded {
			if cur.Params["lip_sync"] != true || sepCalls.Load() != 1 || !seenLip.Load() || !seenVocals.Load() || cur.Result["lipsync_frames"] != 64 {
				t.Fatalf("lip-sync MTV assertions failed: params=%#v sep=%d lip=%v vocals=%v res=%#v", cur.Params, sepCalls.Load(), seenLip.Load(), seenVocals.Load(), cur.Result)
			}
			return
		}
		if ok && cur.Status == tasks.StatusFailed {
			t.Fatalf("unexpected MTV failure: %s", cur.Error)
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timeout waiting MTV lip-sync task")
}
