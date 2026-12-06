package proxy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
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

func TestMusicComposeFromImageUploadAndGallery(t *testing.T) {
	store, err := gallery.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	largePNG := makeTestPNG(t, 1600, 1200)
	galItem, err := store.Save("images", "z_img_01.png", largePNG, gallery.ItemMetadata{Prompt: "sunset harbor"})
	if err != nil {
		t.Fatalf("Save image: %v", err)
	}

	var decodedWidths []int
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen3.8-27b"}]}`))
		case "/v1/chat/completions":
			decodedWidths = nil
			var req struct {
				Messages []struct {
					Role    string `json:"role"`
					Content any    `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			for _, m := range req.Messages {
				if m.Role == "user" {
					if parts, ok := m.Content.([]any); ok {
						for _, p := range parts {
							pm, _ := p.(map[string]any)
							if pm["type"] == "image_url" {
								iu, _ := pm["image_url"].(map[string]any)
								rawURL, _ := iu["url"].(string)
								if idx := strings.Index(rawURL, ";base64,"); idx >= 0 {
									if imgBytes, decErr := base64.StdEncoding.DecodeString(rawURL[idx+8:]); decErr == nil {
										if cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(imgBytes)); cfgErr == nil {
											decodedWidths = append(decodedWidths, cfg.Width)
										}
									}
								}
							}
						}
					}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": `{"scene_summary":"海港日落渔火点点","title":"港湾夜曲","style":"warm indie folk guitar, 82 bpm","lyrics":"[verse]\n晚风吹过旧码头\n[chorus]\n海灯照亮归途"}`}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockLLM.Close()

	tm := tasks.NewManager(map[string]int{"music": 1})
	mp := NewMusicProxy("http://127.0.0.1:1", 16<<20, 10*time.Second, tm, store)
	mp.SetPromptExpander(NewPromptExpander(mockLLM.URL))

	// 1. Mixed upload (64x64) + gallery (1600x1200 downscaled <= 1024)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, _ := mw.CreateFormFile("images", "local.png")
	_, _ = part.Write(makeTestPNG(t, 64, 64))
	_ = mw.WriteField("image_gallery", galItem.Filename)
	_ = mw.WriteField("lang", "zh")
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/music/compose-from-image", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	mp.HandleComposeFromImage(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "港湾夜曲") {
		t.Fatalf("compose-from-image failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(decodedWidths) != 2 || decodedWidths[0] != 64 || decodedWidths[1] != 1024 {
		t.Fatalf("expected widths [64, 1024] after vision downscale, got %+v", decodedWidths)
	}

	// 2. Empty and path-traversal checks -> 400
	var emptyBuf bytes.Buffer
	emw := multipart.NewWriter(&emptyBuf)
	_ = emw.WriteField("hint", "only hint")
	_ = emw.Close()
	emptyReq := httptest.NewRequest(http.MethodPost, "/api/music/compose-from-image", &emptyBuf)
	emptyReq.Header.Set("Content-Type", emw.FormDataContentType())
	emptyRec := httptest.NewRecorder()
	mp.HandleComposeFromImage(emptyRec, emptyReq)
	if emptyRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty images, got %d", emptyRec.Code)
	}

	var travBuf bytes.Buffer
	tmw := multipart.NewWriter(&travBuf)
	_ = tmw.WriteField("image_gallery", "../secret.png")
	_ = tmw.Close()
	travReq := httptest.NewRequest(http.MethodPost, "/api/music/compose-from-image", &travBuf)
	travReq.Header.Set("Content-Type", tmw.FormDataContentType())
	travRec := httptest.NewRecorder()
	mp.HandleComposeFromImage(travRec, travReq)
	if travRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal gallery name, got %d", travRec.Code)
	}

	var overBuf bytes.Buffer
	omw := multipart.NewWriter(&overBuf)
	for i := 0; i < 4; i++ {
		p, _ := omw.CreateFormFile("images", "u.png")
		_, _ = p.Write(makeTestPNG(t, 16, 16))
	}
	_ = omw.WriteField("image_gallery", galItem.Filename)
	_ = omw.Close()
	overReq := httptest.NewRequest(http.MethodPost, "/api/music/compose-from-image", &overBuf)
	overReq.Header.Set("Content-Type", omw.FormDataContentType())
	overRec := httptest.NewRecorder()
	mp.HandleComposeFromImage(overRec, overReq)
	if overRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when exceeding 4 images, got %d", overRec.Code)
	}
}

func TestMusicAutoMTVChainCreation(t *testing.T) {
	store, err := gallery.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	refImg, err := store.Save("images", "cover_ref.png", makeTestPNG(t, 320, 180), gallery.ItemMetadata{Prompt: "sunset lighthouse"})
	if err != nil {
		t.Fatalf("Save ref image: %v", err)
	}

	mockYue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/generations":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":          "yue_auto_1",
				"model":       "YuE2-3B",
				"format":      "flac",
				"sample_rate": 48000,
				"duration_s":  22.0,
				"abc":         "X:1\nT:Auto\nM:4/4\nK:C\nCDEF|",
				"audio_b64":   base64.StdEncoding.EncodeToString([]byte("fLaC-AUTO-MTV-SONG")),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockYue.Close()

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen3.8-27b"}]}`))
		case "/v1/chat/completions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"content": `{"segments":[{"section":"[verse]","lyric_excerpt":"海风吹过","duration":12,"prompt":"Golden sunset lighthouse ocean waves, smooth dolly shot"},{"section":"[chorus]","lyric_excerpt":"灯塔闪烁","duration":12,"prompt":"Warm amber twilight shoreline wide sweeping camera"}]}`}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockLLM.Close()

	var h3RefSeen bool
	var h3Calls int
	mockH3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/videos":
			h3Calls++
			if err := r.ParseMultipartForm(8 << 20); err != nil {
				t.Fatalf("H3 ParseMultipartForm: %v", err)
			}
			if len(r.MultipartForm.File["input_reference"]) == 1 {
				h3RefSeen = true
			}
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("MP4-CLIP-AUTO"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockH3.Close()

	mockSub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/mtv/compose":
			if err := r.ParseMultipartForm(16 << 20); err != nil {
				t.Fatalf("Sub ParseMultipartForm: %v", err)
			}
			if len(r.MultipartForm.File["clips"]) != 2 || len(r.MultipartForm.File["audio"]) != 1 {
				t.Fatalf("expected 2 clips and 1 audio")
			}
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("X-MTV-Duration", "24.0")
			w.Header().Set("X-MTV-Clip-Count", "2")
			w.Header().Set("X-MTV-Timeline-Segments", "2")
			_, _ = w.Write([]byte("FINAL-MTV-MP4"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockSub.Close()

	tm := tasks.NewManager(map[string]int{"music": 1, "video": 1})
	tm.BindConcurrencyGroup("npu5", 1, "z_image", "qwen_edit", "image")
	tm.BindConcurrencyGroup("npu67", 1, "video", "recast", "mtv")

	mtv := NewMTVProxy(mockH3.URL, "http://127.0.0.1:1", "/lora/fl2v.safetensors", "", 32<<20, 15*time.Second, tm, store)
	mtv.SetPromptExpander(NewPromptExpander(mockLLM.URL))
	mtv.SetSubtitleClient(subtitle.NewClient(mockSub.URL, 10*time.Second))

	mp := NewMusicProxy(mockYue.URL, 32<<20, 15*time.Second, tm, store)
	mp.SetPromptExpander(NewPromptExpander(mockLLM.URL))
	mp.SetMTVProxy(mtv)

	reqBody, _ := json.Marshal(map[string]any{
		"style":               "cinematic folk ballad, acoustic guitar, 80 bpm",
		"lyrics":              "[verse]\n海风吹过\n[chorus]\n灯塔闪烁",
		"source_mode":         "img2song",
		"scene_summary":       "黄昏海边灯塔与海浪",
		"auto_mtv":            true,
		"mtv_video_mode":      "fl2va",
		"mtv_aspect_ratio":    "16:9",
		"mtv_transition":      "crossfade",
		"mtv_burn_lyrics":     true,
		"mtv_subtitle_style":  "classic",
		"mtv_cover_full_song": true,
		"mtv_ref_gallery":     []string{refImg.Filename},
	})
	rec := httptest.NewRecorder()
	mp.HandleSubmit(rec, httptest.NewRequest(http.MethodPost, "/api/music/tasks", bytes.NewReader(reqBody)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("submit music task failed: %d %s", rec.Code, rec.Body.String())
	}
	var musTask tasks.Task
	_ = json.Unmarshal(rec.Body.Bytes(), &musTask)

	var autoMtvID string
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		tk, ok := tm.Get(musTask.ID)
		if ok && tk.Status == tasks.StatusSucceeded {
			autoMtvID, _ = tk.Result["auto_mtv_task_id"].(string)
			break
		}
		if ok && tk.Status == tasks.StatusFailed {
			t.Fatalf("music task failed: %s", tk.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if autoMtvID == "" {
		t.Fatalf("expected non-empty auto_mtv_task_id in music result")
	}

	for time.Now().Before(deadline) {
		tk, ok := tm.Get(autoMtvID)
		if ok && tk.Status == tasks.StatusSucceeded {
			if h3Calls != 2 || !h3RefSeen {
				t.Fatalf("expected 2 fl2va H3 calls with input_reference, got calls=%d refSeen=%v", h3Calls, h3RefSeen)
			}
			vids, _ := store.List("videos")
			if len(vids) == 0 {
				t.Fatalf("expected final MTV video saved in gallery")
			}
			cacheDir := filepath.Join(store.BaseDir(), ".mtv_cache", autoMtvID)
			if _, statErr := os.Stat(cacheDir); !os.IsNotExist(statErr) {
				t.Fatalf("expected temporary clip cache %s removed after completion, err=%v", cacheDir, statErr)
			}
			return
		}
		if ok && tk.Status == tasks.StatusFailed {
			t.Fatalf("auto MTV task failed: %s", tk.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timeout waiting for chained auto MTV task")
}
