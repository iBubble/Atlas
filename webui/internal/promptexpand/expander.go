package promptexpand

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	DefaultModel         = "qwen3.8-27b"
	expandRequestTimeout = 30 * time.Second
	modelCacheTTL        = 60 * time.Second
)

var (
	thinkTagRe     = regexp.MustCompile(`(?is)<think>.*?</think>`)
	promptPrefixRe = regexp.MustCompile(`(?i)^\s*(?:\*\*)?(?:(?:revised|expanded)\s*)?prompt(?:\*\*)?\s*[:：]\s*(?:\*\*)?\s*|^\s*(?:\*\*)?(?:(?:扩写|优化|润色|中文|最终|完整)?(?:后的|后)?(?:中文)?(?:提示词|画面描述|描述词))(?:\*\*)?\s*[:：]\s*(?:\*\*)?\s*`)
)

// Expander uses local Qwen3.8-27B to rewrite brief prompts into MiniMax-H3 revised_prompt style English.
type Expander struct {
	llmBaseURL string
	client     *http.Client

	mu          sync.Mutex
	cachedModel string
	cachedAt    time.Time
}

// New creates a prompt Expander targeting the local OpenAI-compatible LLM base URL.
func New(llmBaseURL string) *Expander {
	return &Expander{
		llmBaseURL: strings.TrimRight(strings.TrimSpace(llmBaseURL), "/"),
		client:     &http.Client{Timeout: expandRequestTimeout},
	}
}

// RandomSeed returns a cryptographically random positive int64 seed in [1, 2147483647].
func RandomSeed() int64 {
	n, err := rand.Int(rand.Reader, big.NewInt(2147483647))
	if err != nil {
		return (time.Now().UnixNano() % 2147483646) + 1
	}
	return n.Int64() + 1
}

// NeedsAutoExpand returns true if prompt contains non-ASCII chars (e.g. Chinese) or has fewer than 25 words.
func NeedsAutoExpand(prompt string) bool {
	s := strings.TrimSpace(prompt)
	if s == "" {
		return false
	}
	for _, r := range s {
		if r > 127 {
			return true
		}
	}
	return len(strings.Fields(s)) < 25
}

// Expand transforms a user prompt into a 150-250 word cohesive English scene description.
func (e *Expander) Expand(ctx context.Context, prompt, mode string, refCount int) (string, int64, error) {
	started := time.Now()
	cleanInput := strings.TrimSpace(prompt)
	if cleanInput == "" {
		return "", 0, fmt.Errorf("提示词不能为空")
	}
	if e.llmBaseURL == "" {
		return "", 0, fmt.Errorf("未配置 LLM 服务地址")
	}

	reqCtx, cancel := context.WithTimeout(ctx, expandRequestTimeout)
	defer cancel()

	model := e.detectModel(reqCtx)
	payload := map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": BuildSystemPrompt(mode, refCount)},
			{"role": "user", "content": cleanInput},
		},
		"temperature": 0.6,
		"max_tokens":  512,
		"stream":      false,
		"chat_template_kwargs": map[string]any{
			"enable_thinking": false,
		},
	}
	bodyBytes, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, e.llmBaseURL+"/v1/chat/completions", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", time.Since(started).Milliseconds(), err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := e.client.Do(req)
	if err != nil {
		return "", time.Since(started).Milliseconds(), fmt.Errorf("无法连接 Qwen3.8 扩写服务: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", time.Since(started).Milliseconds(), fmt.Errorf("Qwen3.8 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", time.Since(started).Milliseconds(), fmt.Errorf("解析扩写响应失败: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", time.Since(started).Milliseconds(), fmt.Errorf("Qwen3.8 未返回有效扩写结果")
	}

	expanded := CleanPrompt(out.Choices[0].Message.Content)
	if expanded == "" {
		return "", time.Since(started).Milliseconds(), fmt.Errorf("Qwen3.8 返回空扩写文本")
	}
	return expanded, time.Since(started).Milliseconds(), nil
}

// HandleExpand serves POST /api/prompt/expand under WebUI authentication.
func (e *Expander) HandleExpand(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "仅支持 POST 方法"})
		return
	}
	var reqBody struct {
		Prompt   string `json:"prompt"`
		Mode     string `json:"mode"`
		RefCount int    `json:"ref_count"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&reqBody); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "无效的 JSON 请求体"})
		return
	}
	if strings.TrimSpace(reqBody.Prompt) == "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "请输入需要扩写的提示词 (prompt)"})
		return
	}
	expanded, elapsedMS, err := e.Expand(r.Context(), reqBody.Prompt, reqBody.Mode, reqBody.RefCount)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"expanded_prompt": expanded,
		"elapsed_ms":      elapsedMS,
	})
}

func (e *Expander) detectModel(ctx context.Context) string {
	e.mu.Lock()
	if e.cachedModel != "" && time.Since(e.cachedAt) < modelCacheTTL {
		m := e.cachedModel
		e.mu.Unlock()
		return m
	}
	e.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, e.llmBaseURL+"/v1/models", nil)
	if err == nil {
		if resp, err := e.client.Do(req); err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var out struct {
					Data []struct {
						ID string `json:"id"`
					} `json:"data"`
				}
				if json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&out) == nil && len(out.Data) > 0 && strings.TrimSpace(out.Data[0].ID) != "" {
					m := strings.TrimSpace(out.Data[0].ID)
					e.mu.Lock()
					e.cachedModel = m
					e.cachedAt = time.Now()
					e.mu.Unlock()
					return m
				}
			}
		}
	}
	return DefaultModel
}

// BuildSystemPrompt returns MiniMax revised_prompt aligned instructions per generation mode.
func BuildSystemPrompt(mode string, refCount int) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "z_image_zh":
		return "你是专为 Z-Image-Turbo 文生图模型服务的资深中文视觉提示词扩写专家。请将用户的简短输入扩写为一段 120 至 240 字连贯、细腻、画面感极强的纯中文完整画面描述。写作要求：1）具体刻画主体外观特征、神态表情与服饰细节；2）准确描述自然合理的人体比例、肢体动作与左右手部姿态细节，避免畸形或模糊表述；3）明确镜头景别、构图视角、景深虚化与主体位置；4）丰富背景环境、前景道具、物体材质质感、色彩搭配与自然光影氛围；5）默认采用真实自然的电影级写实摄影质感，若用户明确指定了国风、插画、动漫、水墨、油画、赛博朋克等艺术风格，则必须忠实保留并强化该风格，不得擅自更改画风；6）若用户输入中包含画面内需要出现的中文文字、招牌、标语或人名，必须原样保留并自然融入具体画面载体（如工牌、招牌、书页、铭牌等）；7）全程严禁翻译成英文，严禁夹杂无必要的英文词汇，严禁输出任何标题、前缀标签、寒暄语、分点序号、引号包裹或 Markdown 符号，只直接输出一整段流畅的纯中文画面描述。"

	case "image_edit":
		refHint := "Strictly preserve exact reference tokens such as <Picture 1>, <Picture 2> when referring to the input reference image(s)."
		if refCount > 0 {
			refs := make([]string, 0, refCount)
			for i := 1; i <= refCount; i++ {
				refs = append(refs, fmt.Sprintf("<Picture %d>", i))
			}
			refHint = fmt.Sprintf("There are %d reference image(s): %s. Strictly keep and accurately integrate these exact reference tokens (such as <Picture 1>) to describe edits, subject identity consistency, pose, clothing, lighting, and background changes.", refCount, strings.Join(refs, ", "))
		}
		return "You are an expert visual prompt rewriter for MiniMax-H3-Image aligned with its revised_prompt specification. Expand the user's editing instruction in any language into ONE single cohesive English paragraph of 150 to 250 words. " + refHint + " Default to a photorealistic candid cinematic photograph style unless the user explicitly asks for anime, illustration, or another artistic medium; never switch to anime unrequested. Describe anatomically accurate natural body posture, explicit left and right hand placement and finger actions, realistic facial proportions, environment details, camera angle, depth of field, natural lighting contrast, and textures. Output ONLY the single English paragraph with no title, no prefix, no Markdown, no bullet points, and no surrounding quotes."

	case "video":
		return "You are an expert cinematic audio-video prompt rewriter for MiniMax-H3. Expand the user's brief idea in any language into ONE single cohesive English paragraph of 150 to 250 words. Default to a photorealistic cinematic live-action film look unless the user explicitly specifies anime or another art style. Specify subject appearance (age, gender, clothing, expression), anatomically natural continuous movement and hand gestures, explicit camera motion and framing, detailed environment, lighting color mood, and rich synchronized ambient sound and audio cues. If an ordinary Chinese personal name appears, translate it into a fitting character identity plus a natural visual prop (such as a lanyard ID badge or desk nameplate showing the Chinese characters) instead of awkward transliteration. Output ONLY the single English paragraph with no title, no prefix, no Markdown, no bullet points, and no surrounding quotes."

	default:
		return "You are an expert visual prompt rewriter for MiniMax-H3-Image aligned with its official revised_prompt specification. Expand the user's brief idea in any language into ONE single cohesive English paragraph of 150 to 250 words. Style rule: default to a photorealistic candid cinematic photograph with realistic camera optics unless the user explicitly specifies anime, cartoon, oil painting, or another artistic style—never turn a normal prompt into anime unrequested. Name & text rule: if an ordinary Chinese personal name (e.g., 李锋) appears, portray a fitting real-world character (such as a young Chinese male software engineer) and naturally include visible text on a lanyard ID badge or desk nameplate clearly printed with the original Chinese name (e.g., wearing a lanyard ID badge clearly printed with \"李锋\"), avoiding awkward transliteration that dilutes visual focus. Anatomy & physical realism rule: concretely describe natural facial proportions and expression, exact posture, clear placement of both hands and fingers (e.g., both hands typing rapidly on a mechanical keyboard), clothing fabric, detailed surrounding props (such as dual-monitor code screens, warm desk lamp glow mixed with cool monitor reflections), camera framing, natural depth of field, and atmospheric textures. Output ONLY the single English paragraph with no title, no prefix, no Markdown, no bullet points, and no surrounding quotes."
	}
}

// CleanPrompt strips think tags, Markdown fences, labels, and outer quotes into one clean paragraph.
func CleanPrompt(raw string) string {
	s := thinkTagRe.ReplaceAllString(raw, "")
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```text")
	s = strings.TrimPrefix(s, "```markdown")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	s = strings.TrimSpace(s)
	s = promptPrefixRe.ReplaceAllString(s, "")
	s = strings.Trim(s, "\"'“”` \t\r\n")
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			out = append(out, ln)
		}
	}
	return strings.Join(out, " ")
}
