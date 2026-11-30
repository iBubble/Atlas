package editor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// resolveMediaPath 在 projectDir 目录沙箱内安全解析媒体文件路径，严禁路径穿越。
func resolveMediaPath(projectDir, rawURL, filename string) (string, bool) {
	baseAbs, err := filepath.Abs(filepath.Clean(projectDir))
	if err != nil {
		return "", false
	}

	candidates := make([]string, 0, 10)
	if rel := extractProjectRelativePath(baseAbs, rawURL); rel != "" {
		candidates = append(candidates, rel)
	}
	if fn := strings.TrimSpace(filename); fn != "" && !strings.Contains(fn, "..") {
		cleanFN := filepath.Clean(strings.TrimLeft(fn, "/\\"))
		if cleanFN != "." && cleanFN != "" {
			candidates = append(candidates,
				cleanFN,
				filepath.Join("videos", cleanFN),
				filepath.Join("audio", cleanFN),
				filepath.Join("uploads", cleanFN),
				filepath.Join("editor", cleanFN),
				filepath.Join("clips", cleanFN),
				filepath.Join("bgm", cleanFN),
				filepath.Join("assets", cleanFN),
			)
		}
	}

	for _, cand := range candidates {
		full := cand
		if !filepath.IsAbs(full) {
			full = filepath.Join(baseAbs, cand)
		}
		full = filepath.Clean(full)
		if !isWithinDir(baseAbs, full) {
			continue
		}
		info, statErr := os.Stat(full)
		if statErr == nil && !info.IsDir() && info.Size() > 0 {
			return full, true
		}
	}
	return "", false
}

func extractProjectRelativePath(baseAbs, rawURL string) string {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return ""
	}
	if idx := strings.IndexAny(u, "?#"); idx >= 0 {
		u = u[:idx]
	}
	low := strings.ToLower(u)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		return ""
	}
	if filepath.IsAbs(u) {
		if isWithinDir(baseAbs, filepath.Clean(u)) {
			return filepath.Clean(u)
		}
	}
	if strings.HasPrefix(u, "/media/projects/") {
		rest := strings.TrimPrefix(u, "/media/projects/")
		if slash := strings.IndexByte(rest, '/'); slash >= 0 && slash+1 < len(rest) {
			return filepath.FromSlash(rest[slash+1:])
		}
		return ""
	}
	if strings.HasPrefix(u, "/media/") {
		rest := strings.TrimPrefix(u, "/media/")
		return filepath.FromSlash(rest)
	}
	if strings.HasPrefix(u, "/") {
		return ""
	}
	return filepath.FromSlash(u)
}

func isWithinDir(baseAbs, targetAbs string) bool {
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func buildASSFilterExpr(assFileName, fontDir string) string {
	escapedFile := escapeFFmpegFilterVal(assFileName)
	fd := strings.TrimSpace(fontDir)
	if fd == "" {
		return fmt.Sprintf("ass=%s", escapedFile)
	}
	if info, err := os.Stat(fd); err != nil || !info.IsDir() {
		return fmt.Sprintf("ass=%s", escapedFile)
	}
	return fmt.Sprintf("ass=%s:fontsdir=%s", escapedFile, escapeFFmpegFilterVal(fd))
}

func escapeFFmpegFilterVal(s string) string {
	r := strings.NewReplacer(
		`\`, `\\`,
		`:`, `\:`,
		`'`, `\'`,
		`[`, `\[`,
		`]`, `\]`,
		`,`, `\,`,
		`;`, `\;`,
	)
	return r.Replace(s)
}
