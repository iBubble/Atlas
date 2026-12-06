package loras

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func createValidPEFTDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "adapter_config.json"), []byte(`{"r":16}`), 0o644); err != nil {
		t.Fatalf("write adapter_config.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "adapter_model.safetensors"), []byte("SAFETENSORS"), 0o644); err != nil {
		t.Fatalf("write adapter_model.safetensors: %v", err)
	}
}

func TestRegistryMissingCatalogAndBuiltins(t *testing.T) {
	tmp := t.TempDir()
	fl2v := filepath.Join(tmp, "fl2v_turbo.safetensors")
	ref2v := filepath.Join(tmp, "ref2v_turbo.safetensors")
	if err := os.WriteFile(fl2v, []byte("FL2V"), 0o644); err != nil {
		t.Fatalf("write fl2v: %v", err)
	}
	if err := os.WriteFile(ref2v, []byte("REF2V"), 0o644); err != nil {
		t.Fatalf("write ref2v: %v", err)
	}

	// catalog.json 不存在时优雅返回空，仅保留存在的内置 Turbo
	reg := NewRegistry(filepath.Join(tmp, "nonexistent"), fl2v, ref2v)
	byTarget, _ := reg.ListAll()
	if len(byTarget["t2i"]) != 0 || len(byTarget["i2i"]) != 0 || len(byTarget["image"]) != 0 {
		t.Fatalf("expected empty non-video targets, got %#v", byTarget)
	}
	if len(byTarget["video"]) != 2 {
		t.Fatalf("expected 2 builtin turbo loras, got %d", len(byTarget["video"]))
	}
	t4, ok := reg.Resolve("video", "turbo4")
	if !ok || t4.RecommendedSteps != 5 || t4.Kind != "turbo" || len(t4.Tasks) != 1 || t4.Tasks[0] != "fl2va" {
		t.Fatalf("unexpected turbo4 spec: ok=%v spec=%+v", ok, t4)
	}
	t8, ok := reg.Resolve("video", "turbo8")
	if !ok || t8.RecommendedSteps != 9 || t8.Kind != "turbo" || len(t8.Tasks) != 1 || t8.Tasks[0] != "ref2va" {
		t.Fatalf("unexpected turbo8 spec: ok=%v spec=%+v", ok, t8)
	}
}

func TestRegistryCatalogValidationAndHandleList(t *testing.T) {
	tmp := t.TempDir()
	peftT2I := filepath.Join(tmp, "z-image", "zit-detail-slider")
	createValidPEFTDir(t, peftT2I)

	// 缺少 safetensors 的损坏 PEFT 目录，不应返回
	badPEFT := filepath.Join(tmp, "z-image", "zit-broken")
	if err := os.MkdirAll(badPEFT, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(badPEFT, "adapter_config.json"), []byte(`{"r":8}`), 0o644)

	// 单文件 LoRA（kind != "peft"）与 disabled 条目
	singleFile := filepath.Join(tmp, "single.safetensors")
	_ = os.WriteFile(singleFile, []byte("WEIGHTS"), 0o644)
	disabledPEFT := filepath.Join(tmp, "i2i", "qwen-disabled")
	createValidPEFTDir(t, disabledPEFT)

	cat := catalogFile{
		Version:   1,
		UpdatedAt: "2026-12-06T12:00:00Z",
		Loras: []LoraSpec{
			{
				ID: "zit-detail-slider", Target: "t2i", Name: "Detail Slider",
				Effect: "精细增减画面纹理与清晰度", Kind: "peft",
				HostPath: peftT2I, LocalPath: "/root/.cache/qwen-edit/loras/z-image/zit-detail-slider",
				RecommendedScale: 0.8, MinScale: -2.0, MaxScale: 2.0,
				TriggerWords: []string{"detail"}, RecommendedSteps: 9, Enabled: true, Verified: true,
			},
			{
				ID: "zit-broken", Target: "t2i", Name: "Broken", Kind: "peft",
				HostPath: badPEFT, Enabled: true,
			},
			{
				ID: "qwen-disabled", Target: "i2i", Name: "Disabled", Kind: "peft",
				HostPath: disabledPEFT, Enabled: false,
			},
			{
				ID: "h3img-single", Target: "image", Name: "Single Weight", Kind: "safetensors",
				HostPath: singleFile, RecommendedScale: 1.0, Enabled: true,
			},
		},
	}
	rawCat, _ := json.Marshal(cat)
	if err := os.WriteFile(filepath.Join(tmp, "catalog.json"), rawCat, 0o644); err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry(tmp, "", "")
	t2iList, updatedAt := reg.List("t2i")
	if updatedAt != "2026-12-06T12:00:00Z" || len(t2iList) != 1 || t2iList[0].ID != "zit-detail-slider" {
		t.Fatalf("unexpected t2i list: updated=%q list=%+v", updatedAt, t2iList)
	}
	if gotPath := EffectiveLocalPath(t2iList[0]); gotPath != "/root/.cache/qwen-edit/loras/z-image/zit-detail-slider" {
		t.Fatalf("unexpected EffectiveLocalPath: %q", gotPath)
	}

	imgSpec, ok := reg.Resolve("image", "Single Weight")
	if !ok || imgSpec.ID != "h3img-single" || EffectiveLocalPath(imgSpec) != singleFile {
		t.Fatalf("expected resolve by name fallback to host_path: ok=%v spec=%+v", ok, imgSpec)
	}
	if _, ok := reg.Resolve("i2i", "qwen-disabled"); ok {
		t.Fatal("disabled lora must not resolve")
	}

	// 测试 HandleList 全量、过滤与错误处理
	reqAll := httptest.NewRequest(http.MethodGet, "/api/loras", nil)
	recAll := httptest.NewRecorder()
	reg.HandleList(recAll, reqAll)
	if recAll.Code != http.StatusOK || !strings.Contains(recAll.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("HandleList failed: code=%d cc=%q", recAll.Code, recAll.Header().Get("Cache-Control"))
	}
	var resp struct {
		UpdatedAt string                `json:"updated_at"`
		Loras     []LoraSpec            `json:"loras"`
		ByTarget  map[string][]LoraSpec `json:"by_target"`
	}
	if err := json.Unmarshal(recAll.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode HandleList response: %v", err)
	}
	if resp.UpdatedAt != "2026-12-06T12:00:00Z" || len(resp.Loras) != 2 || len(resp.ByTarget["t2i"]) != 1 || len(resp.ByTarget["image"]) != 1 {
		t.Fatalf("unexpected HandleList payload: %+v", resp)
	}

	reqT2I := httptest.NewRequest(http.MethodGet, "/api/loras?target=t2i", nil)
	recT2I := httptest.NewRecorder()
	reg.HandleList(recT2I, reqT2I)
	if recT2I.Code != http.StatusOK || !strings.Contains(recT2I.Body.String(), "zit-detail-slider") {
		t.Fatalf("HandleList?target=t2i failed: %d %s", recT2I.Code, recT2I.Body.String())
	}

	recBad := httptest.NewRecorder()
	reg.HandleList(recBad, httptest.NewRequest(http.MethodGet, "/api/loras?target=invalid", nil))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid target, got %d", recBad.Code)
	}

	rec405 := httptest.NewRecorder()
	reg.HandleList(rec405, httptest.NewRequest(http.MethodPost, "/api/loras", nil))
	if rec405.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST, got %d", rec405.Code)
	}
}
