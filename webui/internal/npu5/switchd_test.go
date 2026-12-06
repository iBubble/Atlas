package npu5

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type stubBusy struct{ busy bool }

func (s *stubBusy) HasActiveKinds(_ ...string) bool { return s.busy }

func TestControllerStatusSwitchAndGuards(t *testing.T) {
	tokPath := filepath.Join(t.TempDir(), "switch_token")
	const secretTok = "test-switch-token-abcdef123456"
	if err := os.WriteFile(tokPath, []byte(secretTok+"\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}

	var gotMode string
	mockSwitchd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Switch-Token") != secretTok {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/status" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"active_mode":   "dual-resident",
				"switching":     false,
				"target_mode":   "",
				"stage":         "idle",
				"weights_ready": map[string]bool{"z_image": true, "qwen_edit": false, "h3_image": true},
			})
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/telemetry" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"available":    true,
				"collected_at": "2026-12-06T07:00:00Z",
				"age_seconds":  1.2,
				"npu5_mode":    "dual-resident",
				"npus": []map[string]any{
					{"id": 4, "name": "910B4-1", "health": "OK", "power_w": 95.6, "temp_c": 39.0, "bus_id": "0000:01:00.0", "aicore_pct": 0.0, "hbm_used_mb": 58057, "hbm_total_mb": 65536, "process_count": 1},
					{"id": 6, "name": "910B4-1", "health": "OK", "power_w": 353.1, "temp_c": 68.0, "bus_id": "0000:41:00.0", "aicore_pct": 99.0, "hbm_used_mb": 24270, "hbm_total_mb": 65536, "process_count": 1},
				},
				"cpu":    map[string]any{"cores": 192, "used_pct": 12.5, "load1": 4.2},
				"memory": map[string]any{"total_gb": 1006.3, "used_gb": 850.0, "avail_gb": 156.3, "used_pct": 84.5},
			})
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/switch" {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotMode = body["mode"]
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"accepted": true, "target_mode": gotMode})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockSwitchd.Close()

	busy := &stubBusy{}
	ctrl := NewController(mockSwitchd.URL, tokPath, busy)

	// 1. GET /api/npu5/status succeeds with token
	recSt := httptest.NewRecorder()
	ctrl.HandleStatus(recSt, httptest.NewRequest(http.MethodGet, "/api/npu5/status", nil))
	if recSt.Code != http.StatusOK {
		t.Fatalf("status code=%d body=%s", recSt.Code, recSt.Body.String())
	}
	var st Status
	if err := json.Unmarshal(recSt.Body.Bytes(), &st); err != nil || !st.Available || st.ActiveMode != ModeDualResident || !st.WeightsReady.ZImage || st.WeightsReady.QwenEdit {
		t.Fatalf("unexpected status: %+v err=%v", st, err)
	}

	// 2. Disallowed mode rejected with 400
	recBad := httptest.NewRecorder()
	ctrl.HandleSwitch(recBad, httptest.NewRequest(http.MethodPost, "/api/npu5/switch", bytes.NewBufferString(`{"mode":"rm -rf /"}`)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid mode, got %d", recBad.Code)
	}

	// 3. Active NPU 5 task blocks switch with 409 Conflict
	busy.busy = true
	recBusy := httptest.NewRecorder()
	ctrl.HandleSwitch(recBusy, httptest.NewRequest(http.MethodPost, "/api/npu5/switch", bytes.NewBufferString(`{"mode":"h3-image-4k"}`)))
	if recBusy.Code != http.StatusConflict || !strings.Contains(recBusy.Body.String(), "NPU 5") {
		t.Fatalf("expected 409 when busy, got %d body=%s", recBusy.Code, recBusy.Body.String())
	}

	// 4. Idle switch forwards to switchd and returns 202
	busy.busy = false
	recOK := httptest.NewRecorder()
	ctrl.HandleSwitch(recOK, httptest.NewRequest(http.MethodPost, "/api/npu5/switch", bytes.NewBufferString(`{"mode":"h3-image-4k"}`)))
	if recOK.Code != http.StatusAccepted || gotMode != ModeH3Image4K {
		t.Fatalf("expected 202 h3-image-4k, got %d mode=%q body=%s", recOK.Code, gotMode, recOK.Body.String())
	}

	// 5. Offline switchd degrades gracefully on GET /status
	offlineCtrl := NewController("http://127.0.0.1:1", tokPath, nil)
	recOff := httptest.NewRecorder()
	offlineCtrl.HandleStatus(recOff, httptest.NewRequest(http.MethodGet, "/api/npu5/status", nil))
	if recOff.Code != http.StatusOK {
		t.Fatalf("expected graceful 200 when switchd offline, got %d", recOff.Code)
	}
	var offSt Status
	_ = json.Unmarshal(recOff.Body.Bytes(), &offSt)
	if offSt.Available {
		t.Fatalf("expected Available=false when switchd offline: %+v", offSt)
	}

	// 6. GetTelemetry succeeds with token and degrades gracefully when offline
	tel := ctrl.GetTelemetry(context.Background())
	if !tel.Available || tel.NPU5Mode != ModeDualResident || len(tel.NPUs) != 2 || tel.NPUs[1].PowerW == nil || *tel.NPUs[1].PowerW != 353.1 || tel.CPU.Cores != 192 {
		t.Fatalf("unexpected telemetry: %+v", tel)
	}
	offTel := offlineCtrl.GetTelemetry(context.Background())
	if offTel.Available || offTel.Error == "" {
		t.Fatalf("expected offline telemetry degradation, got %+v", offTel)
	}
}
