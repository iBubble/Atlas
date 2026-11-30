package web

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
)

func init() {
	// 注册静态资源常用扩展名的 MIME 类型，确保浏览器正确解析模块与字体资源
	for ext, typ := range map[string]string{
		".css":   "text/css; charset=utf-8",
		".js":    "text/javascript; charset=utf-8",
		".mjs":   "text/javascript; charset=utf-8",
		".html":  "text/html; charset=utf-8",
		".svg":   "image/svg+xml",
		".png":   "image/png",
		".jpg":   "image/jpeg",
		".woff2": "font/woff2",
	} {
		_ = mime.AddExtensionType(ext, typ)
	}
}

//go:embed static/*
var staticFS embed.FS

// StaticHandler 返回嵌入的静态资源 HTTP 处理器，负责提供主页面及各工作流前端脚本与样式。
func StaticHandler() http.Handler {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic("加载内嵌静态资源目录失败: " + err.Error())
	}
	fileServer := http.FileServer(http.FS(sub))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "不支持的请求方法", http.StatusMethodNotAllowed)
			return
		}
		// 安全响应头与缓存控制：静态资源禁用嗅探与 iframe 嵌入，开发阶段采用协商缓存
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-cache")

		fileServer.ServeHTTP(w, r)
	})
}

// Handler 为 StaticHandler 的兼容别名，便于主服务统一挂载。
func Handler() http.Handler {
	return StaticHandler()
}
