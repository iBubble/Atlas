package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"srvor-studio/internal/storage"
)

func TestExtractJSONWithThinkAndCodeFence(t *testing.T) {
	raw := "<think>\n深度思考过程...\n</think>\n```json\n{\"title\":\"竹影庭院\",\"nodes\":[{\"kind\":\"overview\",\"title\":\"全景\"}]}\n```"
	got, err := ExtractJSON(raw)
	if err != nil {
		t.Fatalf("提取 JSON 失败: %v", err)
	}
	if !strings.Contains(got, "竹影庭院") {
		t.Fatalf("提取结果缺失标题: %s", got)
	}
}

func TestZImageQwenEditAndH3VideoRequests(t *testing.T) {
	imgBytes := []byte("\x89PNG\r\n\x1a\nmockpng")
	b64 := base64.StdEncoding.EncodeToString(imgBytes)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/images/generations":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["model"] != "Z-Image-Turbo" || body["output_format"] != "png" {
				t.Fatalf("Z-Image 请求参数异常: %+v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"b64_json": b64}}})
		case "/v1/images/edits":
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				t.Fatal(err)
			}
			if r.FormValue("model") != "Qwen-Image-Edit-2511" || len(r.MultipartForm.File["image"]) != 1 {
				t.Fatalf("Qwen-Edit multipart 参数异常")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"b64_json": b64}}})
		case "/v1/videos/sync":
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				t.Fatal(err)
			}
			if r.FormValue("lora") == "" || strings.Contains(r.FormValue("extra_params"), "sampler_mode") {
				t.Fatalf("Turbo 4-step 参数异常: lora=%s extra=%s", r.FormValue("lora"), r.FormValue("extra_params"))
			}
			if r.FormValue("num_inference_steps") != "5" || r.FormValue("flow_shift") != "6" {
				t.Fatalf("Turbo 4-step 步数或 flow_shift 异常: steps=%s shift=%s", r.FormValue("num_inference_steps"), r.FormValue("flow_shift"))
			}
			if !strings.Contains(r.FormValue("extra_params"), `"frame_indices":[0,-1]`) {
				t.Fatalf("双图模式缺少 frame_indices: %s", r.FormValue("extra_params"))
			}
			_, _ = w.Write([]byte("mock-mp4"))
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, srv.URL, srv.URL, srv.URL, "/weights/turbo.safetensors", 10*time.Second)

	zOut, err := c.GenerateZImage(context.Background(), ZImageRequest{Prompt: "庭院鸟瞰"})
	if err != nil || string(zOut) != string(imgBytes) {
		t.Fatalf("Z-Image 调用异常: %v", err)
	}
	qOut, err := c.GenerateQwenEdit(context.Background(), QwenEditRequest{
		Prompt: "优化材质",
		Refs:   []RefImageFile{{Filename: "a.png", Data: imgBytes}},
	})
	if err != nil || string(qOut) != string(imgBytes) {
		t.Fatalf("Qwen-Edit 调用异常: %v", err)
	}
	vOut, err := c.GenerateH3Video(context.Background(), H3VideoRequest{
		Prompt:    "缓慢推镜",
		TurboMode: "fl2v_4step",
		Refs:      []RefImageFile{{Filename: "f.png", Data: imgBytes}, {Filename: "l.png", Data: imgBytes}},
	})
	if err != nil || string(vOut.VideoBytes) != "mock-mp4" {
		t.Fatalf("H3-Video 调用异常: %v", err)
	}
}

func TestAnalyzeBatchingOver8Pages(t *testing.T) {
	dir := t.TempDir()
	pagesDir := filepath.Join(dir, "pages")
	_ = os.MkdirAll(pagesDir, 0o755)
	pages := make([]storage.PDFPage, 10)
	for i := 0; i < 10; i++ {
		p := filepath.Join(pagesDir, "page_"+string(rune('0'+(i+1)/10))+string(rune('0'+(i+1)%10))+".png")
		p = filepath.Join(pagesDir, "page_"+func(n int) string {
			if n < 10 {
				return "00" + string(rune('0'+n))
			}
			return "010"
		}(i+1)+".png")
		f, _ := os.Create(p)
		_ = png.Encode(f, image.NewRGBA(image.Rect(0, 0, 100, 100)))
		_ = f.Close()
		pages[i] = storage.PDFPage{PageNum: i + 1, ImageURL: "/media/p/pages/page.png"}
	}

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var reqBody struct {
			ChatTemplateKwargs struct {
				EnableThinking *bool `json:"enable_thinking"`
			} `json:"chat_template_kwargs"`
		}
		if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
			t.Fatalf("解析 LLM 请求体失败: %v", err)
		}
		if reqBody.ChatTemplateKwargs.EnableThinking == nil || *reqBody.ChatTemplateKwargs.EnableThinking {
			t.Fatalf("必须传递 chat_template_kwargs.enable_thinking=false")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]string{
					"content": `{"title":"十页设计","style_bible":"暖阳写实","nodes":[{"kind":"overview","title":"整体鸟瞰","page_nums":[1],"video_prompt":"缓慢推进"},{"kind":"detail","title":"局部竹廊","page_nums":[2],"video_prompt":"低空环绕，无文字、无水印、无人物。"}]}`,
				},
			}},
		})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, srv.URL, srv.URL, srv.URL, "", 10*time.Second)
	res, err := c.AnalyzePDF(context.Background(), dir, pages, "", nil)
	if err != nil {
		t.Fatalf("分批解析失败: %v", err)
	}
	if calls != 3 {
		t.Fatalf("10 页应触发 2 批+1 次汇总共 3 次调用, 实际 %d", calls)
	}
	if len(res.Designs) != 2 || !strings.HasSuffix(res.Designs[0].VideoPrompt, "无文字、无水印、无人物") {
		t.Fatalf("节点规整异常: %+v", res.Designs)
	}
	if strings.Count(res.Designs[1].VideoPrompt, "无文字、无水印、无人物") != 1 {
		t.Fatalf("video_prompt 末尾后缀不应重复拼接: %q", res.Designs[1].VideoPrompt)
	}
}
