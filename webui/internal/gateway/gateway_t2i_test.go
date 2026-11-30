package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"srvor-webui/internal/keys"
)

func TestT2IGatewayDefaultStepsAndGuidanceInjection(t *testing.T) {
	var seen map[string]any
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = nil
		_ = json.NewDecoder(r.Body).Decode(&seen)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"UE5H"}]}`))
	}))
	defer up.Close()

	store, err := keys.NewStore(t.TempDir(), "WebUIPass2026!")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	gw, err := NewModelGateway(ModelRouteConfig{
		Target:       keys.TargetT2I,
		DisplayName:  "Z-Image-Turbo",
		Prefix:       "/v1/t2i",
		UpstreamBase: up.URL,
		RespTimeout:  10 * time.Second,
		MaxBodyBytes: 8 << 20,
	}, store)
	if err != nil {
		t.Fatalf("NewModelGateway: %v", err)
	}
	apiKey := store.Get(keys.TargetT2I)

	// Missing steps & guidance_scale -> auto inject 9 and 0.0
	req1 := httptest.NewRequest(http.MethodPost, "/v1/t2i/images/generations", strings.NewReader(`{"prompt":"西湖残雪","size":"1024x1024"}`))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Authorization", "Bearer "+apiKey)
	rec1 := httptest.NewRecorder()
	gw.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	if seen["num_inference_steps"] != float64(9) || seen["guidance_scale"] != float64(0) {
		t.Fatalf("expected injected steps=9 guidance=0.0, got %#v", seen)
	}

	// Explicit steps & guidance_scale -> preserved untouched
	req2 := httptest.NewRequest(http.MethodPost, "/v1/t2i/images/generations", strings.NewReader(`{"prompt":"西湖残雪","num_inference_steps":12,"guidance_scale":1.5}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-API-Key", apiKey)
	rec2 := httptest.NewRecorder()
	gw.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || seen["num_inference_steps"] != float64(12) || seen["guidance_scale"] != float64(1.5) {
		t.Fatalf("expected explicit params preserved, code=%d seen=%#v", rec2.Code, seen)
	}
}
