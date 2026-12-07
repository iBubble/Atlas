package proxy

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
	// videoAsyncPollInterval 控制轮询上游异步视频状态的间隔（测试可覆盖）。
	videoAsyncPollInterval = 2 * time.Second
	// videoAsyncPollTimeout 控制单次轮询与删除请求超时。
	videoAsyncPollTimeout = 30 * time.Second
	// videoAsyncMaxTransientErrs 控制轮询遇到连续瞬态错误时的最大容错次数。
	videoAsyncMaxTransientErrs = 10
)

type upstreamVideoResult struct {
	VideoBytes     []byte
	InferenceTimeS string
	PeakMemoryMB   string
	RequestID      string
}

type upstreamVideoJob struct {
	ID             string   `json:"id"`
	Status         string   `json:"status"`
	Progress       int      `json:"progress"`
	InferenceTimeS *float64 `json:"inference_time_s"`
	PeakMemoryMB   *float64 `json:"peak_memory_mb"`
	Error          *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Detail string `json:"detail"`
}

// submitAndAwaitVideo 优先调用上游原生异步接口 POST /v1/videos，避开同步接口的固定 504 超时限制；
// 当上游仅支持 /v1/videos/sync（返回 404/405）时自动回退同步接口。
func submitAndAwaitVideo(ctx context.Context, client *http.Client, baseURL, contentType string, formBody []byte) (upstreamVideoResult, error) {
	baseURL = strings.TrimRight(baseURL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/videos", bytes.NewReader(formBody))
	if err != nil {
		return upstreamVideoResult{}, err
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := client.Do(req)
	if err != nil {
		return upstreamVideoResult{}, fmt.Errorf("无法连接 MiniMax-H3 视频服务（可能正在部署或离线）: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		_ = resp.Body.Close()
		return submitSyncVideo(ctx, client, baseURL, contentType, formBody)
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode == http.StatusOK && (strings.Contains(ct, "video/") || strings.Contains(ct, "application/octet-stream")) {
		defer resp.Body.Close()
		return readVideoStreamResponse(resp)
	}

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return upstreamVideoResult{}, fmt.Errorf("读取异步视频提交响应失败: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return upstreamVideoResult{}, fmt.Errorf("%s", readUpstreamError(bytes.NewReader(raw), resp.StatusCode))
	}

	var job upstreamVideoJob
	if err := json.Unmarshal(raw, &job); err != nil || strings.TrimSpace(job.ID) == "" {
		return upstreamVideoResult{}, fmt.Errorf("解析上游异步视频任务响应失败")
	}
	if strings.EqualFold(job.Status, "failed") {
		msg := extractVideoJobError(job, raw, resp.StatusCode)
		deleteUpstreamVideo(client, baseURL, job.ID)
		return upstreamVideoResult{}, fmt.Errorf("%s", msg)
	}

	finalJob := job
	if !strings.EqualFold(job.Status, "completed") {
		polled, err := pollUpstreamVideoJob(ctx, client, baseURL, job.ID)
		if err != nil {
			return upstreamVideoResult{}, err
		}
		finalJob = polled
	}

	videoBytes, err := downloadUpstreamVideo(ctx, client, baseURL, job.ID)
	deleteUpstreamVideo(client, baseURL, job.ID)
	if err != nil {
		return upstreamVideoResult{}, err
	}
	return buildUpstreamVideoResult(job.ID, finalJob, videoBytes), nil
}

// awaitExistingUpstreamVideo 接管已提交给上游 MiniMax-H3 的异步视频任务，轮询直至完成并下载成片与清理上游缓存。
func awaitExistingUpstreamVideo(ctx context.Context, client *http.Client, baseURL, jobID string) (upstreamVideoResult, error) {
	baseURL = strings.TrimRight(baseURL, "/")
	jobID = strings.TrimSpace(jobID)
	if jobID == "" {
		return upstreamVideoResult{}, fmt.Errorf("上游视频任务 ID 为空")
	}

	probeCtx, cancel := context.WithTimeout(ctx, videoAsyncPollTimeout)
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, baseURL+"/v1/videos/"+url.PathEscape(jobID), nil)
	if err != nil {
		cancel()
		return upstreamVideoResult{}, err
	}
	resp, err := client.Do(req)
	var finalJob upstreamVideoJob
	if err == nil {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		cancel()
		if readErr == nil {
			if resp.StatusCode == http.StatusNotFound {
				return upstreamVideoResult{}, fmt.Errorf("上游视频任务 %s 不存在或服务端已重启", jobID)
			}
			_ = json.Unmarshal(raw, &finalJob)
			if strings.EqualFold(finalJob.Status, "failed") {
				msg := extractVideoJobError(finalJob, raw, resp.StatusCode)
				deleteUpstreamVideo(client, baseURL, jobID)
				return upstreamVideoResult{}, fmt.Errorf("%s", msg)
			}
		}
	} else {
		cancel()
		if ctx.Err() != nil {
			deleteUpstreamVideo(client, baseURL, jobID)
			return upstreamVideoResult{}, ctx.Err()
		}
	}

	if !strings.EqualFold(finalJob.Status, "completed") {
		polled, err := pollUpstreamVideoJob(ctx, client, baseURL, jobID)
		if err != nil {
			return upstreamVideoResult{}, err
		}
		finalJob = polled
	}

	videoBytes, err := downloadUpstreamVideo(ctx, client, baseURL, jobID)
	deleteUpstreamVideo(client, baseURL, jobID)
	if err != nil {
		return upstreamVideoResult{}, err
	}
	return buildUpstreamVideoResult(jobID, finalJob, videoBytes), nil
}

func buildUpstreamVideoResult(jobID string, finalJob upstreamVideoJob, videoBytes []byte) upstreamVideoResult {
	out := upstreamVideoResult{
		VideoBytes: videoBytes,
		RequestID:  jobID,
	}
	if finalJob.InferenceTimeS != nil && *finalJob.InferenceTimeS > 0 {
		out.InferenceTimeS = fmt.Sprintf("%.3f", *finalJob.InferenceTimeS)
	}
	if finalJob.PeakMemoryMB != nil && *finalJob.PeakMemoryMB > 0 {
		out.PeakMemoryMB = fmt.Sprintf("%.3f", *finalJob.PeakMemoryMB)
	}
	return out
}

func pollUpstreamVideoJob(ctx context.Context, client *http.Client, baseURL, jobID string) (upstreamVideoJob, error) {
	statusURL := baseURL + "/v1/videos/" + url.PathEscape(jobID)
	consecutiveErrs := 0

	for {
		timer := time.NewTimer(videoAsyncPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			deleteUpstreamVideo(client, baseURL, jobID)
			return upstreamVideoJob{}, ctx.Err()
		case <-timer.C:
		}

		pollCtx, cancel := context.WithTimeout(ctx, videoAsyncPollTimeout)
		req, err := http.NewRequestWithContext(pollCtx, http.MethodGet, statusURL, nil)
		if err != nil {
			cancel()
			return upstreamVideoJob{}, err
		}
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			if ctx.Err() != nil {
				deleteUpstreamVideo(client, baseURL, jobID)
				return upstreamVideoJob{}, ctx.Err()
			}
			consecutiveErrs++
			if consecutiveErrs >= videoAsyncMaxTransientErrs {
				return upstreamVideoJob{}, fmt.Errorf("连续 %d 次轮询上游视频状态失败: %w", consecutiveErrs, err)
			}
			continue
		}

		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		cancel()
		if readErr != nil {
			consecutiveErrs++
			if consecutiveErrs >= videoAsyncMaxTransientErrs {
				return upstreamVideoJob{}, fmt.Errorf("读取上游视频状态失败: %w", readErr)
			}
			continue
		}

		var pollJob upstreamVideoJob
		if json.Unmarshal(raw, &pollJob) == nil && pollJob.Status != "" {
			if strings.EqualFold(pollJob.Status, "failed") {
				msg := extractVideoJobError(pollJob, raw, resp.StatusCode)
				deleteUpstreamVideo(client, baseURL, jobID)
				return upstreamVideoJob{}, fmt.Errorf("%s", msg)
			}
			if strings.EqualFold(pollJob.Status, "completed") {
				return pollJob, nil
			}
		}

		if resp.StatusCode == http.StatusNotFound {
			return upstreamVideoJob{}, fmt.Errorf("上游视频任务 %s 不存在或服务端已重启", jobID)
		}
		if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
			consecutiveErrs++
			if consecutiveErrs >= videoAsyncMaxTransientErrs {
				return upstreamVideoJob{}, fmt.Errorf("%s", readUpstreamError(bytes.NewReader(raw), resp.StatusCode))
			}
			continue
		}
		if resp.StatusCode >= 400 {
			return upstreamVideoJob{}, fmt.Errorf("%s", readUpstreamError(bytes.NewReader(raw), resp.StatusCode))
		}
		consecutiveErrs = 0
	}
}

func downloadUpstreamVideo(ctx context.Context, client *http.Client, baseURL, jobID string) ([]byte, error) {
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
			videoBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 512<<20))
			_ = resp.Body.Close()
			if readErr != nil {
				if errors.Is(readErr, context.Canceled) || ctx.Err() != nil {
					return nil, ctx.Err()
				}
				lastErr = fmt.Errorf("读取视频响应流失败: %w", readErr)
				continue
			}
			if len(videoBytes) == 0 {
				return nil, fmt.Errorf("上游返回空视频数据")
			}
			return videoBytes, nil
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

func submitSyncVideo(ctx context.Context, client *http.Client, baseURL, contentType string, formBody []byte) (upstreamVideoResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/videos/sync", bytes.NewReader(formBody))
	if err != nil {
		return upstreamVideoResult{}, err
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := client.Do(req)
	if err != nil {
		return upstreamVideoResult{}, fmt.Errorf("无法连接 MiniMax-H3 视频服务（可能正在部署或离线）: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return upstreamVideoResult{}, fmt.Errorf("%s", readUpstreamError(resp.Body, resp.StatusCode))
	}
	return readVideoStreamResponse(resp)
}

func readVideoStreamResponse(resp *http.Response) (upstreamVideoResult, error) {
	videoBytes, err := io.ReadAll(io.LimitReader(resp.Body, 512<<20))
	if err != nil {
		return upstreamVideoResult{}, fmt.Errorf("读取视频响应流失败: %w", err)
	}
	if len(videoBytes) == 0 {
		return upstreamVideoResult{}, fmt.Errorf("上游返回空视频数据")
	}
	return upstreamVideoResult{
		VideoBytes:     videoBytes,
		InferenceTimeS: resp.Header.Get("X-Inference-Time-S"),
		PeakMemoryMB:   resp.Header.Get("X-Peak-Memory-MB"),
		RequestID:      resp.Header.Get("X-Request-Id"),
	}, nil
}

func deleteUpstreamVideo(client *http.Client, baseURL, videoID string) {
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

func extractVideoJobError(job upstreamVideoJob, raw []byte, statusCode int) string {
	if job.Error != nil && strings.TrimSpace(job.Error.Message) != "" {
		return fmt.Sprintf("上游错误 (HTTP %d): %s", statusCode, strings.TrimSpace(job.Error.Message))
	}
	if strings.TrimSpace(job.Detail) != "" {
		return fmt.Sprintf("上游错误 (HTTP %d): %s", statusCode, strings.TrimSpace(job.Detail))
	}
	return readUpstreamError(bytes.NewReader(raw), statusCode)
}

var musicNPU7PollInterval = 2 * time.Second

func probeMusicNPU7Active(ctx context.Context, client *http.Client, musicBaseURL string) bool {
	base := strings.TrimRight(strings.TrimSpace(musicBaseURL), "/")
	if base == "" {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, base+"/v1/status", nil)
	if err != nil {
		return false
	}
	shortClient := &http.Client{Timeout: 1500 * time.Millisecond}
	if client != nil && client.Transport != nil {
		shortClient.Transport = client.Transport
	}
	resp, err := shortClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var st struct {
		NPU7Active bool `json:"npu7_active"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&st); err != nil {
		return false
	}
	return st.NPU7Active
}

// waitForMusicNPU7Idle 探测开放网关外部音乐任务是否正在占用 NPU 7；仅当 npu7_active=true 时轮询等待。
func waitForMusicNPU7Idle(ctx context.Context, client *http.Client, musicBaseURL string, onWait func()) error {
	if strings.TrimSpace(musicBaseURL) == "" || !probeMusicNPU7Active(ctx, client, musicBaseURL) {
		return nil
	}
	if onWait != nil {
		onWait()
	}
	ticker := time.NewTicker(musicNPU7PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if !probeMusicNPU7Active(ctx, client, musicBaseURL) {
				return nil
			}
		}
	}
}
