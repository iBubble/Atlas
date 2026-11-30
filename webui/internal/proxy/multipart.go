package proxy

import (
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strings"
)

func readMultipartFiles(r *http.Request, field string, maxCount int) ([]uploadedFile, error) {
	if r.MultipartForm == nil {
		return nil, nil
	}
	headers := r.MultipartForm.File[field]
	if len(headers) > maxCount {
		return nil, fmt.Errorf("最多支持上传 %d 个参考文件", maxCount)
	}
	out := make([]uploadedFile, 0, len(headers))
	for _, fh := range headers {
		f, err := fh.Open()
		if err != nil {
			return nil, fmt.Errorf("读取上传文件失败: %w", err)
		}
		data, err := io.ReadAll(io.LimitReader(f, 25<<20))
		_ = f.Close()
		if err != nil {
			return nil, fmt.Errorf("读取文件内容失败: %w", err)
		}
		ct := fh.Header.Get("Content-Type")
		if ct == "" || ct == "application/octet-stream" {
			ct = http.DetectContentType(data)
		}
		name := filepath.Base(fh.Filename)
		if name == "" || name == "." {
			name = "reference.png"
		}
		out = append(out, uploadedFile{Name: name, ContentType: ct, Data: data})
	}
	return out, nil
}

func createMediaPart(mw *multipart.Writer, field, filename, contentType string) (io.Writer, error) {
	h := make(textproto.MIMEHeader)
	safeName := strings.NewReplacer(`"`, "_", "\r", "", "\n", "").Replace(filename)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, field, safeName))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	h.Set("Content-Type", contentType)
	return mw.CreatePart(h)
}
