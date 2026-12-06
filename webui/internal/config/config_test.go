package config

import (
	"testing"
	"time"
)

func TestLoadDefaultsAndOverrides(t *testing.T) {
	t.Setenv("WEBUI_ACCESS_KEY", "unit-test-access-key-2026")
	t.Setenv("WEBUI_LOGS_DIR", "")
	t.Setenv("SRVOR_LORAS_DIR", "")
	t.Setenv("SRVOR_LLM_URL", "")
	t.Setenv("SRVOR_Z_IMAGE_URL", "")
	t.Setenv("SRVOR_QWEN_EDIT_URL", "")
	t.Setenv("SRVOR_IMAGE_URL", "")
	t.Setenv("SRVOR_VIDEO_URL", "")
	t.Setenv("SRVOR_MUSIC_URL", "")
	t.Setenv("WEBUI_MUSIC_TIMEOUT_S", "")
	t.Setenv("SRVOR_SWITCHD_URL", "")
	t.Setenv("SRVOR_SWITCH_TOKEN_PATH", "")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load default: %v", err)
	}
	if cfg.LogsDir != "/app/logs" {
		t.Fatalf("LogsDir=%q want /app/logs", cfg.LogsDir)
	}
	if cfg.LorasDir != "/mnt/data/srvor/weights/loras" {
		t.Fatalf("LorasDir=%q want /mnt/data/srvor/weights/loras", cfg.LorasDir)
	}
	if cfg.ZImageBaseURL != "http://127.0.0.1:29103" {
		t.Fatalf("ZImageBaseURL=%q want :29103", cfg.ZImageBaseURL)
	}
	if cfg.QwenEditBaseURL != "http://127.0.0.1:29105" {
		t.Fatalf("QwenEditBaseURL=%q want :29105", cfg.QwenEditBaseURL)
	}
	if cfg.ImageBaseURL != "http://127.0.0.1:29106" {
		t.Fatalf("ImageBaseURL=%q want :29106", cfg.ImageBaseURL)
	}
	if cfg.MusicBaseURL != "http://127.0.0.1:29109" {
		t.Fatalf("MusicBaseURL=%q want :29109", cfg.MusicBaseURL)
	}
	if cfg.MusicTaskTimeout != 0 || cfg.VideoTaskTimeout != 0 || cfg.ImageTaskTimeout != 0 || cfg.SubtitleTimeout != 0 {
		t.Fatalf("expected default async timeouts=0 (unlimited), got music=%v video=%v image=%v sub=%v",
			cfg.MusicTaskTimeout, cfg.VideoTaskTimeout, cfg.ImageTaskTimeout, cfg.SubtitleTimeout)
	}
	if cfg.SwitchdBaseURL != "http://127.0.0.1:29195" {
		t.Fatalf("SwitchdBaseURL=%q want :29195", cfg.SwitchdBaseURL)
	}
	if cfg.SwitchTokenPath != "/app/data/switch_token" {
		t.Fatalf("SwitchTokenPath=%q want /app/data/switch_token", cfg.SwitchTokenPath)
	}
	if cfg.MaxUploadBytes != 200<<20 {
		t.Fatalf("MaxUploadBytes=%d want %d", cfg.MaxUploadBytes, 200<<20)
	}

	t.Setenv("WEBUI_LOGS_DIR", "/tmp/custom-srvor-logs/")
	t.Setenv("SRVOR_LORAS_DIR", "/tmp/custom-loras/")
	t.Setenv("SRVOR_Z_IMAGE_URL", "http://10.0.0.2:39103/")
	t.Setenv("SRVOR_IMAGE_URL", "http://10.0.0.2:39106/")
	t.Setenv("SRVOR_MUSIC_URL", "http://10.0.0.2:39108/")
	t.Setenv("WEBUI_MUSIC_TIMEOUT_S", "900")
	cfg2, err := Load("")
	if err != nil {
		t.Fatalf("Load override: %v", err)
	}
	if cfg2.LogsDir != "/tmp/custom-srvor-logs" || cfg2.LorasDir != "/tmp/custom-loras" || cfg2.ZImageBaseURL != "http://10.0.0.2:39103" || cfg2.ImageBaseURL != "http://10.0.0.2:39106" || cfg2.MusicBaseURL != "http://10.0.0.2:39108" || cfg2.MusicTaskTimeout != 900*time.Second {
		t.Fatalf("unexpected override config: %+v", cfg2)
	}
}
