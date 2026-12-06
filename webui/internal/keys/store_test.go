package keys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreLifecycleAndAtomicPersistence(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, "InitialWebUIPass!2026")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	snap := st.Snapshot()
	if !strings.HasPrefix(snap.LLM, "sk-srvor-llm-") || len(snap.LLM) != len("sk-srvor-llm-")+24 {
		t.Fatalf("unexpected llm initial key: %q", snap.LLM)
	}
	if !strings.HasPrefix(snap.T2I, "sk-srvor-t2i-") || len(snap.T2I) != len("sk-srvor-t2i-")+24 {
		t.Fatalf("unexpected t2i initial key: %q", snap.T2I)
	}
	if !strings.HasPrefix(snap.I2I, "sk-srvor-i2i-") || len(snap.I2I) != len("sk-srvor-i2i-")+24 {
		t.Fatalf("unexpected i2i initial key: %q", snap.I2I)
	}
	if !strings.HasPrefix(snap.Image, "sk-srvor-img-") || len(snap.Image) != len("sk-srvor-img-")+24 {
		t.Fatalf("unexpected image initial key: %q", snap.Image)
	}
	if !strings.HasPrefix(snap.Video, "sk-srvor-vid-") || len(snap.Video) != len("sk-srvor-vid-")+24 {
		t.Fatalf("unexpected video initial key: %q", snap.Video)
	}
	if !strings.HasPrefix(snap.Music, "sk-srvor-mus-") || len(snap.Music) != len("sk-srvor-mus-")+24 {
		t.Fatalf("unexpected music initial key: %q", snap.Music)
	}
	if snap.WebUI != "InitialWebUIPass!2026" {
		t.Fatalf("expected webui fallback key, got %q", snap.WebUI)
	}

	info, err := os.Stat(filepath.Join(dir, "api_keys.json"))
	if err != nil {
		t.Fatalf("stat api_keys.json: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("expected file mode 0600, got %04o", mode)
	}

	if !st.Verify(TargetLLM, snap.LLM) || st.Verify(TargetLLM, "wrong-key") {
		t.Fatal("Verify failed for initial llm key")
	}

	// Custom update + old key immediately invalid
	oldLLM := snap.LLM
	updated, err := st.Set(TargetLLM, "  sk-custom-llm-key-2026  ")
	if err != nil {
		t.Fatalf("Set valid key: %v", err)
	}
	if updated != "sk-custom-llm-key-2026" {
		t.Fatalf("expected trimmed key, got %q", updated)
	}
	if st.Verify(TargetLLM, oldLLM) {
		t.Fatal("old llm key should be rejected immediately")
	}
	if !st.Verify(TargetLLM, updated) {
		t.Fatal("new llm key should be accepted immediately")
	}

	// Reject invalid keys and targets
	for _, bad := range []string{"short", "has space inside", "has\nnewline", "中文密钥不可用123", strings.Repeat("a", 129)} {
		if _, err := st.Set(TargetLLM, bad); err == nil {
			t.Fatalf("expected validation error for %q", bad)
		}
	}
	if _, err := st.Set("unknown", "ValidKey12345"); err == nil {
		t.Fatal("expected invalid target error")
	}

	// Regenerate image & music, set webui
	newImg, err := st.Regenerate(TargetImage)
	if err != nil || !strings.HasPrefix(newImg, "sk-srvor-img-") || newImg == snap.Image {
		t.Fatalf("unexpected regenerated image key: %q err=%v", newImg, err)
	}
	newMus, err := st.Regenerate(TargetMusic)
	if err != nil || !strings.HasPrefix(newMus, "sk-srvor-mus-") || newMus == snap.Music {
		t.Fatalf("unexpected regenerated music key: %q err=%v", newMus, err)
	}
	if _, err := st.Set(TargetWebUI, "RotatedWebUIKey#99"); err != nil {
		t.Fatalf("Set webui key: %v", err)
	}

	// Reload from disk verifies persistence
	st2, err := NewStore(dir, "InitialWebUIPass!2026")
	if err != nil {
		t.Fatalf("reload NewStore: %v", err)
	}
	if st2.Get(TargetLLM) != updated || st2.Get(TargetImage) != newImg || st2.Get(TargetMusic) != newMus || st2.Get(TargetWebUI) != "RotatedWebUIKey#99" {
		t.Fatalf("reloaded keys mismatch: %+v", st2.Snapshot())
	}
}

func TestBackwardCompatLegacyAPIKeysJSON(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"llm":"sk-legacy-llm-0001","image":"sk-legacy-img-0002","video":"sk-legacy-vid-0003","webui":"legacy-ui-pass-0004","updated_at":"2026-11-28T20:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "api_keys.json"), []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy json: %v", err)
	}
	st, err := NewStore(dir, "fallback-should-not-override")
	if err != nil {
		t.Fatalf("NewStore legacy: %v", err)
	}
	snap := st.Snapshot()
	if snap.LLM != "sk-legacy-llm-0001" || snap.Image != "sk-legacy-img-0002" || snap.Video != "sk-legacy-vid-0003" || snap.WebUI != "legacy-ui-pass-0004" {
		t.Fatalf("legacy keys must be preserved untouched: %+v", snap)
	}
	if !strings.HasPrefix(snap.T2I, "sk-srvor-t2i-") || !strings.HasPrefix(snap.I2I, "sk-srvor-i2i-") || !strings.HasPrefix(snap.Music, "sk-srvor-mus-") {
		t.Fatalf("expected auto-backfilled t2i, i2i & music keys: %+v", snap)
	}
}
