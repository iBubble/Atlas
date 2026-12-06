package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/keys"
)

func TestMusicGatewayRoutesAndHotKeyRotation(t *testing.T) {
	var seen []string
	var seenBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		raw, _ := io.ReadAll(r.Body)
		seenBody = string(raw)
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"YuE2-3B"},{"id":"SheetSage2"}]}`))
		case "/v1/plan":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"plan_1","abc":"X:1\nK:C\nCDEF|"}`))
		case "/v1/transcribe":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"tr_1","model":"SheetSage2","abc":"X:1\nK:C\nC|"}`))
		case "/v1/generations":
			w.Header().Set("Content-Type", "audio/flac")
			w.Header().Set("X-YuE2-Duration", "18.5")
			_, _ = w.Write([]byte("fLaC-BINARY-STREAM"))
		case "/v1/audio/speech":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("ID3-MP3-STREAM"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	store, err := keys.NewStore(t.TempDir(), "WebUIPass2026!")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	gw, err := NewModelGateway(ModelRouteConfig{
		Target:       keys.TargetMusic,
		DisplayName:  "YuE2-3B",
		Prefix:       "/v1/music",
		UpstreamBase: upstream.URL,
		RespTimeout:  10 * time.Second,
		MaxBodyBytes: 8 << 20,
	}, store)
	if err != nil {
		t.Fatalf("NewModelGateway: %v", err)
	}

	// Unauthenticated -> 401
	rec401 := httptest.NewRecorder()
	gw.ServeHTTP(rec401, httptest.NewRequest(http.MethodGet, "/v1/music/models", nil))
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without music key, got %d", rec401.Code)
	}

	musicKey := store.Get(keys.TargetMusic)
	for _, tc := range []struct {
		method string
		path   string
		body   string
		want   string
	}{
		{http.MethodGet, "/v1/music/models", "", "YuE2-3B"},
		{http.MethodPost, "/v1/music/plan", `{"style":"pop"}`, "CDEF"},
		{http.MethodPost, "/v1/music/transcribe", "multipart", "SheetSage2"},
		{http.MethodPost, "/v1/music/generations", `{"style":"pop","response_format":"flac"}`, "fLaC-BINARY-STREAM"},
		{http.MethodPost, "/v1/music/audio/speech", `{"input":"hello","instructions":"pop"}`, "ID3-MP3-STREAM"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		req.Header.Set("Authorization", "Bearer "+musicKey)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("%s %s failed: code=%d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	wantSeen := []string{
		"GET /v1/models",
		"POST /v1/plan",
		"POST /v1/transcribe",
		"POST /v1/generations",
		"POST /v1/audio/speech",
	}
	if len(seen) != len(wantSeen) {
		t.Fatalf("upstream paths mismatch: got=%v want=%v", seen, wantSeen)
	}
	for i := range wantSeen {
		if seen[i] != wantSeen[i] {
			t.Fatalf("seen[%d]=%q want %q", i, seen[i], wantSeen[i])
		}
	}
	if !strings.Contains(seenBody, "hello") {
		t.Fatalf("unexpected last body: %s", seenBody)
	}

	// Hot rotate music key
	newKey, err := store.Set(keys.TargetMusic, "sk-rotated-music-2026")
	if err != nil {
		t.Fatalf("Set music key: %v", err)
	}
	recOld := httptest.NewRecorder()
	reqOld := httptest.NewRequest(http.MethodGet, "/v1/music/models", nil)
	reqOld.Header.Set("X-API-Key", musicKey)
	gw.ServeHTTP(recOld, reqOld)
	if recOld.Code != http.StatusUnauthorized {
		t.Fatalf("expected old music key 401, got %d", recOld.Code)
	}
	var errJSON map[string]map[string]any
	if err := json.Unmarshal(recOld.Body.Bytes(), &errJSON); err != nil || errJSON["error"]["code"] != "invalid_api_key" {
		t.Fatalf("unexpected 401 payload: %s", recOld.Body.String())
	}

	recNew := httptest.NewRecorder()
	reqNew := httptest.NewRequest(http.MethodGet, "/v1/music/models", nil)
	reqNew.Header.Set("X-API-Key", newKey)
	gw.ServeHTTP(recNew, reqNew)
	if recNew.Code != http.StatusOK {
		t.Fatalf("expected new music key 200, got %d", recNew.Code)
	}
}
