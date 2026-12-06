package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime settings for the SRVOR WebUI server.
type Config struct {
	ListenAddr        string
	AccessKey         string
	SessionSecret     string
	CookieSecure      bool
	LLMBaseURL        string
	ZImageBaseURL     string
	QwenEditBaseURL   string
	VideoBaseURL      string
	ImageBaseURL      string
	MusicBaseURL      string
	VoiceCloneBaseURL string
	SubtitleBaseURL   string
	SwitchdBaseURL    string
	SwitchTokenPath   string
	OutputsDir        string
	DataDir           string
	LogsDir           string
	LorasDir          string
	TurboFL2VPath     string
	TurboRef2VPath    string
	StatusTimeout     time.Duration
	VideoTaskTimeout  time.Duration
	ImageTaskTimeout  time.Duration
	MusicTaskTimeout  time.Duration
	SubtitleTimeout   time.Duration
	MaxUploadBytes    int64
}

// Load reads environment variables (with optional .env file fallback) and validates required values.
func Load(envFile string) (*Config, error) {
	if envFile != "" {
		if err := loadEnvFile(envFile); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("load env file: %w", err)
		}
	}

	accessKey := strings.TrimSpace(os.Getenv("WEBUI_ACCESS_KEY"))
	if len(accessKey) < 8 {
		return nil, fmt.Errorf("WEBUI_ACCESS_KEY must be set and at least 8 characters")
	}

	sessionSecret := strings.TrimSpace(os.Getenv("WEBUI_SESSION_SECRET"))
	if sessionSecret == "" {
		sessionSecret = accessKey + ":srvor-webui-session-v1"
	}

	dataDir := filepath.Clean(envOrDefault("WEBUI_DATA_DIR", "/app/data"))
	cfg := &Config{
		ListenAddr:        envOrDefault("WEBUI_LISTEN_ADDR", "0.0.0.0:29104"),
		AccessKey:         accessKey,
		SessionSecret:     sessionSecret,
		CookieSecure:      envBool("WEBUI_COOKIE_SECURE", false),
		LLMBaseURL:        strings.TrimRight(envOrDefault("SRVOR_LLM_URL", "http://127.0.0.1:29101"), "/"),
		ZImageBaseURL:     strings.TrimRight(envOrDefault("SRVOR_Z_IMAGE_URL", "http://127.0.0.1:29103"), "/"),
		QwenEditBaseURL:   strings.TrimRight(envOrDefault("SRVOR_QWEN_EDIT_URL", "http://127.0.0.1:29105"), "/"),
		VideoBaseURL:      strings.TrimRight(envOrDefault("SRVOR_VIDEO_URL", "http://127.0.0.1:29102"), "/"),
		ImageBaseURL:      strings.TrimRight(envOrDefault("SRVOR_IMAGE_URL", "http://127.0.0.1:29106"), "/"),
		MusicBaseURL:      strings.TrimRight(envOrDefault("SRVOR_MUSIC_URL", "http://127.0.0.1:29109"), "/"),
		VoiceCloneBaseURL: strings.TrimRight(envOrDefault("SRVOR_VOICECLONE_URL", "http://127.0.0.1:29110"), "/"),
		SubtitleBaseURL:   strings.TrimRight(envOrDefault("SRVOR_SUBTITLE_URL", "http://127.0.0.1:29196"), "/"),
		SwitchdBaseURL:    strings.TrimRight(envOrDefault("SRVOR_SWITCHD_URL", "http://127.0.0.1:29195"), "/"),
		SwitchTokenPath:   filepath.Clean(envOrDefault("SRVOR_SWITCH_TOKEN_PATH", filepath.Join(dataDir, "switch_token"))),
		OutputsDir:        filepath.Clean(envOrDefault("WEBUI_OUTPUTS_DIR", "/app/outputs")),
		DataDir:           dataDir,
		LogsDir:           filepath.Clean(envOrDefault("WEBUI_LOGS_DIR", "/app/logs")),
		LorasDir:          filepath.Clean(envOrDefault("SRVOR_LORAS_DIR", "/mnt/data/srvor/weights/loras")),
		TurboFL2VPath:     envOrDefault("SRVOR_TURBO_FL2V_PATH", "/mnt/data/srvor/weights/Minimax-h3-Turbo/minimax_h3_fl2v_turbo_4step_v1.0_768p_bf16.safetensors"),
		TurboRef2VPath:    envOrDefault("SRVOR_TURBO_REF2V_PATH", "/mnt/data/srvor/weights/Minimax-h3-Turbo/minimax_h3_ref2v_turbo_8step_v1.0_768p_bf16.safetensors"),
		StatusTimeout:     time.Duration(envInt("WEBUI_STATUS_TIMEOUT_MS", 2000)) * time.Millisecond,
		VideoTaskTimeout:  time.Duration(envNonNegInt("WEBUI_VIDEO_TIMEOUT_S", 0)) * time.Second,
		ImageTaskTimeout:  time.Duration(envNonNegInt("WEBUI_IMAGE_TIMEOUT_S", 0)) * time.Second,
		MusicTaskTimeout:  time.Duration(envNonNegInt("WEBUI_MUSIC_TIMEOUT_S", 0)) * time.Second,
		SubtitleTimeout:   time.Duration(envNonNegInt("WEBUI_SUBTITLE_TIMEOUT_S", 0)) * time.Second,
		MaxUploadBytes:    int64(envInt("WEBUI_MAX_UPLOAD_MB", 200)) << 20,
	}
	return cfg, nil
}

func loadEnvFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if k != "" && os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
	return sc.Err()
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// envNonNegInt parses an integer environment variable allowing 0 (used to disable task timeouts).
func envNonNegInt(key string, def int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return def
	}
	return n
}

func envBool(key string, def bool) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}
