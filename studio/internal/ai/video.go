package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"mime/multipart"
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
	AntiLiquify bool
	Refs        []RefImageFile
}

// H3VideoResponse 保存生成的 MP4 字节与服务端性能指标。
type H3VideoResponse struct {
	VideoBytes     []byte
	InferenceTimeS string
	PeakMemoryMB   string
}

// GenerateH3Video 通过 MiniMax-H3 原生异步接口 (:29102/v1/videos，必要时回退 /v1/videos/sync) 执行首帧/首尾帧图生视频。
func (c *Client) GenerateH3Video(ctx context.Context, in H3VideoRequest) (*H3VideoResponse, error) {
	if len(in.Refs) == 0 {
		return nil, fmt.Errorf("图生视频至少需要 1 张首帧参考图")
	}
	const fps = 24
	dur := in.Duration
	if dur == 0 {
		dur = 5
	}
	if math.IsNaN(dur) || math.IsInf(dur, 0) || dur < 4 || dur > 15 {
		return nil, fmt.Errorf("MiniMax-H3 视频时长必须在 4 至 15 秒之间，当前: %.2f", dur)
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
	if in.AntiLiquify {
		extra["anti_liquify"] = true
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

	return submitAndAwaitH3Video(ctx, c.HTTPClient, c.VideoBaseURL, mw.FormDataContentType(), buf.Bytes())
}
