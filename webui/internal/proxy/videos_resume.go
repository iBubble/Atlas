package proxy

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"strings"
	"time"

	"srvor-webui/internal/tasks"
)

// ResumableVideoJob 描述重启时需由新版 WebUI 接管轮询并归档的上游异步视频任务。
type ResumableVideoJob struct {
	TaskType        string         `json:"task_type"`
	Prompt          string         `json:"prompt"`
	UpstreamJobID   string         `json:"upstream_job_id"`
	LipSync         bool           `json:"lip_sync,omitempty"`
	SubtitleEnabled bool           `json:"subtitle_enabled"`
	SubtitleLangs   []string       `json:"subtitle_langs"`
	Params          map[string]any `json:"params,omitempty"`
}

// ResumeFromFile 读取断点接管文件并重新入队接管上游异步视频任务，读取后立即删除文件防重复执行。
func (p *VideoProxy) ResumeFromFile(path string) int {
	path = strings.TrimSpace(path)
	if path == "" || p == nil || p.tasks == nil {
		return 0
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[WARN] read resume video jobs %s failed: %v", path, err)
		}
		return 0
	}
	var jobs []ResumableVideoJob
	if err := json.Unmarshal(raw, &jobs); err != nil {
		log.Printf("[WARN] parse resume video jobs %s failed: %v", path, err)
		return 0
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		log.Printf("[WARN] remove resume video jobs %s failed: %v", path, err)
	}

	resumed := 0
	for _, job := range jobs {
		upID := strings.TrimSpace(job.UpstreamJobID)
		if upID == "" {
			continue
		}
		prompt := strings.TrimSpace(job.Prompt)
		params := make(map[string]any, len(job.Params)+1)
		for k, v := range job.Params {
			params[k] = v
		}
		if prompt == "" {
			if op, ok := params["original_prompt"].(string); ok {
				prompt = strings.TrimSpace(op)
			}
		}
		taskType := strings.TrimSpace(job.TaskType)
		if taskType == "" {
			if tt, ok := params["task"].(string); ok && strings.TrimSpace(tt) != "" {
				taskType = strings.TrimSpace(tt)
			} else {
				taskType = "ref2va"
			}
		}
		subEnabled := job.SubtitleEnabled
		lipSync := job.LipSync
		subLangs := append([]string(nil), job.SubtitleLangs...)

		p.tasks.Submit("video", prompt, params, p.timeout, func(ctx context.Context) (map[string]any, error) {
			started := time.Now()
			taskID := tasks.TaskIDFromContext(ctx)
			upRes, err := awaitExistingUpstreamVideo(ctx, p.client, p.baseURL, upID)
			if err != nil {
				return nil, err
			}
			extraMeta := map[string]any{
				"original_prompt":  prompt,
				"resumed_upstream": upID,
			}
			return p.finalizeVideoResult(ctx, taskID, started, taskType, prompt, lipSync, subEnabled, subLangs, params, extraMeta, upRes)
		})
		resumed++
	}
	return resumed
}
