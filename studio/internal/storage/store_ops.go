package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const projectFileName = "project.json"

// NewID 生成带业务前缀的全局唯一标识符。
func NewID(prefix string) string {
	return newID(prefix)
}

// GetProject 读取单个项目元数据副本。
func (s *Store) GetProject(id string) (*Project, error) {
	dir, err := s.ProjectDir(id)
	if err != nil {
		return nil, err
	}
	l := s.lockFor(id)
	l.Lock()
	defer l.Unlock()

	p, err := s.loadLocked(dir)
	if err != nil {
		return nil, err
	}
	return cloneProject(p)
}

// UpdateProject 以项目级互斥锁安全执行读取-修改-原子落盘。
func (s *Store) UpdateProject(id string, fn func(*Project) error) (*Project, error) {
	dir, err := s.ProjectDir(id)
	if err != nil {
		return nil, err
	}
	l := s.lockFor(id)
	l.Lock()
	defer l.Unlock()

	p, err := s.loadLocked(dir)
	if err != nil {
		return nil, err
	}
	if err := fn(p); err != nil {
		return nil, err
	}
	p.UpdatedAt = time.Now()
	if err := s.saveLocked(dir, p); err != nil {
		return nil, err
	}
	return cloneProject(p)
}

// ListProjects 列出所有项目并按更新时间倒序返回。
func (s *Store) ListProjects() ([]*Project, error) {
	entries, err := os.ReadDir(s.rootDir)
	if err != nil {
		return nil, fmt.Errorf("读取项目列表失败: %w", err)
	}
	list := make([]*Project, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		p, err := s.GetProject(ent.Name())
		if err != nil {
			continue
		}
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].UpdatedAt.After(list[j].UpdatedAt)
	})
	return list, nil
}

// DeleteProject 永久删除指定项目目录及其所有媒体文件。
func (s *Store) DeleteProject(id string) error {
	dir, err := s.ProjectDir(id)
	if err != nil {
		return err
	}
	l := s.lockFor(id)
	l.Lock()
	defer l.Unlock()

	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return ErrProjectNotFound
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("删除项目失败: %w", err)
	}
	return nil
}

func (s *Store) loadLocked(dir string) (*Project, error) {
	raw, err := os.ReadFile(filepath.Join(dir, projectFileName))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrProjectNotFound
		}
		return nil, fmt.Errorf("读取项目数据失败: %w", err)
	}
	var p Project
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("解析项目数据失败: %w", err)
	}
	if p.Designs == nil {
		p.Designs = []DesignNode{}
	}
	if p.Editor.Clips == nil {
		p.Editor.Clips = []EditorClip{}
	}
	if p.Editor.Subtitles == nil {
		p.Editor.Subtitles = []SubtitleItem{}
	}
	if p.Editor.Exports == nil {
		p.Editor.Exports = []ExportRecord{}
	}
	return &p, nil
}

func (s *Store) saveLocked(dir string, p *Project) error {
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化项目数据失败: %w", err)
	}
	target := filepath.Join(dir, projectFileName)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return fmt.Errorf("写入项目临时文件失败: %w", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("原子替换项目文件失败: %w", err)
	}
	return nil
}
