package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultsAndEnvOverride(t *testing.T) {
	t.Setenv("STUDIO_LISTEN_ADDR", "")
	t.Setenv("STUDIO_USERNAME", "")
	t.Setenv("STUDIO_PASSWORD", "")

	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("STUDIO_LISTEN_ADDR=0.0.0.0:29199\n# comment\nSTUDIO_PASSWORD=custompass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUDIO_USERNAME", "teacher")

	cfg, err := Load(envPath)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.ListenAddr != "0.0.0.0:29199" {
		t.Fatalf("期望监听地址 0.0.0.0:29199, 实际 %s", cfg.ListenAddr)
	}
	if cfg.Username != "teacher" || cfg.Password != "custompass" {
		t.Fatalf("环境变量覆盖异常: user=%s pass=%s", cfg.Username, cfg.Password)
	}
	if cfg.LLMBaseURL != "http://127.0.0.1:29101" || cfg.VideoBaseURL != "http://127.0.0.1:29102" {
		t.Fatalf("默认模型地址不匹配: llm=%s video=%s", cfg.LLMBaseURL, cfg.VideoBaseURL)
	}
	if cfg.PdftoppmBin != "/usr/bin/pdftoppm" || cfg.FFmpegBin != "/usr/bin/ffmpeg" {
		t.Fatalf("默认工具路径不匹配: %s %s", cfg.PdftoppmBin, cfg.FFmpegBin)
	}
}
