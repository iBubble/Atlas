package web

import (
	"bytes"
	"embed"
	"html/template"
	"io/fs"
	"mime"
	"net/http"
	"strings"
)

func init() {
	for ext, typ := range map[string]string{
		".mjs":   "text/javascript; charset=utf-8",
		".bcmap": "application/octet-stream",
		".pfb":   "application/octet-stream",
		".ttf":   "font/ttf",
	} {
		_ = mime.AddExtensionType(ext, typ)
	}
}

//go:embed static
var staticFS embed.FS

//go:embed templates/page.html
var templateFS embed.FS

// PageSpec defines an independent menu page route and its dedicated frontend script.
type PageSpec struct {
	ID     string
	Path   string
	Title  string
	Sub    string
	Script string
}

type pageData struct {
	Pages   []PageSpec
	Current PageSpec
}

var pages = []PageSpec{
	{ID: "chat", Path: "/chat", Title: "多模态对话", Sub: "Qwen3.8-27B · :29101", Script: "/chat.js"},
	{ID: "t2i", Path: "/t2i", Title: "文生图", Sub: "Z-Image-Turbo · :29103", Script: "/t2i.js"},
	{ID: "i2i", Path: "/i2i", Title: "图生图", Sub: "Qwen-Image-Edit-2511 · :29105", Script: "/i2i.js"},
	{ID: "image", Path: "/image", Title: "4K 文生图与改图", Sub: "MiniMax-H3-Image · 按需加载", Script: "/image.js"},
	{ID: "video", Path: "/video", Title: "音视频生成", Sub: "MiniMax-H3 · :29102", Script: "/video.js"},
	{ID: "recast", Path: "/recast", Title: "白模换角", Sub: "自动白模 · 角色替换", Script: "/recast.js"},
	{ID: "music", Path: "/music", Title: "音乐创作", Sub: "YuE2-3B · :29109", Script: "/music.js"},
	{ID: "voiceclone", Path: "/voiceclone", Title: "声音克隆", Sub: "Seed-VC · 声纹合成", Script: "/voiceclone.js"},
	{ID: "gallery", Path: "/gallery", Title: "作品画廊", Sub: "统一持久化归档", Script: "/gallery.js"},
	{ID: "api", Path: "/api-docs", Title: "API 接口", Sub: "6 大模型与热改 Key", Script: "/api-docs.js"},
}

// NewHandler serves independent multi-page routes and embedded static assets with strict security headers.
func NewHandler() http.Handler {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic("failed to load embedded static assets: " + err.Error())
	}
	tmpl, err := template.New("page.html").ParseFS(templateFS, "templates/page.html")
	if err != nil {
		panic("failed to parse page template: " + err.Error())
	}

	pagesByPath := make(map[string]PageSpec, len(pages)+1)
	redirects := map[string]string{
		"/index.html": "/chat",
		"/api":        "/api-docs",
		"/api/":       "/api-docs",
	}
	pagesByPath["/"] = pages[0]
	for _, p := range pages {
		pagesByPath[p.Path] = p
		redirects[p.Path+"/"] = p.Path
	}

	fileServer := http.FileServer(http.FS(sub))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/vendor/pdfjs/") {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}

		if target, ok := redirects[r.URL.Path]; ok {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
				return
			}
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusFound)
			return
		}

		if page, ok := pagesByPath[r.URL.Path]; ok {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
				return
			}
			var buf bytes.Buffer
			if err := tmpl.Execute(&buf, pageData{Pages: pages, Current: page}); err != nil {
				http.Error(w, "failed to render page", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = buf.WriteTo(w)
			}
			return
		}

		fileServer.ServeHTTP(w, r)
	})
}
