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
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
	"srvor-webui/internal/voiceclone"
)

func newMockVoiceCloneServer(t *testing.T, sawTTS, sawLearn, sawConv *int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/progress":
			_ = json.NewEncoder(w).Encode(voiceclone.ProgressInfo{
				Active:      true,
				Stage:       "diffusing",
				StageLabel:  "Seed-VC 正在渲染目标音色（第 1/1 段）",
				Detail:      "第 1/1 段 · DiT 声纹扩散采样中",
				Progress:    60,
				ETASeconds:  15,
				Chunk:       1,
				TotalChunks: 1,
			})
		case r.URL.Path == "/v1/voices/learn":
			*sawLearn++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"voice": voiceclone.VoiceProfile{ID: "vc_uploaded", Name: "上传声纹", EmbeddingDim: 192},
			})
		case r.URL.Path == "/v1/voices/tts-clone":
			*sawTTS++
			w.Header().Set("X-VoiceClone-Voice-Name", "上传声纹")
			w.Header().Set("X-VoiceClone-TTS-Voice", "zh-CN-YunxiNeural")
			w.Header().Set("X-VoiceClone-Duration", "3.2")
			_, _ = io.WriteString(w, "fLaC-TTS")
		case r.URL.Path == "/v1/voices/convert":
			*sawConv++
			w.Header().Set("X-VoiceClone-Voice-Name", "上传声纹")
			w.Header().Set("X-VoiceClone-Duration", "10.0")
			_, _ = io.WriteString(w, "fLaC-CONV")
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestVoiceCloneStudioAndUploadedVoiceInMusicAndMTV(t *testing.T) {
	var sawTTS, sawLearn, sawConv int
	vcSrv := newMockVoiceCloneServer(t, &sawTTS, &sawLearn, &sawConv)
	defer vcSrv.Close()

	yueSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/generations" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "g1", "format": "flac", "sample_rate": 48000, "duration_s": 10.0,
				"audio_b64": base64.StdEncoding.EncodeToString([]byte("fLaC-YUE")),
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer yueSrv.Close()

	vidSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/videos/sync" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = io.WriteString(w, "MP4RAW")
	}))
	defer vidSrv.Close()

	subSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-MTV-Duration", "10.0")
		w.Header().Set("X-MTV-Clip-Count", "1")
		_, _ = io.WriteString(w, "MP4MTV")
	}))
	defer subSrv.Close()

	tm := tasks.NewManager(map[string]int{"music": 1, "voiceclone": 1, "video": 1})
	tm.BindConcurrencyGroup("npu67", 1, "video", "mtv")
	store, _ := gallery.NewStore(t.TempDir())
	vcClient := voiceclone.NewClient(vcSrv.URL, 5*time.Second)

	// 1. Standalone VoiceClone Studio (text mode + uploaded voice clip)
	vcProxy := NewVoiceCloneProxy(vcClient, 32<<20, 5*time.Second, tm, store)
	var b1 bytes.Buffer
	mw1 := multipart.NewWriter(&b1)
	_ = mw1.WriteField("source_mode", "text")
	_ = mw1.WriteField("text", "你好皮休科技")
	fp1, _ := mw1.CreateFormFile("voice_audio", "me.m4a")
	_, _ = fp1.Write([]byte("M4A"))
	_ = mw1.Close()
	r1 := httptest.NewRequest(http.MethodPost, "/api/voiceclone/tasks", &b1)
	r1.Header.Set("Content-Type", mw1.FormDataContentType())
	rec1 := httptest.NewRecorder()
	vcProxy.HandleSubmit(rec1, r1)
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("voiceclone submit failed: %d %s", rec1.Code, rec1.Body.String())
	}
	var j1 tasks.Task
	_ = json.Unmarshal(rec1.Body.Bytes(), &j1)
	if done := waitVC(t, tm, j1.ID); done.Status != tasks.StatusSucceeded {
		t.Fatalf("voiceclone task failed: %+v", done)
	}

	// 2. MusicProxy (Tabs 1-3) multipart upload of voice_audio inline
	musProxy := NewMusicProxy(yueSrv.URL, 32<<20, 5*time.Second, tm, store)
	musProxy.SetVoiceCloneClient(vcClient)
	var b2 bytes.Buffer
	mw2 := multipart.NewWriter(&b2)
	_ = mw2.WriteField("payload", `{"style":"pop","lyrics":"[chorus]\n你好","voice_name":"上传声纹"}`)
	fp2, _ := mw2.CreateFormFile("voice_audio", "me.wav")
	_, _ = fp2.Write([]byte("WAV"))
	_ = mw2.Close()
	r2 := httptest.NewRequest(http.MethodPost, "/api/music/tasks", &b2)
	r2.Header.Set("Content-Type", mw2.FormDataContentType())
	rec2 := httptest.NewRecorder()
	musProxy.HandleSubmit(rec2, r2)
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("music multipart submit failed: %d %s", rec2.Code, rec2.Body.String())
	}
	var j2 tasks.Task
	_ = json.Unmarshal(rec2.Body.Bytes(), &j2)
	if done := waitVC(t, tm, j2.ID); done.Status != tasks.StatusSucceeded {
		t.Fatalf("music task failed: %+v", done)
	}

	// 3. MTVProxy (Tab 4) with custom voice_id
	mtvProxy := NewMTVProxy(vidSrv.URL, "", "", "", 32<<20, 5*time.Second, tm, store)
	mtvProxy.SetSubtitleClient(subtitle.NewClient(subSrv.URL, 5*time.Second))
	mtvProxy.SetVoiceCloneClient(vcClient)
	var b3 bytes.Buffer
	mw3 := multipart.NewWriter(&b3)
	_ = mw3.WriteField("video_mode", "t2va")
	_ = mw3.WriteField("clip_count", "1")
	_ = mw3.WriteField("clip_duration", "10")
	_ = mw3.WriteField("scene_prompts", `["concert stage"]`)
	_ = mw3.WriteField("voice_id", "vc_uploaded")
	fp3, _ := mw3.CreateFormFile("audio", "song.flac")
	_, _ = fp3.Write([]byte("FLAC"))
	_ = mw3.Close()
	r3 := httptest.NewRequest(http.MethodPost, "/api/music/mtv/tasks", &b3)
	r3.Header.Set("Content-Type", mw3.FormDataContentType())
	rec3 := httptest.NewRecorder()
	mtvProxy.HandleSubmit(rec3, r3)
	if rec3.Code != http.StatusAccepted {
		t.Fatalf("mtv submit failed: %d %s", rec3.Code, rec3.Body.String())
	}
	var j3 tasks.Task
	_ = json.Unmarshal(rec3.Body.Bytes(), &j3)
	if done := waitVC(t, tm, j3.ID); done.Status != tasks.StatusSucceeded {
		t.Fatalf("mtv voiceclone task failed: %+v", done)
	}

	if sawLearn != 2 || sawTTS != 1 || sawConv != 2 {
		t.Fatalf("unexpected voiceclone call counts: learn=%d tts=%d conv=%d", sawLearn, sawTTS, sawConv)
	}
	if !strings.Contains(j3.Kind, "mtv") {
		t.Fatalf("unexpected kind %s", j3.Kind)
	}
	if estimateTextCloneETA("你好世界", 12) < 12 || estimateAudioCloneETA(480000, true, 16) <= estimateAudioCloneETA(480000, false, 16) {
		t.Fatal("unexpected ETA estimator ordering")
	}
}

func waitVC(t *testing.T, tm *tasks.Manager, id string) *tasks.Task {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if tk, ok := tm.Get(id); ok && (tk.Status == tasks.StatusSucceeded || tk.Status == tasks.StatusFailed || tk.Status == tasks.StatusCanceled) {
			return tk
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("task %s timeout", id)
	return nil
}
