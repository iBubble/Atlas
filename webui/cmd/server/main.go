package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"srvor-webui/internal/auth"
	"srvor-webui/internal/config"
	"srvor-webui/internal/endpoints"
	"srvor-webui/internal/gallery"
	"srvor-webui/internal/gateway"
	"srvor-webui/internal/keys"
	"srvor-webui/internal/npu5"
	"srvor-webui/internal/proxy"
	"srvor-webui/internal/status"
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
	"srvor-webui/internal/web"
)

type gatewaySet struct {
	llm   *gateway.ModelGateway
	t2i   *gateway.ModelGateway
	i2i   *gateway.ModelGateway
	image *gateway.ModelGateway
	video *gateway.ModelGateway
}

func main() {
	envPath := flag.String("env", "", "optional path to .env file")
	flag.Parse()

	cfg, err := config.Load(*envPath)
	if err != nil {
		log.Fatalf("[FATAL] configuration error: %v", err)
	}

	store, err := gallery.NewStore(cfg.OutputsDir)
	if err != nil {
		log.Fatalf("[FATAL] outputs store init error: %v", err)
	}

	keyStore, err := keys.NewStore(cfg.DataDir, cfg.AccessKey)
	if err != nil {
		log.Fatalf("[FATAL] api keys store init error: %v", err)
	}

	authenticator := auth.New(cfg.AccessKey, cfg.SessionSecret, cfg.CookieSecure)
	authenticator.SetKeyProvider(func() string { return keyStore.Get(keys.TargetWebUI) })
	taskMgr := tasks.NewManager(map[string]int{"video": 1})
	taskMgr.BindConcurrencyGroup("npu5", 1, "z_image", "qwen_edit", "image")
	taskMgr.SetLogsDir(cfg.LogsDir)
	taskMgr.SetFileDeleter(store.Delete)

	npu5Ctrl := npu5.NewController(cfg.SwitchdBaseURL, cfg.SwitchTokenPath, taskMgr)

	checker := status.NewChecker([]status.Endpoint{
		{ID: "llm", Name: "Qwen3.8-27B", Description: "多模态对话与 CAD 审图", Port: 29101, BaseURL: cfg.LLMBaseURL},
		{ID: "z_image", Name: "Z-Image-Turbo", Description: "常驻极速文生图", Port: 29103, BaseURL: cfg.ZImageBaseURL},
		{ID: "qwen_edit", Name: "Qwen-Image-Edit-2511", Description: "常驻图生图编辑", Port: 29105, BaseURL: cfg.QwenEditBaseURL},
		{ID: "image", Name: "MiniMax-H3-Image", Description: "4K 文生图与多图编辑（按需）", Port: 29106, BaseURL: cfg.ImageBaseURL, OnDemand: true},
		{ID: "video", Name: "MiniMax-H3", Description: "文生/图生音视频", Port: 29102, BaseURL: cfg.VideoBaseURL},
	}, cfg.StatusTimeout, status.DefaultsInfo{
		TurboFL2VPath:  cfg.TurboFL2VPath,
		TurboRef2VPath: cfg.TurboRef2VPath,
	})
	checker.SetNPU5Controller(npu5Ctrl)

	gateways, err := buildGateways(cfg, keyStore)
	if err != nil {
		log.Fatalf("[FATAL] gateway init error: %v", err)
	}

	chatProxy := proxy.NewChatProxy(cfg.LLMBaseURL, cfg.MaxUploadBytes)
	promptExpander := proxy.NewPromptExpander(cfg.LLMBaseURL)
	gateways.image.SetPromptExpander(promptExpander)
	t2iProxy := proxy.NewT2IProxy(cfg.ZImageBaseURL, cfg.MaxUploadBytes, cfg.ImageTaskTimeout, taskMgr, store)
	t2iProxy.SetPromptExpander(promptExpander)
	i2iProxy := proxy.NewI2IProxy(cfg.QwenEditBaseURL, cfg.MaxUploadBytes, cfg.ImageTaskTimeout, taskMgr, store)
	imageProxy := proxy.NewImageProxy(cfg.ImageBaseURL, cfg.MaxUploadBytes, cfg.ImageTaskTimeout, taskMgr, store)
	imageProxy.SetPromptExpander(promptExpander)
	videoProxy := proxy.NewVideoProxy(cfg.VideoBaseURL, cfg.TurboFL2VPath, cfg.TurboRef2VPath, cfg.MaxUploadBytes, cfg.VideoTaskTimeout, taskMgr, store)
	videoProxy.SetPromptExpander(promptExpander)
	videoProxy.SetSubtitleClient(subtitle.NewClient(cfg.SubtitleBaseURL, cfg.SubtitleTimeout))
	endpointsHandler := endpoints.NewHandler(cfg, checker, keyStore)

	mux := buildMux(authenticator, checker, endpointsHandler, npu5Ctrl, gateways, chatProxy, promptExpander, t2iProxy, i2iProxy, imageProxy, videoProxy, taskMgr, store)
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("[INFO] SRVOR WebUI listening on http://%s (outputs=%s, data=%s, logs=%s)", cfg.ListenAddr, cfg.OutputsDir, cfg.DataDir, cfg.LogsDir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[FATAL] HTTP server failed: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	log.Printf("[INFO] shutting down gracefully...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func buildGateways(cfg *config.Config, keyStore *keys.Store) (gatewaySet, error) {
	llmGW, err := gateway.NewModelGateway(gateway.ModelRouteConfig{
		Target: keys.TargetLLM, DisplayName: "Qwen3.8-27B", Prefix: "/v1/llm",
		UpstreamBase: cfg.LLMBaseURL, RespTimeout: 180 * time.Second, MaxBodyBytes: cfg.MaxUploadBytes,
	}, keyStore)
	if err != nil {
		return gatewaySet{}, err
	}
	t2iGW, err := gateway.NewModelGateway(gateway.ModelRouteConfig{
		Target: keys.TargetT2I, DisplayName: "Z-Image-Turbo", Prefix: "/v1/t2i",
		UpstreamBase: cfg.ZImageBaseURL, RespTimeout: cfg.ImageTaskTimeout, MaxBodyBytes: cfg.MaxUploadBytes,
	}, keyStore)
	if err != nil {
		return gatewaySet{}, err
	}
	i2iGW, err := gateway.NewModelGateway(gateway.ModelRouteConfig{
		Target: keys.TargetI2I, DisplayName: "Qwen-Image-Edit-2511", Prefix: "/v1/i2i",
		UpstreamBase: cfg.QwenEditBaseURL, RespTimeout: cfg.ImageTaskTimeout, MaxBodyBytes: cfg.MaxUploadBytes,
	}, keyStore)
	if err != nil {
		return gatewaySet{}, err
	}
	imageGW, err := gateway.NewModelGateway(gateway.ModelRouteConfig{
		Target: keys.TargetImage, DisplayName: "MiniMax-H3-Image", Prefix: "/v1/image",
		UpstreamBase: cfg.ImageBaseURL, RespTimeout: cfg.ImageTaskTimeout, MaxBodyBytes: cfg.MaxUploadBytes,
	}, keyStore)
	if err != nil {
		return gatewaySet{}, err
	}
	videoGW, err := gateway.NewModelGateway(gateway.ModelRouteConfig{
		Target: keys.TargetVideo, DisplayName: "MiniMax-H3", Prefix: "/v1/video",
		UpstreamBase: cfg.VideoBaseURL, RespTimeout: cfg.VideoTaskTimeout, MaxBodyBytes: cfg.MaxUploadBytes,
	}, keyStore)
	if err != nil {
		return gatewaySet{}, err
	}
	return gatewaySet{llm: llmGW, t2i: t2iGW, i2i: i2iGW, image: imageGW, video: videoGW}, nil
}

func buildMux(
	authenticator *auth.Authenticator,
	checker *status.Checker,
	endpointsHandler *endpoints.Handler,
	npu5Ctrl *npu5.Controller,
	gateways gatewaySet,
	chatProxy *proxy.ChatProxy,
	promptExpander *proxy.PromptExpander,
	t2iProxy *proxy.T2IProxy,
	i2iProxy *proxy.I2IProxy,
	imageProxy *proxy.ImageProxy,
	videoProxy *proxy.VideoProxy,
	taskMgr *tasks.Manager,
	store *gallery.Store,
) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("/api/auth/login", authenticator.HandleLogin)
	mux.HandleFunc("/api/auth/logout", authenticator.HandleLogout)
	mux.HandleFunc("/api/auth/session", authenticator.HandleSession)

	mux.Handle("/api/status", authenticator.RequireAuth(http.HandlerFunc(checker.HandleStatus)))
	mux.Handle("/api/npu5/status", authenticator.RequireAuth(http.HandlerFunc(npu5Ctrl.HandleStatus)))
	mux.Handle("/api/npu5/switch", authenticator.RequireAuth(http.HandlerFunc(npu5Ctrl.HandleSwitch)))
	mux.Handle("/api/endpoints", authenticator.RequireAuth(http.HandlerFunc(endpointsHandler.HandleEndpoints)))
	mux.Handle("/api/endpoints/keys", authenticator.RequireAuth(http.HandlerFunc(endpointsHandler.HandleUpdateKey)))
	mux.Handle("/api/chat/completions", authenticator.RequireAuth(http.HandlerFunc(chatProxy.HandleChat)))
	mux.Handle("/api/prompt/expand", authenticator.RequireAuth(http.HandlerFunc(promptExpander.HandleExpand)))
	mux.Handle("/api/t2i/tasks", authenticator.RequireAuth(http.HandlerFunc(t2iProxy.HandleSubmit)))
	mux.Handle("/api/i2i/tasks", authenticator.RequireAuth(http.HandlerFunc(i2iProxy.HandleSubmit)))
	mux.Handle("/api/images/tasks", authenticator.RequireAuth(http.HandlerFunc(imageProxy.HandleSubmit)))
	mux.Handle("/api/videos/tasks", authenticator.RequireAuth(http.HandlerFunc(videoProxy.HandleSubmit)))
	if taskMgr != nil && store != nil {
		taskMgr.SetFileDeleter(store.Delete)
	}
	mux.Handle("/api/tasks", authenticator.RequireAuth(http.HandlerFunc(taskMgr.HandleTasks)))
	mux.Handle("/api/tasks/", authenticator.RequireAuth(http.HandlerFunc(taskMgr.HandleTasks)))
	mux.Handle("/api/gallery", authenticator.RequireAuth(http.HandlerFunc(store.HandleAPI)))
	mux.Handle("/api/gallery/batch-delete", authenticator.RequireAuth(http.HandlerFunc(store.HandleBatchDelete)))
	mux.Handle("/api/gallery/batch-download", authenticator.RequireAuth(http.HandlerFunc(store.HandleBatchDownload)))
	mux.Handle("/api/gallery/", authenticator.RequireAuth(http.HandlerFunc(store.HandleAPI)))
	mux.Handle("/outputs/", authenticator.RequireAuth(http.HandlerFunc(store.HandleFile)))

	mux.Handle("/v1/llm/", gateways.llm)
	mux.Handle("/v1/t2i/", gateways.t2i)
	mux.Handle("/v1/i2i/", gateways.i2i)
	mux.Handle("/v1/image/", gateways.image)
	mux.Handle("/v1/video/", gateways.video)

	mux.Handle("/", web.NewHandler())
	return mux
}
