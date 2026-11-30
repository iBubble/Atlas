package storage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	// ErrProjectNotFound 表示指定项目不存在。
	ErrProjectNotFound = errors.New("项目不存在")
	// ErrInvalidPath 表示请求的路径存在越权或非法字符。
	ErrInvalidPath = errors.New("非法的媒体文件路径")
)

// Store 负责项目元数据 JSON 持久化及目录隔离管理。
type Store struct {
	rootDir  string
	mu       sync.Mutex
	projLock map[string]*sync.Mutex
}

// NewStore 初始化项目存储目录并确保根目录存在。
func NewStore(dataDir string) (*Store, error) {
	root := filepath.Join(filepath.Clean(dataDir), "projects")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("创建项目数据目录失败: %w", err)
	}
	return &Store{
		rootDir:  root,
		projLock: make(map[string]*sync.Mutex),
	}, nil
}

func (s *Store) lockFor(id string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.projLock[id]
	if !ok {
		l = &sync.Mutex{}
		s.projLock[id] = l
	}
	return l
}

// ProjectDir 返回项目的根目录绝对路径，并校验 ID 合法性防止路径穿越。
func (s *Store) ProjectDir(id string) (string, error) {
	clean := strings.TrimSpace(id)
	if clean == "" || strings.ContainsAny(clean, `/\`) || clean == "." || clean == ".." {
		return "", ErrInvalidPath
	}
	dir := filepath.Join(s.rootDir, clean)
	rel, err := filepath.Rel(s.rootDir, dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", ErrInvalidPath
	}
	return dir, nil
}

// SafeMediaPath 将项目内相对路径解析为受限绝对路径，严格阻断目录穿越。
func (s *Store) SafeMediaPath(projectID, relPath string) (string, error) {
	projDir, err := s.ProjectDir(projectID)
	if err != nil {
		return "", err
	}
	cleaned := filepath.Clean(filepath.FromSlash(strings.TrimSpace(relPath)))
	if cleaned == "." || cleaned == "" || filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "..") {
		return "", ErrInvalidPath
	}
	full := filepath.Join(projDir, cleaned)
	rel, err := filepath.Rel(projDir, full)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", ErrInvalidPath
	}
	return full, nil
}

// CreateProject 新建项目并初始化默认空工坊结构及子目录。
func (s *Store) CreateProject(name string) (*Project, error) {
	title := strings.TrimSpace(name)
	if title == "" {
		title = "未命名设计作业"
	}
	id := newID("proj")
	dir, err := s.ProjectDir(id)
	if err != nil {
		return nil, err
	}
	for _, sub := range []string{"pdf", "pages", "refs", "images", "videos", "audio", "uploads", "exports"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, fmt.Errorf("初始化项目子目录失败: %w", err)
		}
	}
	now := time.Now()
	p := &Project{
		ID:        id,
		Name:      title,
		CreatedAt: now,
		UpdatedAt: now,
		Designs:   []DesignNode{},
		Editor: EditorProject{
			Width:     1280,
			Height:    720,
			FPS:       24,
			Clips:     []EditorClip{},
			Subtitles: []SubtitleItem{},
			Exports:   []ExportRecord{},
		},
	}
	if err := s.saveLocked(dir, p); err != nil {
		return nil, err
	}
	return cloneProject(p)
}

func newID(prefix string) string {
	var b [5]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s_%d_%s", prefix, time.Now().UnixMilli(), hex.EncodeToString(b[:]))
}

func cloneProject(p *Project) (*Project, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	var out Project
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
