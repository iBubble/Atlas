package server

import (
	"bytes"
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

	"srvor-studio/internal/ai"
	"srvor-studio/internal/auth"
	"srvor-studio/internal/config"
	"srvor-studio/internal/storage"
	"srvor-studio/internal/tasks"
)

func setupTestServer(t *testing.T, aiURL string) (*Server, *storage.Store, []*http.Cookie) {
	t.Helper()
	dataDir := t.TempDir()
	cfg := &config.Config{
		Username: "admin", Password: "secret", SessionSecret: "sec",
		DataDir: dataDir, LogsDir: dataDir,
		LLMBaseURL: aiURL, ZImageBaseURL: aiURL, QwenEditBaseURL: aiURL, VideoBaseURL: aiURL,
		LLMTimeout: 10 * time.Second, ImageTimeout: 10 * time.Second,
		VideoTimeout: 10 * time.Second, ExportTimeout: 10 * time.Second, MaxUploadBytes: 32 << 20,
	}
	st, err := storage.NewStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	au := auth.New("admin", "secret", "sec", false)
	tm := tasks.NewStudioManager(dataDir)
	cli := ai.NewClient(aiURL, aiURL, aiURL, aiURL, "", 10*time.Second)
	srv := New(cfg, au, st, tm, cli, nil)

	body, _ := json.Marshal(map[string]string{"username": "admin", "password": "secret"})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("登录失败: %d", rec.Code)
	}
	return srv, st, rec.Result().Cookies()
}

func TestServerAuthMediaAndWorkflow(t *testing.T) {
	pngBuf := bytes.NewBuffer(nil)
	_ = png.Encode(pngBuf, image.NewRGBA(image.Rect(0, 0, 200, 100)))
	b64 := base64.StdEncoding.EncodeToString(pngBuf.Bytes())

	aiMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/images/generations":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"b64_json": b64}}})
		case "/v1/videos/sync":
			_, _ = w.Write([]byte("mock-mp4-data"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer aiMock.Close()

	srv, st, cookies := setupTestServer(t, aiMock.URL)
	reqDo := func(method, path string, body any) *httptest.ResponseRecorder {
		var rBody *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rBody = bytes.NewReader(b)
		} else {
			rBody = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rBody)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. 未鉴权访问拦截
	unauth := httptest.NewRecorder()
	srv.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/api/projects", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("未登录应返回 401, 实际 %d", unauth.Code)
	}

	// 2. 创建项目并更新节点 + 准备页面 PNG 裁切
	rec := reqDo(http.MethodPost, "/api/projects", map[string]string{"name": "测试设计作业"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("创建项目失败: %d %s", rec.Code, rec.Body.String())
	}
	var projResp struct {
		Project storage.Project `json:"project"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &projResp)
	pid := projResp.Project.ID

	pagePath, _ := st.SafeMediaPath(pid, "pages/page_001.png")
	_ = os.WriteFile(pagePath, pngBuf.Bytes(), 0o644)

	rec = reqDo(http.MethodPut, "/api/projects/"+pid+"/designs", map[string]any{
		"designs": []storage.DesignNode{{ID: "n1", Kind: "overview", Title: "鸟瞰全景", DefaultCaption: "全案空间纵览"}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("保存节点失败: %d", rec.Code)
	}

	// 3. 局部裁切
	rec = reqDo(http.MethodPost, "/api/projects/"+pid+"/designs/n1/crop", map[string]any{
		"page_num": 1, "x": 0.1, "y": 0.1, "w": 0.5, "h": 0.5,
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/media/"+pid+"/refs/") {
		t.Fatalf("裁切参考图失败: %d %s", rec.Code, rec.Body.String())
	}

	// 4. 媒体防路径穿越、Range 206 与 ?download=1
	badEncoded := reqDo(http.MethodGet, "/media/"+pid+"/pages/%2e%2e/%2e%2e/etc/passwd", nil)
	if badEncoded.Code != http.StatusForbidden {
		t.Fatalf("编码路径穿越应返回 403, 实际 %d", badEncoded.Code)
	}
	badMedia := reqDo(http.MethodGet, "/media/"+pid+"/../../etc/passwd", nil)
	if badMedia.Code != http.StatusForbidden && badMedia.Code != http.StatusNotFound && badMedia.Code != http.StatusTemporaryRedirect {
		t.Fatalf("路径穿越应被拒绝, 实际 %d", badMedia.Code)
	}
	dlReq := httptest.NewRequest(http.MethodGet, "/media/"+pid+"/pages/page_001.png?download=1", nil)
	dlReq.Header.Set("Range", "bytes=0-15")
	dlReq.AddCookie(cookies[0])
	dlRec := httptest.NewRecorder()
	srv.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusPartialContent || !strings.Contains(dlRec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("Range/Download 响应异常: code=%d cd=%s", dlRec.Code, dlRec.Header().Get("Content-Disposition"))
	}

	// 5. 生成图片 -> 生成视频 -> sync-from-designs
	imgTask := reqDo(http.MethodPost, "/api/projects/"+pid+"/designs/n1/generate-image", map[string]any{"engine": "z_image", "prompt": "建筑鸟瞰"})
	if imgTask.Code != http.StatusAccepted {
		t.Fatalf("提交生图任务失败: %d", imgTask.Code)
	}
	var tk struct {
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(imgTask.Body.Bytes(), &tk)
	waitTaskDone(t, reqDo, tk.TaskID)

	vidTask := reqDo(http.MethodPost, "/api/projects/"+pid+"/designs/n1/generate-video", map[string]any{"duration": 5})
	if vidTask.Code != http.StatusAccepted {
		t.Fatalf("提交视频任务失败: %d", vidTask.Code)
	}
	_ = json.Unmarshal(vidTask.Body.Bytes(), &tk)
	waitTaskDone(t, reqDo, tk.TaskID)

	syncRec := reqDo(http.MethodPost, "/api/projects/"+pid+"/editor/sync-from-designs", map[string]any{})
	if syncRec.Code != http.StatusOK || !strings.Contains(syncRec.Body.String(), "全案空间纵览") {
		t.Fatalf("同步剪辑工程失败: %d %s", syncRec.Code, syncRec.Body.String())
	}
	_ = filepath.Clean(pagePath)
}

func waitTaskDone(t *testing.T, reqDo func(string, string, any) *httptest.ResponseRecorder, taskID string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		rec := reqDo(http.MethodGet, "/api/tasks/"+taskID, nil)
		var out tasks.Task
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if out.Status == tasks.StatusSucceeded {
			return
		}
		if out.Status == tasks.StatusFailed {
			t.Fatalf("任务 %s 失败: %s", taskID, out.Error)
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("任务 %s 超时未完成", taskID)
}
