package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"srvor-studio/internal/storage"
)

func (c *Client) sendChatRequest(ctx context.Context, messages []map[string]any) (string, error) {
	body := map[string]any{
		"model":       "qwen3.8-27b",
		"messages":    messages,
		"temperature": 0.2,
		"max_tokens":  4096,
		"stream":      false,
		"chat_template_kwargs": map[string]any{
			"enable_thinking": false,
		},
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.LLMBaseURL+"/v1/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("无法连接 Qwen3.8-27B 多模态服务: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s", readUpstreamError(resp.Body, resp.StatusCode))
	}

	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("解析 Qwen3.8 响应 JSON 失败: %w", err)
	}
	if len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
		return "", fmt.Errorf("Qwen3.8 返回空内容")
	}
	return ExtractJSON(out.Choices[0].Message.Content)
}

func buildAnalyzeResult(jsonStr string, pages []storage.PDFPage) (*AnalyzeResult, error) {
	var parsed parsedAnalysisPayload
	if err := json.Unmarshal([]byte(jsonStr), &parsed); err != nil {
		return nil, fmt.Errorf("解析设计结构 JSON 失败: %w", err)
	}

	pageURL := make(map[int]string, len(pages))
	for _, p := range pages {
		pageURL[p.PageNum] = p.ImageURL
	}

	nodes := make([]storage.DesignNode, 0, len(parsed.Nodes))
	hasOverview := false
	for i, n := range parsed.Nodes {
		kind := strings.ToLower(strings.TrimSpace(n.Kind))
		if kind != "overview" {
			kind = "detail"
		} else {
			if hasOverview {
				kind = "detail"
			}
			hasOverview = true
		}

		vPrompt := strings.TrimRight(strings.TrimSpace(n.VideoPrompt), "。.,，;； ")
		if vPrompt != "" && !strings.HasSuffix(vPrompt, "无文字、无水印、无人物") && !strings.Contains(vPrompt, "无文字、无水印、无人物") {
			vPrompt += "，无文字、无水印、无人物"
		}

		refURL := ""
		for _, pn := range n.PageNums {
			if u, ok := pageURL[pn]; ok {
				refURL = u
				break
			}
		}
		if refURL == "" && len(pages) > 0 {
			refURL = pages[0].ImageURL
		}

		nodes = append(nodes, storage.DesignNode{
			ID:             storage.NewID("node"),
			Kind:           kind,
			Title:          strings.TrimSpace(n.Title),
			Subtitle:       strings.TrimSpace(n.Subtitle),
			Description:    strings.TrimSpace(n.Description),
			PageNums:       n.PageNums,
			Order:          i + 1,
			RefImageURL:    refURL,
			T2IPrompt:      strings.TrimSpace(n.T2IPrompt),
			I2IPrompt:      strings.TrimSpace(n.I2IPrompt),
			VideoPrompt:    vPrompt,
			DefaultCaption: strings.TrimSpace(n.DefaultCaption),
			Images:         []storage.MediaAsset{},
			Videos:         []storage.MediaAsset{},
		})
	}
	if len(nodes) > 0 && !hasOverview {
		nodes[0].Kind = "overview"
	}

	return &AnalyzeResult{
		Analysis: &storage.DesignAnalysis{
			Title:         strings.TrimSpace(parsed.Title),
			Author:        strings.TrimSpace(parsed.Author),
			ClassInfo:     strings.TrimSpace(parsed.ClassInfo),
			Theme:         strings.TrimSpace(parsed.Theme),
			DesignConcept: strings.TrimSpace(parsed.DesignConcept),
			StyleBible:    strings.TrimSpace(parsed.StyleBible),
			OverallPages:  parsed.OverallPages,
			RawSummary:    jsonStr,
			AnalyzedAt:    time.Now(),
		},
		Designs: nodes,
	}, nil
}
