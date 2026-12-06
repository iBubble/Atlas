package server

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"srvor-studio/internal/ai"
	"srvor-studio/internal/editor"
	"srvor-studio/internal/storage"
	"srvor-studio/internal/tasks"
)

func (s *Server) submitImageTask(proj *storage.Project, node storage.DesignNode, req imageGenParams) *tasks.Task {
	engine := strings.TrimSpace(req.Engine)
	if engine != "z_image" && engine != "qwen_edit" {
		engine = "z_image"
	}
	size := firstNonEmpty(req.Size, "1280x720")
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		if engine == "z_image" {
			prompt = firstNonEmpty(node.T2IPrompt, node.Description, node.Title)
		} else {
			prompt = firstNonEmpty(node.I2IPrompt, node.T2IPrompt, node.Description, node.Title)
		}
	}
	steps := req.Steps
	if steps <= 0 {
		if engine == "z_image" {
			steps = 9
		} else {
			steps = 20
		}
	}

	refURLs := req.RefURLs
	if engine == "qwen_edit" && len(refURLs) == 0 {
		if node.RefImageURL != "" {
			refURLs = []string{node.RefImageURL}
		} else if proj.PDF != nil && len(node.PageNums) > 0 {
			for _, p := range proj.PDF.Pages {
				if p.PageNum == node.PageNums[0] {
					refURLs = []string{p.ImageURL}
					break
				}
			}
		}
	}

	return s.tasks.Submit(engine, prompt, map[string]any{
		"project_id":          proj.ID,
		"node_id":             node.ID,
		"num_inference_steps": steps,
	}, s.cfg.ImageTimeout, func(ctx context.Context) (map[string]any, error) {
		var imgBytes []byte
		var err error
		if engine == "z_image" {
			imgBytes, err = s.ai.GenerateZImage(ctx, ai.ZImageRequest{
				Prompt: prompt, Size: size, Steps: steps, Seed: req.Seed,
			})
		} else {
			refs, refErr := s.loadRefFiles(proj.ID, refURLs)
			if refErr != nil {
				return nil, refErr
			}
			imgBytes, err = s.ai.GenerateQwenEdit(ctx, ai.QwenEditRequest{
				Prompt: prompt, Size: size, Steps: steps, Seed: req.Seed, Refs: refs,
			})
		}
		if err != nil {
			return nil, err
		}

		filename := fmt.Sprintf("%s_%s.png", engine, storage.NewID("img"))
		dstPath, err := s.store.SafeMediaPath(proj.ID, filepath.Join("images", filename))
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(dstPath, imgBytes, 0o644); err != nil {
			return nil, fmt.Errorf("写入生成图片失败: %w", err)
		}
		asset := storage.MediaAsset{
			ID:        storage.NewID("ast"),
			URL:       fmt.Sprintf("/media/%s/images/%s", proj.ID, filename),
			Filename:  filename,
			Engine:    engine,
			Prompt:    prompt,
			Seed:      req.Seed,
			Size:      size,
			Steps:     steps,
			RefURLs:   refURLs,
			CreatedAt: time.Now(),
		}
		if _, err := s.store.UpdateProject(proj.ID, func(cur *storage.Project) error {
			for i := range cur.Designs {
				if cur.Designs[i].ID == node.ID {
					cur.Designs[i].Images = append(cur.Designs[i].Images, asset)
					cur.Designs[i].ActiveImageID = asset.ID
					return nil
				}
			}
			return fmt.Errorf("节点 %s 已被删除", node.ID)
		}); err != nil {
			return nil, err
		}
		return map[string]any{"asset": asset}, nil
	})
}

func (s *Server) submitVideoTask(proj *storage.Project, node storage.DesignNode, req videoGenParams) (*tasks.Task, error) {
	firstURL := strings.TrimSpace(req.FirstFrameURL)
	if firstURL == "" {
		firstURL = resolveActiveImageURL(node)
	}
	if firstURL == "" {
		return nil, fmt.Errorf("节点「%s」尚未生成或选定首帧图像", node.Title)
	}
	refURLs := []string{firstURL}
	if last := strings.TrimSpace(req.LastFrameURL); last != "" {
		refURLs = append(refURLs, last)
	}
	refs, err := s.loadRefFiles(proj.ID, refURLs)
	if err != nil {
		return nil, err
	}

	prompt := firstNonEmpty(req.Prompt, node.VideoPrompt, node.Description, node.Title)
	dur := req.Duration
	if dur == 0 {
		dur = 5
	} else if math.IsNaN(dur) || math.IsInf(dur, 0) || dur < 4 || dur > 15 {
		return nil, fmt.Errorf("MiniMax-H3 视频时长必须在 4 至 15 秒之间")
	}
	const fps = 24
	turbo := strings.TrimSpace(req.TurboMode)
	if turbo == "" || turbo == "default" {
		turbo = "none"
	}
	steps := req.Steps
	if turbo == "fl2v_4step" {
		if steps <= 0 || steps == 4 {
			steps = 5
		}
	} else if steps <= 0 {
		steps = 21
	}
	flowShift := req.FlowShift
	if flowShift <= 0 {
		if turbo == "fl2v_4step" {
			flowShift = 6.0
		} else {
			flowShift = 5.0
		}
	}

	t := s.tasks.Submit("video", prompt, map[string]any{
		"project_id":   proj.ID,
		"node_id":      node.ID,
		"duration":     dur,
		"steps":        steps,
		"turbo_mode":   turbo,
		"anti_liquify": req.AntiLiquify,
	}, s.cfg.VideoTimeout, func(ctx context.Context) (map[string]any, error) {
		resp, err := s.ai.GenerateH3Video(ctx, ai.H3VideoRequest{
			Prompt: prompt, Duration: dur, FPS: fps, Steps: steps,
			FlowShift: flowShift, AspectRatio: req.AspectRatio,
			Seed: req.Seed, TurboMode: turbo, AntiLiquify: req.AntiLiquify, Refs: refs,
		})
		if err != nil {
			return nil, err
		}
		filename := fmt.Sprintf("h3_%s.mp4", storage.NewID("vid"))
		dstPath, err := s.store.SafeMediaPath(proj.ID, filepath.Join("videos", filename))
		if err != nil {
			return nil, err
		}
		tmpPath := dstPath + ".raw.mp4"
		if err := os.WriteFile(tmpPath, resp.VideoBytes, 0o644); err != nil {
			return nil, fmt.Errorf("保存生成视频临时文件失败: %w", err)
		}
		if stripErr := editor.StripAudioTrack(ctx, s.cfg.FFmpegBin, tmpPath, dstPath); stripErr == nil {
			_ = os.Remove(tmpPath)
		} else {
			if renErr := os.Rename(tmpPath, dstPath); renErr != nil {
				_ = os.Remove(tmpPath)
				return nil, fmt.Errorf("保存生成视频失败: %w", renErr)
			}
		}
		asset := storage.MediaAsset{
			ID:        storage.NewID("ast"),
			URL:       fmt.Sprintf("/media/%s/videos/%s", proj.ID, filename),
			Filename:  filename,
			Engine:    "h3_video",
			Prompt:    prompt,
			Seed:      req.Seed,
			Duration:  dur,
			FPS:       fps,
			TurboMode: turbo,
			Steps:     steps,
			RefURLs:   refURLs,
			CreatedAt: time.Now(),
		}
		if _, err := s.store.UpdateProject(proj.ID, func(cur *storage.Project) error {
			for i := range cur.Designs {
				if cur.Designs[i].ID == node.ID {
					cur.Designs[i].Videos = append(cur.Designs[i].Videos, asset)
					cur.Designs[i].ActiveVideoID = asset.ID
					return nil
				}
			}
			return fmt.Errorf("节点 %s 已被删除", node.ID)
		}); err != nil {
			return nil, err
		}
		return map[string]any{"asset": asset}, nil
	})
	return t, nil
}

func (s *Server) loadRefFiles(projectID string, urls []string) ([]ai.RefImageFile, error) {
	prefix := "/media/" + projectID + "/"
	out := make([]ai.RefImageFile, 0, len(urls))
	for _, u := range urls {
		cleanURL := strings.SplitN(strings.TrimSpace(u), "?", 2)[0]
		if !strings.HasPrefix(cleanURL, prefix) {
			return nil, fmt.Errorf("非法的参考图地址: %s", u)
		}
		rel := strings.TrimPrefix(cleanURL, prefix)
		full, err := s.store.SafeMediaPath(projectID, rel)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, fmt.Errorf("读取参考图失败: %w", err)
		}
		out = append(out, ai.RefImageFile{Filename: filepath.Base(full), Data: data})
	}
	return out, nil
}

func resolveActiveImageURL(node storage.DesignNode) string {
	for _, img := range node.Images {
		if img.ID == node.ActiveImageID {
			return img.URL
		}
	}
	if len(node.Images) > 0 {
		return node.Images[len(node.Images)-1].URL
	}
	return node.RefImageURL
}
