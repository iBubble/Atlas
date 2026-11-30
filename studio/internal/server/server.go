package server

import (
	"net/http"

	"srvor-studio/internal/ai"
	"srvor-studio/internal/auth"
	"srvor-studio/internal/config"
	"srvor-studio/internal/storage"
	"srvor-studio/internal/tasks"
)

// Server 整合认证、项目管理、PDF 解析、AI 生成与视频剪辑路由。
type Server struct {
	cfg    *config.Config
	auth   *auth.Authenticator
	store  *storage.Store
	tasks  *tasks.Manager
	ai     *ai.Client
	static http.Handler
	mux    *http.ServeMux
}

// New 创建并注册全部 HTTP 路由的 Server 实例。
func New(
	cfg *config.Config,
	authSvc *auth.Authenticator,
	store *storage.Store,
	tm *tasks.Manager,
	aiClient *ai.Client,
	staticHandler http.Handler,
) *Server {
	s := &Server{
		cfg:    cfg,
		auth:   authSvc,
		store:  store,
		tasks:  tm,
		ai:     aiClient,
		static: staticHandler,
		mux:    http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	// 公开认证与健康检查路由
	s.mux.HandleFunc("GET /healthz", auth.HandleHealthz)
	s.mux.HandleFunc("GET /api/auth/me", s.auth.HandleMe)
	s.mux.HandleFunc("POST /api/auth/login", s.auth.HandleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.auth.HandleLogout)

	// 需要登录鉴权的业务 API 路由
	prot := http.NewServeMux()
	prot.HandleFunc("GET /api/projects", s.handleListProjects)
	prot.HandleFunc("POST /api/projects", s.handleCreateProject)
	prot.HandleFunc("GET /api/projects/{id}", s.handleGetProject)
	prot.HandleFunc("PUT /api/projects/{id}", s.handleUpdateProject)
	prot.HandleFunc("DELETE /api/projects/{id}", s.handleDeleteProject)

	prot.HandleFunc("POST /api/projects/{id}/pdf", s.handleUploadPDF)
	prot.HandleFunc("POST /api/projects/{id}/analyze", s.handleAnalyze)
	prot.HandleFunc("PUT /api/projects/{id}/designs", s.handleUpdateDesigns)
	prot.HandleFunc("POST /api/projects/{id}/designs/{nodeId}/crop", s.handleCropNodeRef)
	prot.HandleFunc("POST /api/projects/{id}/designs/{nodeId}/upload-ref", s.handleUploadNodeRef)
	prot.HandleFunc("PUT /api/projects/{id}/designs/{nodeId}/active", s.handleSetNodeActive)

	prot.HandleFunc("POST /api/projects/{id}/designs/{nodeId}/generate-image", s.handleGenerateImage)
	prot.HandleFunc("POST /api/projects/{id}/generate-images-batch", s.handleGenerateImagesBatch)
	prot.HandleFunc("POST /api/projects/{id}/designs/{nodeId}/generate-video", s.handleGenerateVideo)
	prot.HandleFunc("POST /api/projects/{id}/generate-videos-batch", s.handleGenerateVideosBatch)

	prot.HandleFunc("POST /api/projects/{id}/editor/sync-from-designs", s.handleEditorSyncFromDesigns)
	prot.HandleFunc("PUT /api/projects/{id}/editor", s.handleEditorUpdate)
	prot.HandleFunc("POST /api/projects/{id}/editor/upload-clip", s.handleEditorUploadClip)
	prot.HandleFunc("POST /api/projects/{id}/editor/upload-bgm", s.handleEditorUploadBGM)
	prot.HandleFunc("POST /api/projects/{id}/editor/auto-bgm", s.handleEditorAutoBGM)
	prot.HandleFunc("POST /api/projects/{id}/editor/upload-voiceover", s.handleEditorUploadVoiceover)
	prot.HandleFunc("POST /api/projects/{id}/editor/export", s.handleEditorExport)

	prot.HandleFunc("GET /api/tasks", s.handleListTasks)
	prot.HandleFunc("GET /api/tasks/{taskId}", s.handleGetTask)
	prot.HandleFunc("POST /api/tasks/{taskId}/cancel", s.handleCancelTask)

	prot.HandleFunc("GET /media/{projectId}/{path...}", s.handleMedia)

	authWrapped := s.auth.RequireAuth(prot)
	s.mux.Handle("/api/", authWrapped)
	s.mux.Handle("/media/", authWrapped)

	if s.static != nil {
		s.mux.Handle("/", s.static)
	}
}

// ServeHTTP 实现 http.Handler 接口。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}
