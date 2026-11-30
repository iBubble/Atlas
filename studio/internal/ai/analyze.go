package ai

import (
	"context"
	"fmt"
	"path/filepath"

	"srvor-studio/internal/pdf"
	"srvor-studio/internal/storage"
)

const maxPagesPerBatch = 8

// AnalyzeResult 保存大模型深度解析输出的分析元数据与设计节点列表。
type AnalyzeResult struct {
	Analysis *storage.DesignAnalysis
	Designs  []storage.DesignNode
}

type parsedAnalysisPayload struct {
	Title         string `json:"title"`
	Author        string `json:"author"`
	ClassInfo     string `json:"class_info"`
	Theme         string `json:"theme"`
	DesignConcept string `json:"design_concept"`
	StyleBible    string `json:"style_bible"`
	OverallPages  []int  `json:"overall_pages"`
	Nodes         []struct {
		Kind           string `json:"kind"`
		Title          string `json:"title"`
		Subtitle       string `json:"subtitle"`
		Description    string `json:"description"`
		PageNums       []int  `json:"page_nums"`
		T2IPrompt      string `json:"t2i_prompt"`
		I2IPrompt      string `json:"i2i_prompt"`
		VideoPrompt    string `json:"video_prompt"`
		DefaultCaption string `json:"default_caption"`
	} `json:"nodes"`
}

// AnalyzePDF 调用 Qwen3.8-27B 对 PDF 页面进行多模态解析；超过 8 页自动分批解析后汇总。
func (c *Client) AnalyzePDF(ctx context.Context, projectDir string, pages []storage.PDFPage, instruction string, onProgress func(pct int, detail string)) (*AnalyzeResult, error) {
	if len(pages) == 0 {
		return nil, fmt.Errorf("当前项目没有可解析的 PDF 页面")
	}

	var finalJSON string
	if len(pages) <= maxPagesPerBatch {
		if onProgress != nil {
			onProgress(25, fmt.Sprintf("正在压缩并解析 %d 页设计图纸…", len(pages)))
		}
		raw, err := c.callAnalyzeBatch(ctx, projectDir, pages, instruction)
		if err != nil {
			return nil, err
		}
		finalJSON = raw
	} else {
		var batchJSONs []string
		totalBatches := (len(pages) + maxPagesPerBatch - 1) / maxPagesPerBatch
		for b := 0; b < totalBatches; b++ {
			start := b * maxPagesPerBatch
			end := min(len(pages), start+maxPagesPerBatch)
			if onProgress != nil {
				pct := 15 + (b*60)/totalBatches
				onProgress(pct, fmt.Sprintf("正在分批解析第 %d/%d 批（第 %d~%d 页）…", b+1, totalBatches, pages[start].PageNum, pages[end-1].PageNum))
			}
			raw, err := c.callAnalyzeBatch(ctx, projectDir, pages[start:end], instruction)
			if err != nil {
				return nil, fmt.Errorf("第 %d 批解析失败: %w", b+1, err)
			}
			batchJSONs = append(batchJSONs, raw)
		}
		if onProgress != nil {
			onProgress(82, "正在汇总各批次解析结果并统一全案风格规范…")
		}
		merged, err := c.callChatText(ctx, analyzeSystemPrompt, buildBatchPrompt(nil, instruction, true, batchJSONs))
		if err != nil {
			return nil, fmt.Errorf("汇总解析结果失败: %w", err)
		}
		finalJSON = merged
	}

	if onProgress != nil {
		onProgress(95, "正在校验并生成设计节点结构…")
	}
	return buildAnalyzeResult(finalJSON, pages)
}

func (c *Client) callAnalyzeBatch(ctx context.Context, projectDir string, pages []storage.PDFPage, instruction string) (string, error) {
	parts := []map[string]any{
		{"type": "text", "text": buildBatchPrompt(pages, instruction, false, nil)},
	}
	maxSide := 1024
	if len(pages) >= 6 {
		maxSide = 896
	}
	for _, p := range pages {
		imgPath := filepath.Join(projectDir, "pages", fmt.Sprintf("page_%03d.png", p.PageNum))
		dataURL, err := pdf.ResizeToJPEGDataURL(imgPath, maxSide, 78)
		if err != nil {
			return "", fmt.Errorf("压缩第 %d 页图片失败: %w", p.PageNum, err)
		}
		parts = append(parts, map[string]any{
			"type":      "image_url",
			"image_url": map[string]string{"url": dataURL},
		})
	}
	return c.sendChatRequest(ctx, []map[string]any{
		{"role": "system", "content": analyzeSystemPrompt},
		{"role": "user", "content": parts},
	})
}

func (c *Client) callChatText(ctx context.Context, system, user string) (string, error) {
	return c.sendChatRequest(ctx, []map[string]any{
		{"role": "system", "content": system},
		{"role": "user", "content": user},
	})
}
