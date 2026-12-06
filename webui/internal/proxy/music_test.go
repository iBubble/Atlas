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
	"srvor-webui/internal/voiceclone"
)

func TestMusicProxyPlanTranscribeAndAsyncTask(t *testing.T) {
	var seenGenReq map[string]any
	var seenTranscribeAudio []byte

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/plan":
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":         "plan_1",
				"model":      "YuE2-3B",
				"abc":        "X:1\nT:Planned\nM:4/4\nK:C\nCDEF|",
				"cot":        req["cot"],
				"elapsed_ms": 120,
			})
		case "/v1/transcribe":
			if err := r.ParseMultipartForm(8 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			f, _, err := r.FormFile("audio")
			if err != nil {
				http.Error(w, "missing audio", http.StatusBadRequest)
				return
			}
			seenTranscribeAudio, _ = io.ReadAll(f)
			_ = f.Close()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":         "tr_1",
				"model":      "SheetSage2",
				"abc":        "X:1\nT:Transcribed\nM:4/4\nK:G\nGABc|",
				"duration_s": 14.2,
				"tempo":      112,
				"key":        "G major",
				"elapsed_ms": 230,
			})
		case "/v1/generations":
			if err := json.NewDecoder(r.Body).Decode(&seenGenReq); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":          "gen_1",
				"model":       "YuE2-3B",
				"format":      "flac",
				"sample_rate": 48000,
				"duration_s":  32.5,
				"abc":         "X:1\nT:Final\nM:4/4\nK:C\nCDEC|",
				"truncated":   false,
				"elapsed_ms":  450,
				"audio_b64":   base64.StdEncoding.EncodeToString([]byte("fLaC-MOCK-STEREO-48K")),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()

	store, err := gallery.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	tm := tasks.NewManager(map[string]int{"music": 1})
	mp := NewMusicProxy(up.URL, 16<<20, 10*time.Second, tm, store)

	// 1. Validation & /api/music/plan
	recBadPlan := httptest.NewRecorder()
	mp.HandlePlan(recBadPlan, httptest.NewRequest(http.MethodPost, "/api/music/plan", strings.NewReader(`{}`)))
	if recBadPlan.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty plan, got %d", recBadPlan.Code)
	}

	recPlan := httptest.NewRecorder()
	mp.HandlePlan(recPlan, httptest.NewRequest(http.MethodPost, "/api/music/plan", strings.NewReader(`{"style":"pop","lyrics":"[verse]\nhi","cot":"melody"}`)))
	if recPlan.Code != http.StatusOK || !strings.Contains(recPlan.Body.String(), "Planned") {
		t.Fatalf("plan failed: code=%d body=%s", recPlan.Code, recPlan.Body.String())
	}

	// 2. /api/music/transcribe multipart streaming
	var mbuf bytes.Buffer
	mw := multipart.NewWriter(&mbuf)
	part, err := mw.CreateFormFile("audio", "ref.wav")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = part.Write([]byte("RIFF-MOCK-AUDIO"))
	_ = mw.Close()

	reqTr := httptest.NewRequest(http.MethodPost, "/api/music/transcribe", &mbuf)
	reqTr.Header.Set("Content-Type", mw.FormDataContentType())
	recTr := httptest.NewRecorder()
	mp.HandleTranscribe(recTr, reqTr)
	if recTr.Code != http.StatusOK || !strings.Contains(recTr.Body.String(), "G major") || string(seenTranscribeAudio) != "RIFF-MOCK-AUDIO" {
		t.Fatalf("transcribe failed: code=%d body=%s audio=%q", recTr.Code, recTr.Body.String(), string(seenTranscribeAudio))
	}

	// 3. /api/music/tasks validation + async execution + gallery persistence
	recBadTask := httptest.NewRecorder()
	mp.HandleSubmit(recBadTask, httptest.NewRequest(http.MethodPost, "/api/music/tasks", strings.NewReader(`{"style":"pop","format":"ogg"}`)))
	if recBadTask.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid format ogg, got %d", recBadTask.Code)
	}

	submitBody := `{"style":"mandopop ballad","lyrics":"[verse]\n星光","cot":"full","format":"flac","abc":"X:1\nK:C\nCDEF|","seed":42}`
	recTask := httptest.NewRecorder()
	mp.HandleSubmit(recTask, httptest.NewRequest(http.MethodPost, "/api/music/tasks", strings.NewReader(submitBody)))
	if recTask.Code != http.StatusAccepted {
		t.Fatalf("HandleSubmit failed: code=%d body=%s", recTask.Code, recTask.Body.String())
	}
	var submitted tasks.Task
	if err := json.Unmarshal(recTask.Body.Bytes(), &submitted); err != nil {
		t.Fatalf("decode task: %v", err)
	}

	var final *tasks.Task
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tk, ok := tm.Get(submitted.ID)
		if ok && tk.Status == tasks.StatusSucceeded {
			final = tk
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if final == nil {
		t.Fatalf("music task %s did not succeed", submitted.ID)
	}
	if seenGenReq["response_format"] != "json" || seenGenReq["abc"] == "" {
		t.Fatalf("expected response_format=json and abc sent to upstream, got %+v", seenGenReq)
	}
	items, err := store.List("music")
	if err != nil || len(items) != 1 || items[0].ABC == "" || items[0].DurationS != 32.5 || items[0].Style != "mandopop ballad" {
		t.Fatalf("unexpected music gallery items: %+v err=%v", items, err)
	}
}

func TestMusicVoiceCloneEndToEnd(t *testing.T) {
	mockYuE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "g1", "model": "YuE2-3B", "format": "flac", "sample_rate": 48000, "duration_s": 40.0,
			"abc": "X:1\nK:C\nCDEF|", "audio_b64": base64.StdEncoding.EncodeToString([]byte("YUE-ORIG-AUDIO")),
		})
	}))
	defer mockYuE.Close()

	var convertedWithVoice string
	mockVC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/voices/learn" && r.Method == http.MethodPost:
			_ = r.ParseMultipartForm(4 << 20)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"voice":{"id":"vc_1234","name":"林先生嗓音","duration_s":11.5,"f0_median_hz":135.0,"pitch_label":"温暖中低音 (~135 Hz)","embedding_dim":192}}`))
		case r.URL.Path == "/v1/voices" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"voices":[{"id":"vc_1234","name":"林先生嗓音","duration_s":11.5,"f0_median_hz":135.0,"pitch_label":"温暖中低音 (~135 Hz)","embedding_dim":192}]}`))
		case r.URL.Path == "/v1/voices/convert" && r.Method == http.MethodPost:
			_ = r.ParseMultipartForm(4 << 20)
			convertedWithVoice = r.FormValue("voice_id")
			w.Header().Set("Content-Type", "audio/flac")
			w.Header().Set("X-VoiceClone-Voice-Id", convertedWithVoice)
			w.Header().Set("X-VoiceClone-Voice-Name", "林先生嗓音")
			w.Header().Set("X-VoiceClone-Pitch-Shift", "-5")
			w.Header().Set("X-VoiceClone-Duration", "40.2")
			_, _ = w.Write([]byte("CLONED-FLAC-AUDIO"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockVC.Close()

	store, _ := gallery.NewStore(t.TempDir())
	tm := tasks.NewManager(map[string]int{"music": 1})
	mp := NewMusicProxy(mockYuE.URL, 16<<20, 10*time.Second, tm, store)
	mp.SetVoiceCloneClient(voiceclone.NewClient(mockVC.URL, 10*time.Second))

	// 1. Learn voice
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fp, _ := mw.CreateFormFile("audio", "vocal.wav")
	_, _ = fp.Write([]byte("RIFF-VOCAL"))
	_ = mw.WriteField("name", "林先生嗓音")
	_ = mw.Close()
	reqLearn := httptest.NewRequest(http.MethodPost, "/api/music/voices/learn", &buf)
	reqLearn.Header.Set("Content-Type", mw.FormDataContentType())
	recLearn := httptest.NewRecorder()
	mp.HandleVoices(recLearn, reqLearn)
	if recLearn.Code != http.StatusOK || !strings.Contains(recLearn.Body.String(), "vc_1234") {
		t.Fatalf("learn failed: %d %s", recLearn.Code, recLearn.Body.String())
	}

	// 2. Submit music generation with cloned voice_id
	recSub := httptest.NewRecorder()
	mp.HandleSubmit(recSub, httptest.NewRequest(http.MethodPost, "/api/music/tasks",
		strings.NewReader(`{"style":"pop","lyrics":"[verse]\nhi","voice_id":"vc_1234","voice_name":"林先生嗓音","voice_auto_pitch":true}`)))
	if recSub.Code != http.StatusAccepted {
		t.Fatalf("submit failed: %d %s", recSub.Code, recSub.Body.String())
	}
	var tk tasks.Task
	_ = json.Unmarshal(recSub.Body.Bytes(), &tk)
	for i := 0; i < 100; i++ {
		got, _ := tm.Get(tk.ID)
		if got != nil && got.Status == tasks.StatusSucceeded {
			if convertedWithVoice != "vc_1234" || got.Result["voice_id"] != "vc_1234" {
				t.Fatalf("expected cloned voice_id=vc_1234, got %+v", got.Result)
			}
			items, _ := store.List("music")
			if len(items) != 1 || !strings.Contains(items[0].Model, "Seed-VC") {
				t.Fatalf("expected gallery model tag Seed-VC, got %+v", items)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timeout waiting for cloned music task")
}
