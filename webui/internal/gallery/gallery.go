package gallery

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ItemMetadata is persisted alongside generated images, videos, and music as <filename>.json.
type ItemMetadata struct {
	Filename  string         `json:"filename"`
	MediaType string         `json:"media_type"`
	URL       string         `json:"url"`
	ThumbURL  string         `json:"thumb_url,omitempty"`
	Prompt    string         `json:"prompt"`
	Model     string         `json:"model,omitempty"`
	Style     string         `json:"style,omitempty"`
	Lyrics    string         `json:"lyrics,omitempty"`
	ABC       string         `json:"abc,omitempty"`
	DurationS float64        `json:"duration_s,omitempty"`
	Params    map[string]any `json:"params,omitempty"`
	SizeBytes int64          `json:"size_bytes"`
	CreatedAt string         `json:"created_at"`
}

func init() {
	for ext, typ := range map[string]string{
		".flac": "audio/flac",
		".wav":  "audio/wav",
		".mp3":  "audio/mpeg",
	} {
		_ = mime.AddExtensionType(ext, typ)
	}
}

// Store manages reading, writing, listing, and serving persisted media outputs.
type Store struct {
	baseDir       string
	thumbMu       sync.Mutex
	thumbInflight map[string]*thumbCall
	videoThumbFn  func(ctx context.Context, filename string) ([]byte, error)
}

// NewStore creates a Store rooted at baseDir and ensures images/, videos/, music/, and .thumbs/ exist.
func NewStore(baseDir string) (*Store, error) {
	for _, sub := range []string{
		"images", "videos", "music",
		filepath.Join(".thumbs", "images"),
		filepath.Join(".thumbs", "videos"),
	} {
		if err := os.MkdirAll(filepath.Join(baseDir, sub), 0o750); err != nil {
			return nil, fmt.Errorf("create output subdir %s: %w", sub, err)
		}
	}
	return &Store{
		baseDir:       baseDir,
		thumbInflight: make(map[string]*thumbCall),
	}, nil
}

// SetVideoThumbFunc registers the callback used to extract JPEG thumbnails for video files.
func (s *Store) SetVideoThumbFunc(fn func(ctx context.Context, filename string) ([]byte, error)) {
	s.thumbMu.Lock()
	defer s.thumbMu.Unlock()
	s.videoThumbFn = fn
}

func thumbURLFor(mediaType, filename string) string {
	if mediaType == "images" || mediaType == "videos" {
		return fmt.Sprintf("/outputs/%s/%s?thumb=1", mediaType, filename)
	}
	return ""
}

// BaseDir returns the root outputs directory managed by the store.
func (s *Store) BaseDir() string {
	return s.baseDir
}

// Save writes media bytes and sidecar JSON metadata atomically.
func (s *Store) Save(mediaType, filename string, data []byte, meta ItemMetadata) (ItemMetadata, error) {
	if err := validateMediaPath(mediaType, filename); err != nil {
		return ItemMetadata{}, err
	}
	target := filepath.Join(s.baseDir, mediaType, filename)
	if err := os.WriteFile(target, data, 0o640); err != nil {
		return ItemMetadata{}, fmt.Errorf("write media file: %w", err)
	}
	meta.Filename = filename
	meta.MediaType = mediaType
	meta.URL = fmt.Sprintf("/outputs/%s/%s", mediaType, filename)
	meta.ThumbURL = thumbURLFor(mediaType, filename)
	meta.SizeBytes = int64(len(data))
	if meta.CreatedAt == "" {
		meta.CreatedAt = time.Now().Format(time.RFC3339)
	}
	metaBytes, _ := json.MarshalIndent(meta, "", "  ")
	_ = os.WriteFile(target+".json", metaBytes, 0o640)
	return meta, nil
}

// List enumerates saved images, videos, and/or music sorted newest first.
func (s *Store) List(filterType string) ([]ItemMetadata, error) {
	dirs := []string{"images", "videos", "music"}
	if filterType == "images" || filterType == "videos" || filterType == "music" {
		dirs = []string{filterType}
	}
	items := make([]ItemMetadata, 0)
	for _, dir := range dirs {
		entries, err := os.ReadDir(filepath.Join(s.baseDir, dir))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || strings.HasSuffix(e.Name(), ".json") || !isAllowedExt(dir, e.Name()) {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			item := s.loadMeta(dir, e.Name(), info)
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].CreatedAt > items[j].CreatedAt
	})
	return items, nil
}

func (s *Store) loadMeta(mediaType, filename string, info os.FileInfo) ItemMetadata {
	target := filepath.Join(s.baseDir, mediaType, filename)
	if raw, err := os.ReadFile(target + ".json"); err == nil {
		var m ItemMetadata
		if json.Unmarshal(raw, &m) == nil {
			m.Filename = filename
			m.MediaType = mediaType
			m.URL = fmt.Sprintf("/outputs/%s/%s", mediaType, filename)
			m.ThumbURL = thumbURLFor(mediaType, filename)
			m.SizeBytes = info.Size()
			return m
		}
	}
	return ItemMetadata{
		Filename:  filename,
		MediaType: mediaType,
		URL:       fmt.Sprintf("/outputs/%s/%s", mediaType, filename),
		ThumbURL:  thumbURLFor(mediaType, filename),
		SizeBytes: info.Size(),
		CreatedAt: info.ModTime().Format(time.RFC3339),
	}
}

// HandleAPI serves GET /api/gallery and DELETE /api/gallery/{type}/{filename}.
func (s *Store) HandleAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/gallery")
	trimmed = strings.TrimPrefix(trimmed, "/")

	if trimmed == "batch-delete" {
		s.HandleBatchDelete(w, r)
		return
	}
	if trimmed == "batch-download" {
		s.HandleBatchDownload(w, r)
		return
	}

	if trimmed == "" {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "仅支持 GET 方法"})
			return
		}
		filter := strings.TrimSpace(r.URL.Query().Get("type"))
		if filter == "" {
			filter = strings.TrimSpace(r.URL.Query().Get("kind"))
		}
		items, err := s.List(filter)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		return
	}

	if r.Method != http.MethodDelete {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "仅支持 DELETE 方法"})
		return
	}
	mediaType, filename, ok := strings.Cut(trimmed, "/")
	if !ok || validateMediaPath(mediaType, filename) != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "非法文件路径"})
		return
	}
	if err := s.Delete(mediaType, filename); err != nil {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "作品文件不存在"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"deleted": true, "filename": filename})
}

// Delete removes a persisted media file and its sidecar JSON metadata after path validation.
func (s *Store) Delete(mediaType, filename string) error {
	if err := validateMediaPath(mediaType, filename); err != nil {
		return err
	}
	target := filepath.Join(s.baseDir, mediaType, filename)
	if err := os.Remove(target); err != nil {
		return err
	}
	_ = os.Remove(target + ".json")
	_ = os.Remove(filepath.Join(s.baseDir, ".thumbs", mediaType, filename+".jpg"))
	return nil
}

// ReadFile safely reads a persisted media file and its metadata after path validation.
func (s *Store) ReadFile(mediaType, filename string) ([]byte, ItemMetadata, error) {
	if err := validateMediaPath(mediaType, filename); err != nil {
		return nil, ItemMetadata{}, err
	}
	target := filepath.Join(s.baseDir, mediaType, filename)
	info, err := os.Stat(target)
	if err != nil {
		return nil, ItemMetadata{}, err
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, ItemMetadata{}, err
	}
	return data, s.loadMeta(mediaType, filename, info), nil
}

// HandleFile serves GET /outputs/{type}/{filename} with Range support for video playback.
func (s *Store) HandleFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/outputs/")
	mediaType, filename, ok := strings.Cut(trimmed, "/")
	if !ok || validateMediaPath(mediaType, filename) != nil {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	target := filepath.Join(s.baseDir, mediaType, filename)
	if _, err := os.Stat(target); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if tv := strings.TrimSpace(r.URL.Query().Get("thumb")); (tv == "1" || strings.EqualFold(tv, "true")) && (mediaType == "images" || mediaType == "videos") {
		s.handleThumb(w, r, mediaType, filename, target)
		return
	}
	if dl := strings.TrimSpace(r.URL.Query().Get("download")); dl == "1" || strings.EqualFold(dl, "true") {
		if disp := mime.FormatMediaType("attachment", map[string]string{"filename": filename}); disp != "" {
			w.Header().Set("Content-Disposition", disp)
		}
	}
	http.ServeFile(w, r, target)
}

func validateMediaPath(mediaType, filename string) error {
	if mediaType != "images" && mediaType != "videos" && mediaType != "music" {
		return fmt.Errorf("invalid media type")
	}
	if filename == "" || filename != filepath.Base(filename) || strings.Contains(filename, "..") || strings.ContainsAny(filename, `/\`) {
		return fmt.Errorf("invalid filename")
	}
	if !isAllowedExt(mediaType, filename) {
		return fmt.Errorf("unsupported file extension")
	}
	return nil
}

func isAllowedExt(mediaType, filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	switch mediaType {
	case "images":
		return ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp"
	case "videos":
		return ext == ".mp4" || ext == ".webm"
	case "music":
		return ext == ".flac" || ext == ".wav" || ext == ".mp3"
	default:
		return false
	}
}

type batchDeleteItem struct {
	MediaType string `json:"media_type"`
	Filename  string `json:"filename"`
}

type batchDeleteRequest struct {
	Items     []batchDeleteItem `json:"items"`
	ClearType string            `json:"clear_type"`
}

// HandleBatchDelete serves POST /api/gallery/batch-delete for item batch deletion or category clearing.
func (s *Store) HandleBatchDelete(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	var req batchDeleteRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "无效的 JSON 请求体"})
		return
	}

	clearType := strings.TrimSpace(req.ClearType)
	failed := make([]string, 0)
	deleted := 0

	if clearType != "" {
		var dirs []string
		switch clearType {
		case "images":
			dirs = []string{"images"}
		case "videos":
			dirs = []string{"videos"}
		case "music":
			dirs = []string{"music"}
		case "all":
			dirs = []string{"images", "videos", "music"}
		default:
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "无效的清空分类 (clear_type)"})
			return
		}
		for _, dir := range dirs {
			entries, err := os.ReadDir(filepath.Join(s.baseDir, dir))
			if err != nil {
				continue
			}
			for _, e := range entries {
				name := e.Name()
				if e.IsDir() || strings.HasSuffix(name, ".json") || validateMediaPath(dir, name) != nil {
					continue
				}
				if err := s.Delete(dir, name); err != nil {
					failed = append(failed, fmt.Sprintf("%s/%s: %v", dir, name, err))
				} else {
					deleted++
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"deleted": deleted, "failed": failed})
		return
	}

	if len(req.Items) == 0 {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "请指定要删除的作品列表或清空分类"})
		return
	}

	validItems, invalid := normalizeBatchItems(req.Items)
	if len(invalid) > 0 {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "包含非法文件路径，已拒绝批量删除", "deleted": 0, "failed": invalid})
		return
	}
	for _, it := range validItems {
		if err := s.Delete(it.MediaType, it.Filename); err != nil {
			failed = append(failed, fmt.Sprintf("%s/%s: 作品文件不存在或删除失败", it.MediaType, it.Filename))
		} else {
			deleted++
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"deleted": deleted, "failed": failed})
}

const maxBatchDownloadItems = 200

type batchDownloadRequest struct {
	Items []batchDeleteItem `json:"items"`
}

func normalizeBatchItems(items []batchDeleteItem) (valid []batchDeleteItem, invalid []string) {
	seen := make(map[string]struct{}, len(items))
	valid = make([]batchDeleteItem, 0, len(items))
	for _, it := range items {
		mt := strings.TrimSpace(it.MediaType)
		fn := strings.TrimSpace(it.Filename)
		if err := validateMediaPath(mt, fn); err != nil {
			invalid = append(invalid, fmt.Sprintf("%s/%s: 非法文件路径", mt, fn))
			continue
		}
		key := mt + "/" + fn
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		valid = append(valid, batchDeleteItem{MediaType: mt, Filename: fn})
	}
	return valid, invalid
}

// HandleBatchDownload serves POST /api/gallery/batch-download, streaming selected media files as an uncompressed ZIP.
func (s *Store) HandleBatchDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	var req batchDownloadRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "无效的 JSON 请求体"})
		return
	}
	if len(req.Items) == 0 {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "请至少选择 1 件要下载的作品"})
		return
	}
	if len(req.Items) > maxBatchDownloadItems {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": fmt.Sprintf("单次最多批量下载 %d 件作品", maxBatchDownloadItems)})
		return
	}
	validItems, invalid := normalizeBatchItems(req.Items)
	if len(invalid) > 0 {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "包含非法文件路径，已拒绝批量下载", "failed": invalid})
		return
	}

	type zipEntry struct {
		rel  string
		path string
		info os.FileInfo
	}
	entries := make([]zipEntry, 0, len(validItems))
	for _, it := range validItems {
		target := filepath.Join(s.baseDir, it.MediaType, it.Filename)
		info, err := os.Stat(target)
		if err != nil || info.IsDir() {
			continue
		}
		entries = append(entries, zipEntry{rel: it.MediaType + "/" + it.Filename, path: target, info: info})
	}
	if len(entries) == 0 {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "所选作品文件均不存在"})
		return
	}

	zipName := fmt.Sprintf("srvor_gallery_%s.zip", time.Now().Format("20060102_150405"))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if disp := mime.FormatMediaType("attachment", map[string]string{"filename": zipName}); disp != "" {
		w.Header().Set("Content-Disposition", disp)
	}
	zw := zip.NewWriter(w)
	for _, ent := range entries {
		hdr := &zip.FileHeader{
			Name:     ent.rel,
			Method:   zip.Store,
			Modified: ent.info.ModTime(),
		}
		fw, err := zw.CreateHeader(hdr)
		if err != nil {
			break
		}
		f, err := os.Open(ent.path)
		if err != nil {
			break
		}
		_, copyErr := io.Copy(fw, f)
		_ = f.Close()
		if copyErr != nil {
			break
		}
	}
	_ = zw.Close()
}
