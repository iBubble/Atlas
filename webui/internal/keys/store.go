package keys

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	TargetLLM   = "llm"
	TargetT2I   = "t2i"
	TargetI2I   = "i2i"
	TargetImage = "image"
	TargetVideo = "video"
	TargetMusic = "music"
	TargetWebUI = "webui"

	minKeyLen = 8
	maxKeyLen = 128
)

var (
	// ErrInvalidTarget indicates an unsupported API key target.
	ErrInvalidTarget = errors.New("不支持的密钥目标，仅支持 llm / t2i / i2i / image / video / music / webui")
	// ErrInvalidKey indicates a key failed length or printable-ASCII validation.
	ErrInvalidKey = errors.New("API Key 须为 8~128 位可见 ASCII 字符（不含空格、换行或控制字符）")
)

type persistedKeys struct {
	LLM       string `json:"llm"`
	T2I       string `json:"t2i"`
	I2I       string `json:"i2i"`
	Image     string `json:"image"`
	Video     string `json:"video"`
	Music     string `json:"music"`
	WebUI     string `json:"webui,omitempty"`
	UpdatedAt string `json:"updated_at"`
}

// Snapshot holds a consistent copy of all active API keys.
type Snapshot struct {
	LLM       string `json:"llm"`
	T2I       string `json:"t2i"`
	I2I       string `json:"i2i"`
	Image     string `json:"image"`
	Video     string `json:"video"`
	Music     string `json:"music"`
	WebUI     string `json:"webui"`
	UpdatedAt string `json:"updated_at"`
}

// Store persists API keys atomically in api_keys.json (mode 0600) with RWMutex thread safety.
type Store struct {
	mu            sync.RWMutex
	filePath      string
	fallbackWebUI string
	data          persistedKeys
}

// NewStore loads or initializes <dataDir>/api_keys.json with secure random keys for model endpoints.
func NewStore(dataDir, fallbackWebUI string) (*Store, error) {
	dir := filepath.Clean(strings.TrimSpace(dataDir))
	if dir == "" || dir == "." {
		return nil, fmt.Errorf("invalid data dir")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create keys dir: %w", err)
	}
	s := &Store{
		filePath:      filepath.Join(dir, "api_keys.json"),
		fallbackWebUI: strings.TrimSpace(fallbackWebUI),
	}
	if err := s.loadOrInit(); err != nil {
		return nil, err
	}
	return s, nil
}

// ValidateKey trims outer whitespace and enforces length 8..128 and printable non-space ASCII.
func ValidateKey(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < minKeyLen || len(trimmed) > maxKeyLen {
		return "", ErrInvalidKey
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x21 || trimmed[i] > 0x7e {
			return "", ErrInvalidKey
		}
	}
	return trimmed, nil
}

// IsValidTarget checks whether target is one of llm, t2i, i2i, image, video, music, or webui.
func IsValidTarget(target string) bool {
	switch target {
	case TargetLLM, TargetT2I, TargetI2I, TargetImage, TargetVideo, TargetMusic, TargetWebUI:
		return true
	default:
		return false
	}
}

// Snapshot returns a thread-safe copy of all active keys (with fallback for webui if unset).
func (s *Store) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	webui := s.data.WebUI
	if webui == "" {
		webui = s.fallbackWebUI
	}
	return Snapshot{
		LLM:       s.data.LLM,
		T2I:       s.data.T2I,
		I2I:       s.data.I2I,
		Image:     s.data.Image,
		Video:     s.data.Video,
		Music:     s.data.Music,
		WebUI:     webui,
		UpdatedAt: s.data.UpdatedAt,
	}
}

// Get returns the active key for the specified target.
func (s *Store) Get(target string) string {
	snap := s.Snapshot()
	switch target {
	case TargetLLM:
		return snap.LLM
	case TargetT2I:
		return snap.T2I
	case TargetI2I:
		return snap.I2I
	case TargetImage:
		return snap.Image
	case TargetVideo:
		return snap.Video
	case TargetMusic:
		return snap.Music
	case TargetWebUI:
		return snap.WebUI
	default:
		return ""
	}
}

// Verify compares candidate against the target's active key in constant time.
func (s *Store) Verify(target, candidate string) bool {
	active := s.Get(target)
	if len(candidate) == 0 || len(active) == 0 {
		return false
	}
	candHash := sha256.Sum256([]byte(candidate))
	keyHash := sha256.Sum256([]byte(active))
	return subtle.ConstantTimeCompare(candHash[:], keyHash[:]) == 1 &&
		subtle.ConstantTimeCompare([]byte(candidate), []byte(active)) == 1
}
