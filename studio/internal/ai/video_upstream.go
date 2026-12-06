package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	// h3VideoPollInterval 控制轮询上游异步视频状态的间隔（测试可覆盖）。
	h3VideoPollInterval = 2 * time.Second
	// h3VideoPollTimeout 控制单次轮询与删除请求超时。
	h3VideoPollTimeout = 30 * time.Second
	// h3VideoMaxTransientErrs 控制轮询遇到连续瞬态错误时的最大容错次数。
	h3VideoMaxTransientErrs = 10
)

type h3VideoJob struct {
	ID             string   `json:"id"`
	Status         string   `json:"status"`
	InferenceTimeS *float64 `json:"inference_time_s"`
	PeakMemoryMB   *float64 `json:"peak_memory_mb"`
	Error          *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Detail string `json:"detail"`
}

func submitAndAwaitH3Video(ctx context.Context, client *http.Client, baseURL, contentType string, formBody []byte) (*H3VideoResponse, error) {
	baseURL = strings.TrimRight(baseURL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/videos", bytes.NewReader(formBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 MiniMax-H3 视频服务: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		_ = resp.Body.Close()
		return submitSyncH3Video(ctx, client, baseURL, contentType, formBody)
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode == http.StatusOK && (strings.Contains(ct, "video/") || strings.Contains(ct, "application/octet-stream")) {
		defer resp.Body.Close()
		return readH3VideoStreamResponse(resp)
	}

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, fmt.Errorf("读取异步视频提交响应失败: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s", readUpstreamError(bytes.NewReader(raw), resp.StatusCode))
	}

	var job h3VideoJob
	if err := json.Unmarshal(raw, &job); err != nil || strings.TrimSpace(job.ID) == "" {
		return nil, fmt.Errorf("解析 MiniMax-H3 异步视频响应失败")
	}
	if strings.EqualFold(job.Status, "failed") {
		msg := extractH3JobError(job, raw, resp.StatusCode)
		deleteH3Video(client, baseURL, job.ID)
		return nil, fmt.Errorf("%s", msg)
	}

	finalJob := job
	if !strings.EqualFold(job.Status, "completed") {
		polled, err := pollH3VideoJob(ctx, client, baseURL, job.ID)
		if err != nil {
			return nil, err
		}
		finalJob = polled
	}

	data, err := downloadH3Video(ctx, client, baseURL, job.ID)
	deleteH3Video(client, baseURL, job.ID)
	if err != nil {
		return nil, err
	}

	res := &H3VideoResponse{VideoBytes: data}
	if finalJob.InferenceTimeS != nil && *finalJob.InferenceTimeS > 0 {
		res.InferenceTimeS = fmt.Sprintf("%.3f", *finalJob.InferenceTimeS)
	}
	if finalJob.PeakMemoryMB != nil && *finalJob.PeakMemoryMB > 0 {
		res.PeakMemoryMB = fmt.Sprintf("%.3f", *finalJob.PeakMemoryMB)
	}
	return res, nil
}

func pollH3VideoJob(ctx context.Context, client *http.Client, baseURL, jobID string) (h3VideoJob, error) {
	statusURL := baseURL + "/v1/videos/" + url.PathEscape(jobID)
	consecutiveErrs := 0

	for {
		timer := time.NewTimer(h3VideoPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			deleteH3Video(client, baseURL, jobID)
			return h3VideoJob{}, ctx.Err()
		case <-timer.C:
		}

		pollCtx, cancel := context.WithTimeout(ctx, h3VideoPollTimeout)
		req, err := http.NewRequestWithContext(pollCtx, http.MethodGet, statusURL, nil)
		if err != nil {
			cancel()
			return h3VideoJob{}, err
		}
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			if ctx.Err() != nil {
				deleteH3Video(client, baseURL, jobID)
				return h3VideoJob{}, ctx.Err()
			}
			consecutiveErrs++
			if consecutiveErrs >= h3VideoMaxTransientErrs {
				return h3VideoJob{}, fmt.Errorf("连续 %d 次轮询 MiniMax-H3 视频状态失败: %w", consecutiveErrs, err)
			}
			continue
		}

		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		cancel()
		if readErr != nil {
			consecutiveErrs++
			if consecutiveErrs >= h3VideoMaxTransientErrs {
				return h3VideoJob{}, fmt.Errorf("读取 MiniMax-H3 视频状态失败: %w", readErr)
			}
			continue
		}

		var pollJob h3VideoJob
		if json.Unmarshal(raw, &pollJob) == nil && pollJob.Status != "" {
			if strings.EqualFold(pollJob.Status, "failed") {
				msg := extractH3JobError(pollJob, raw, resp.StatusCode)
				deleteH3Video(client, baseURL, jobID)
				return h3VideoJob{}, fmt.Errorf("%s", msg)
			}
			if strings.EqualFold(pollJob.Status, "completed") {
				return pollJob, nil
			}
		}

		if resp.StatusCode == http.StatusNotFound {
			return h3VideoJob{}, fmt.Errorf("上游视频任务 %s 不存在或服务端已重启", jobID)
		}
		if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
			consecutiveErrs++
			if consecutiveErrs >= h3VideoMaxTransientErrs {
				return h3VideoJob{}, fmt.Errorf("%s", readUpstreamError(bytes.NewReader(raw), resp.StatusCode))
			}
			continue
		}
		if resp.StatusCode >= 400 {
			return h3VideoJob{}, fmt.Errorf("%s", readUpstreamError(bytes.NewReader(raw), resp.StatusCode))
		}
		consecutiveErrs = 0
	}
}

func downloadH3Video(ctx context.Context, client *http.Client, baseURL, jobID string) ([]byte, error) {
	contentURL := baseURL + "/v1/videos/" + url.PathEscape(jobID) + "/content"
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, contentURL, nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = fmt.Errorf("下载异步视频成片失败: %w", err)
			continue
		}
		if resp.StatusCode == http.StatusOK {
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, 512<<20))
			_ = resp.Body.Close()
			if readErr != nil {
				if errors.Is(readErr, context.Canceled) || ctx.Err() != nil {
					return nil, ctx.Err()
				}
				lastErr = fmt.Errorf("读取视频响应失败: %w", readErr)
				continue
			}
			if len(data) == 0 {
				return nil, fmt.Errorf("MiniMax-H3 返回空视频数据")
			}
			return data, nil
		}

		errMsg := readUpstreamError(resp.Body, resp.StatusCode)
		_ = resp.Body.Close()
		lastErr = fmt.Errorf("%s", errMsg)
		if resp.StatusCode < 500 {
			return nil, lastErr
		}
	}
	return nil, lastErr
}

func submitSyncH3Video(ctx context.Context, client *http.Client, baseURL, contentType string, formBody []byte) (*H3VideoResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/videos/sync", bytes.NewReader(formBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 MiniMax-H3 视频服务: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", readUpstreamError(resp.Body, resp.StatusCode))
	}
	return readH3VideoStreamResponse(resp)
}

func readH3VideoStreamResponse(resp *http.Response) (*H3VideoResponse, error) {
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

func deleteH3Video(client *http.Client, baseURL, videoID string) {
	if strings.TrimSpace(videoID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, baseURL+"/v1/videos/"+url.PathEscape(videoID), nil)
	if err != nil {
		return
	}
	shortClient := &http.Client{
		Timeout:   10 * time.Second,
		Transport: client.Transport,
	}
	resp, err := shortClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func extractH3JobError(job h3VideoJob, raw []byte, statusCode int) string {
	if job.Error != nil && strings.TrimSpace(job.Error.Message) != "" {
		return fmt.Sprintf("上游服务异常 (HTTP %d): %s", statusCode, strings.TrimSpace(job.Error.Message))
	}
	if strings.TrimSpace(job.Detail) != "" {
		return fmt.Sprintf("上游服务异常 (HTTP %d): %s", statusCode, strings.TrimSpace(job.Detail))
	}
	return readUpstreamError(bytes.NewReader(raw), statusCode)
}
