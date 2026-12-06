package keys

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Set validates and atomically persists a custom API key for target, rolling back on disk error.
func (s *Store) Set(target, rawKey string) (string, error) {
	if !IsValidTarget(target) {
		return "", ErrInvalidTarget
	}
	cleaned, err := ValidateKey(rawKey)
	if err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prev := s.data
	s.setFieldLocked(target, cleaned)
	s.data.UpdatedAt = time.Now().Format(time.RFC3339)
	if err := s.saveLocked(); err != nil {
		s.data = prev
		return "", fmt.Errorf("persist api keys: %w", err)
	}
	return cleaned, nil
}

// Regenerate generates a cryptographically random key for target and persists it atomically.
func (s *Store) Regenerate(target string) (string, error) {
	if !IsValidTarget(target) {
		return "", ErrInvalidTarget
	}
	fresh, err := generateKey(target)
	if err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prev := s.data
	s.setFieldLocked(target, fresh)
	s.data.UpdatedAt = time.Now().Format(time.RFC3339)
	if err := s.saveLocked(); err != nil {
		s.data = prev
		return "", fmt.Errorf("persist regenerated key: %w", err)
	}
	return fresh, nil
}

func (s *Store) setFieldLocked(target, val string) {
	switch target {
	case TargetLLM:
		s.data.LLM = val
	case TargetT2I:
		s.data.T2I = val
	case TargetI2I:
		s.data.I2I = val
	case TargetImage:
		s.data.Image = val
	case TargetVideo:
		s.data.Video = val
	case TargetMusic:
		s.data.Music = val
	case TargetWebUI:
		s.data.WebUI = val
	}
}

func (s *Store) loadOrInit() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.filePath)
	dirty := false
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("read api_keys.json: %w", err)
		}
		dirty = true
	} else if len(raw) > 0 {
		if err := json.Unmarshal(raw, &s.data); err != nil {
			return fmt.Errorf("parse api_keys.json: %w", err)
		}
	} else {
		dirty = true
	}

	if s.data.LLM == "" {
		k, err := generateKey(TargetLLM)
		if err != nil {
			return err
		}
		s.data.LLM = k
		dirty = true
	}
	if s.data.T2I == "" {
		k, err := generateKey(TargetT2I)
		if err != nil {
			return err
		}
		s.data.T2I = k
		dirty = true
	}
	if s.data.I2I == "" {
		k, err := generateKey(TargetI2I)
		if err != nil {
			return err
		}
		s.data.I2I = k
		dirty = true
	}
	if s.data.Image == "" {
		k, err := generateKey(TargetImage)
		if err != nil {
			return err
		}
		s.data.Image = k
		dirty = true
	}
	if s.data.Video == "" {
		k, err := generateKey(TargetVideo)
		if err != nil {
			return err
		}
		s.data.Video = k
		dirty = true
	}
	if s.data.Music == "" {
		k, err := generateKey(TargetMusic)
		if err != nil {
			return err
		}
		s.data.Music = k
		dirty = true
	}
	if s.data.UpdatedAt == "" {
		s.data.UpdatedAt = time.Now().Format(time.RFC3339)
		dirty = true
	}

	if dirty {
		return s.saveLocked()
	}
	return os.Chmod(s.filePath, 0o600)
}

func (s *Store) saveLocked() error {
	payload, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')

	dir := filepath.Dir(s.filePath)
	tmp, err := os.CreateTemp(dir, ".api_keys-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(payload); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, s.filePath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Chmod(s.filePath, 0o600)
}

func generateKey(target string) (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random key: %w", err)
	}
	token := hex.EncodeToString(buf)
	switch target {
	case TargetLLM:
		return "sk-srvor-llm-" + token, nil
	case TargetT2I:
		return "sk-srvor-t2i-" + token, nil
	case TargetI2I:
		return "sk-srvor-i2i-" + token, nil
	case TargetImage:
		return "sk-srvor-img-" + token, nil
	case TargetVideo:
		return "sk-srvor-vid-" + token, nil
	case TargetMusic:
		return "sk-srvor-mus-" + token, nil
	case TargetWebUI:
		return "sk-srvor-ui-" + token, nil
	default:
		return "", ErrInvalidTarget
	}
}
