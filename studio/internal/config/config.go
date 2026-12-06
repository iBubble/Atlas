package config

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config 保存学生设计作业 AI 视频工坊（srvor-studio）的运行时配置参数。
type Config struct {
	ListenAddr      string
	Username        string
	Password        string
	SessionSecret   string
	CookieSecure    bool
	DataDir         string
	LogsDir         string
	PdftoppmBin     string
	PdftotextBin    string
	FFmpegBin       string
	FFprobeBin      string
	FontDir         string
	LLMBaseURL      string
	ZImageBaseURL   string
	QwenEditBaseURL string
	VideoBaseURL    string
	TurboFL2VPath   string
	LLMTimeout      time.Duration
	ImageTimeout    time.Duration
	VideoTimeout    time.Duration
	ExportTimeout   time.Duration
	MaxUploadBytes  int64
}

// Load 从指定 .env 文件（若存在）及环境变量加载配置，环境变量优先级高于 .env。
func Load(envFile string) (*Config, error) {
	if envFile != "" {
		if err := loadEnvFile(envFile); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	username := envOrDefault("STUDIO_USERNAME", "admin")
	password := envOrDefault("STUDIO_PASSWORD", "admin1q2w3e")
	secret := strings.TrimSpace(os.Getenv("STUDIO_SESSION_SECRET"))
	if secret == "" {
		secret = password + ":srvor-studio-session-v1"
	}

	return &Config{
		ListenAddr:      envOrDefault("STUDIO_LISTEN_ADDR", "127.0.0.1:29107"),
		Username:        username,
		Password:        password,
		SessionSecret:   secret,
		CookieSecure:    envBool("STUDIO_COOKIE_SECURE", false),
		DataDir:         filepath.Clean(envOrDefault("STUDIO_DATA_DIR", "/mnt/data/srvor/studio/data")),
		LogsDir:         filepath.Clean(envOrDefault("STUDIO_LOGS_DIR", "/mnt/data/srvor/logs")),
		PdftoppmBin:     envOrDefault("STUDIO_PDFTOPPM_BIN", "/usr/bin/pdftoppm"),
		PdftotextBin:    envOrDefault("STUDIO_PDFTOTEXT_BIN", "/usr/bin/pdftotext"),
		FFmpegBin:       envOrDefault("STUDIO_FFMPEG_BIN", "/usr/bin/ffmpeg"),
		FFprobeBin:      envOrDefault("STUDIO_FFPROBE_BIN", "/usr/bin/ffprobe"),
		FontDir:         strings.TrimSpace(os.Getenv("STUDIO_FONT_DIR")),
		LLMBaseURL:      strings.TrimRight(envOrDefault("SRVOR_LLM_URL", "http://127.0.0.1:29101"), "/"),
		ZImageBaseURL:   strings.TrimRight(envOrDefault("SRVOR_Z_IMAGE_URL", "http://127.0.0.1:29103"), "/"),
		QwenEditBaseURL: strings.TrimRight(envOrDefault("SRVOR_QWEN_EDIT_URL", "http://127.0.0.1:29105"), "/"),
		VideoBaseURL:    strings.TrimRight(envOrDefault("SRVOR_VIDEO_URL", "http://127.0.0.1:29102"), "/"),
		TurboFL2VPath:   envOrDefault("SRVOR_TURBO_FL2V_PATH", "/mnt/data/srvor/weights/Minimax-h3-Turbo/minimax_h3_fl2v_turbo_4step_v1.0_768p_bf16.safetensors"),
		LLMTimeout:      time.Duration(envInt("STUDIO_LLM_TIMEOUT_S", 600)) * time.Second,
		ImageTimeout:    time.Duration(envInt("STUDIO_IMAGE_TIMEOUT_S", 600)) * time.Second,
		VideoTimeout:    time.Duration(envNonNegInt("STUDIO_VIDEO_TIMEOUT_S", 0)) * time.Second,
		ExportTimeout:   time.Duration(envInt("STUDIO_EXPORT_TIMEOUT_S", 900)) * time.Second,
		MaxUploadBytes:  int64(envInt("STUDIO_MAX_UPLOAD_MB", 256)) << 20,
	}, nil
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

// envNonNegInt 解析非负整数环境变量，允许为 0（用于关闭强制超时限制）。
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
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}
