package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strconv"
	"strings"
)

// ZImageRequest 表示 Z-Image-Turbo 文生图参数。
type ZImageRequest struct {
	Prompt string
	Size   string
	Steps  int
	Seed   int64
}

// QwenEditRequest 表示 Qwen-Image-Edit-2511 图生图参数。
type QwenEditRequest struct {
	Prompt string
	Size   string
	Steps  int
	Seed   int64
	Refs   []RefImageFile
}

// RefImageFile 表示上传给图生图/图生视频模型的本地参考图文件。
type RefImageFile struct {
	Filename string
	Data     []byte
}

// GenerateZImage 调用 Z-Image-Turbo (:29103) 生成 PNG 图像字节。
func (c *Client) GenerateZImage(ctx context.Context, in ZImageRequest) ([]byte, error) {
	steps := in.Steps
	if steps <= 0 {
		steps = 9
	}
	size := strings.TrimSpace(in.Size)
	if size == "" {
		size = "1280x720"
	}
	body := map[string]any{
		"model":               "Z-Image-Turbo",
		"prompt":              in.Prompt,
		"n":                   1,
		"size":                size,
		"response_format":     "b64_json",
		"output_format":       "png",
		"num_inference_steps": steps,
		"guidance_scale":      0,
	}
	if in.Seed > 0 {
		body["seed"] = in.Seed
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.ZImageBaseURL+"/v1/images/generations", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.decodeImageB64Response(req, "Z-Image-Turbo")
}

// GenerateQwenEdit 调用 Qwen-Image-Edit-2511 (:29105) 进行 1~4 张参考图编辑生图。
func (c *Client) GenerateQwenEdit(ctx context.Context, in QwenEditRequest) ([]byte, error) {
	if len(in.Refs) == 0 {
		return nil, fmt.Errorf("Qwen-Image-Edit 至少需要 1 张参考图")
	}
	if len(in.Refs) > 4 {
		in.Refs = in.Refs[:4]
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", "Qwen-Image-Edit-2511")
	_ = mw.WriteField("prompt", in.Prompt)
	_ = mw.WriteField("n", "1")
	if sz := strings.TrimSpace(in.Size); sz != "" && sz != "auto" {
		_ = mw.WriteField("size", sz)
	}
	_ = mw.WriteField("response_format", "b64_json")
	_ = mw.WriteField("output_format", "png")
	if in.Seed > 0 {
		_ = mw.WriteField("seed", strconv.FormatInt(in.Seed, 10))
	}
	if in.Steps > 0 {
		_ = mw.WriteField("num_inference_steps", strconv.Itoa(in.Steps))
	}
	for _, rf := range in.Refs {
		part, err := createImagePart(mw, "image", rf.Filename, rf.Data)
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(rf.Data); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.QwenEditBaseURL+"/v1/images/edits", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return c.decodeImageB64Response(req, "Qwen-Image-Edit-2511")
}

func (c *Client) decodeImageB64Response(req *http.Request, modelName string) ([]byte, error) {
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 %s 服务: %w", modelName, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", readUpstreamError(resp.Body, resp.StatusCode))
	}
	var out struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("解析 %s 图像响应失败: %w", modelName, err)
	}
	if len(out.Data) == 0 || out.Data[0].B64JSON == "" {
		return nil, fmt.Errorf("%s 未返回有效图像数据", modelName)
	}
	return base64.StdEncoding.DecodeString(out.Data[0].B64JSON)
}

func createImagePart(mw *multipart.Writer, field, filename string, data []byte) (ioWriter, error) {
	if filename == "" {
		filename = "ref.png"
	}
	ct := http.DetectContentType(data)
	if ct == "application/octet-stream" {
		switch strings.ToLower(filepath.Ext(filename)) {
		case ".jpg", ".jpeg":
			ct = "image/jpeg"
		default:
			ct = "image/png"
		}
	}
	h := make(textproto.MIMEHeader)
	esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(filepath.Base(filename))
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, field, esc))
	h.Set("Content-Type", ct)
	return mw.CreatePart(h)
}

type ioWriter interface {
	Write(p []byte) (int, error)
}
