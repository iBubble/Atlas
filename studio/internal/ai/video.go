package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
)

// H3VideoRequest 表示 MiniMax-H3-Video 图生视频任务参数。
type H3VideoRequest struct {
	Prompt      string
	Duration    float64
	FPS         int
	Steps       int
	FlowShift   float64
	AspectRatio string
	Seed        int64
	TurboMode   string // "" | "none" | "fl2v_4step"
	Refs        []RefImageFile
}

// H3VideoResponse 保存生成的 MP4 字节与服务端性能指标。
type H3VideoResponse struct {
	VideoBytes     []byte
	InferenceTimeS string
	PeakMemoryMB   string
}

// GenerateH3Video 调用 MiniMax-H3 (:29102/v1/videos/sync) 执行首帧/首尾帧图生视频。
func (c *Client) GenerateH3Video(ctx context.Context, in H3VideoRequest) (*H3VideoResponse, error) {
	if len(in.Refs) == 0 {
		return nil, fmt.Errorf("图生视频至少需要 1 张首帧参考图")
	}
	fps := in.FPS
	if fps <= 0 {
		fps = 24
	}
	dur := in.Duration
	if dur <= 0 {
		dur = 5
	}
	flowShift := in.FlowShift
	if flowShift <= 0 {
		if in.TurboMode == "fl2v_4step" {
			flowShift = 6.0
		} else {
			flowShift = 5.0
		}
	}
	aspect := strings.TrimSpace(in.AspectRatio)
	if aspect == "" {
		aspect = "16:9"
	}
	steps := in.Steps
	if in.TurboMode == "fl2v_4step" {
		if steps <= 0 || steps == 4 {
			steps = 5
		}
	} else if steps <= 0 {
		steps = 21
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("prompt", in.Prompt)
	_ = mw.WriteField("fps", strconv.Itoa(fps))
	_ = mw.WriteField("num_inference_steps", strconv.Itoa(steps))
	_ = mw.WriteField("flow_shift", strconv.FormatFloat(flowShift, 'f', -1, 64))
	_ = mw.WriteField("aspect_ratio", aspect)
	if in.Seed > 0 {
		_ = mw.WriteField("seed", strconv.FormatInt(in.Seed, 10))
	}

	extra := map[string]any{
		"task":             "fl2va",
		"duration":         dur,
		"audio_flow_shift": 3,
	}
	if in.TurboMode == "fl2v_4step" {
		loraJSON, _ := json.Marshal(map[string]string{
			"name":       "turbo4",
			"local_path": c.TurboFL2VPath,
		})
		_ = mw.WriteField("lora", string(loraJSON))
	} else {
		extra["sampler_mode"] = "res_multistep"
	}
	if len(in.Refs) >= 2 {
		extra["frame_indices"] = []int{0, -1}
		in.Refs = in.Refs[:2]
	}
	extraJSON, _ := json.Marshal(extra)
	_ = mw.WriteField("extra_params", string(extraJSON))

	field := "input_reference"
	if len(in.Refs) > 1 {
		field = "input_references"
	}
	for _, rf := range in.Refs {
		part, err := createImagePart(mw, field, rf.Filename, rf.Data)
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

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.VideoBaseURL+"/v1/videos/sync", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 MiniMax-H3 视频服务: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", readUpstreamError(resp.Body, resp.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 512<<20))
	if err != nil {
		return nil, fmt.Errorf("读取视频响应失败: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("MiniMax-H3 返回空视频数据")
	}
	return &H3VideoResponse{
		VideoBytes:     data,
		InferenceTimeS: resp.Header.Get("X-Inference-Time-S"),
		PeakMemoryMB:   resp.Header.Get("X-Peak-Memory-MB"),
	}, nil
}
