package pdf

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"srvor-studio/internal/storage"
)

// RenderAndExtract 调用 pdftoppm 与 pdftotext 将 PDF 逐页渲染为 PNG、生成缩略图并提取文本。
func RenderAndExtract(ctx context.Context, pdftoppmBin, pdftotextBin, projectID, projectDir, pdfPath, origFilename string) (*storage.PDFInfo, error) {
	pagesDir := filepath.Join(projectDir, "pages")
	if err := os.RemoveAll(pagesDir); err != nil {
		return nil, fmt.Errorf("清理旧页面目录失败: %w", err)
	}
	if err := os.MkdirAll(pagesDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建页面目录失败: %w", err)
	}

	prefix := filepath.Join(pagesDir, "raw")
	cmd := exec.CommandContext(ctx, pdftoppmBin, "-png", "-r", "150", pdfPath, prefix)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("pdftoppm 渲染 PDF 失败: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}

	rawFiles, err := filepath.Glob(filepath.Join(pagesDir, "raw-*.png"))
	if err != nil || len(rawFiles) == 0 {
		return nil, fmt.Errorf("PDF 未生成有效页面图像，请检查文件是否损坏")
	}

	type rawPage struct {
		num  int
		path string
	}
	items := make([]rawPage, 0, len(rawFiles))
	for _, f := range rawFiles {
		base := strings.TrimSuffix(filepath.Base(f), ".png")
		idxStr := strings.TrimPrefix(base, "raw-")
		num, convErr := strconv.Atoi(idxStr)
		if convErr != nil {
			continue
		}
		items = append(items, rawPage{num: num, path: f})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].num < items[j].num })

	pages := make([]storage.PDFPage, 0, len(items))
	for i, it := range items {
		pageNum := i + 1
		pngName := fmt.Sprintf("page_%03d.png", pageNum)
		thumbName := fmt.Sprintf("thumb_%03d.jpg", pageNum)
		pngDst := filepath.Join(pagesDir, pngName)
		thumbDst := filepath.Join(pagesDir, thumbName)

		if err := os.Rename(it.path, pngDst); err != nil {
			return nil, fmt.Errorf("规范化第 %d 页文件名失败: %w", pageNum, err)
		}
		w, h, err := buildThumbnail(pngDst, thumbDst, 360)
		if err != nil {
			return nil, fmt.Errorf("生成第 %d 页缩略图失败: %w", pageNum, err)
		}
		text := extractPageText(ctx, pdftotextBin, pdfPath, it.num)
		pages = append(pages, storage.PDFPage{
			PageNum:  pageNum,
			ImageURL: fmt.Sprintf("/media/%s/pages/%s", projectID, pngName),
			ThumbURL: fmt.Sprintf("/media/%s/pages/%s", projectID, thumbName),
			Text:     text,
			Width:    w,
			Height:   h,
		})
	}

	return &storage.PDFInfo{
		Filename:  origFilename,
		PageCount: len(pages),
		Pages:     pages,
	}, nil
}

func extractPageText(ctx context.Context, pdftotextBin, pdfPath string, pageNum int) string {
	if strings.TrimSpace(pdftotextBin) == "" {
		return ""
	}
	numStr := strconv.Itoa(pageNum)
	cmd := exec.CommandContext(ctx, pdftotextBin, "-f", numStr, "-l", numStr, "-enc", "UTF-8", pdfPath, "-")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func buildThumbnail(srcPNG, dstJPG string, maxWidth int) (int, int, error) {
	f, err := os.Open(srcPNG)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()

	img, err := png.Decode(f)
	if err != nil {
		return 0, 0, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	thumb := downsampleImage(img, maxWidth)

	out, err := os.Create(dstJPG)
	if err != nil {
		return 0, 0, err
	}
	defer out.Close()
	if err := jpeg.Encode(out, thumb, &jpeg.Options{Quality: 82}); err != nil {
		return 0, 0, err
	}
	return w, h, nil
}
