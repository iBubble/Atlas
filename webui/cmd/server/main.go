package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata"

	"srvor-webui/internal/auth"
	"srvor-webui/internal/config"
	"srvor-webui/internal/endpoints"
	"srvor-webui/internal/gallery"
	"srvor-webui/internal/gateway"
	"srvor-webui/internal/keys"
	"srvor-webui/internal/loras"
	"srvor-webui/internal/npu5"
	"srvor-webui/internal/proxy"
	"srvor-webui/internal/share"
	"srvor-webui/internal/status"
	"srvor-webui/internal/subtitle"
	"srvor-webui/internal/tasks"
	"srvor-webui/internal/telemetry"
	"srvor-webui/internal/voiceclone"
	"srvor-webui/internal/web"
)

type gatewaySet struct {
	llm   *gateway.ModelGateway
	t2i   *gateway.ModelGateway
	i2i   *gateway.ModelGateway
	image *gateway.ModelGateway
	video *gateway.ModelGateway
	music *gateway.ModelGateway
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
	taskMgr := tasks.NewManager(map[string]int{"voiceclone": 1})
	taskMgr.BindConcurrencyGroup("npu5", 1, "z_image", "qwen_edit", "image")
	taskMgr.BindConcurrencyGroup("npu67", 1, "video", "recast", "mtv", "music")
	taskMgr.SetLogsDir(cfg.LogsDir)
	taskMgr.SetFileDeleter(store.Delete)

	npu5Ctrl := npu5.NewController(cfg.SwitchdBaseURL, cfg.SwitchTokenPath, taskMgr)

	checker := status.NewChecker([]status.Endpoint{
		{ID: "llm", Name: "Qwen3.8-27B", Description: "多模态对话与 CAD 审图", Port: 29101, BaseURL: cfg.LLMBaseURL},
		{ID: "z_image", Name: "Z-Image-Turbo", Description: "常驻极速文生图", Port: 29103, BaseURL: cfg.ZImageBaseURL},
		{ID: "qwen_edit", Name: "Qwen-Image-Edit-2511", Description: "常驻图生图编辑", Port: 29105, BaseURL: cfg.QwenEditBaseURL},
		{ID: "image", Name: "MiniMax-H3-Image", Description: "4K 文生图与多图编辑（按需）", Port: 29106, BaseURL: cfg.ImageBaseURL, OnDemand: true},
		{ID: "video", Name: "MiniMax-H3", Description: "文生/图生音视频", Port: 29102, BaseURL: cfg.VideoBaseURL},
		{ID: "music", Name: "YuE2-3B", Description: "常驻全曲音乐创作与翻唱（NPU 7）", Port: 29109, BaseURL: cfg.MusicBaseURL},
	}, cfg.StatusTimeout, status.DefaultsInfo{
		TurboFL2VPath:  cfg.TurboFL2VPath,
		TurboRef2VPath: cfg.TurboRef2VPath,
	})
	checker.SetNPU5Controller(npu5Ctrl)

	gateways, err := buildGateways(cfg, keyStore)
	if err != nil {
		log.Fatalf("[FATAL] gateway init error: %v", err)
	}
	gateways.video.EnableNPU7MusicMutex(cfg.MusicBaseURL, filepath.Join(cfg.DataDir, "deferred_video_queue"))

	subtitleClient := subtitle.NewClient(cfg.SubtitleBaseURL, cfg.SubtitleTimeout)
	store.SetVideoThumbFunc(func(ctx context.Context, filename string) ([]byte, error) {
		return subtitleClient.ExtractVideoThumb(ctx, filename, 480)
	})
	chatProxy := proxy.NewChatProxy(cfg.LLMBaseURL, cfg.MaxUploadBytes)
	chatProxy.SetSubtitleClient(subtitleClient)
	promptExpander := proxy.NewPromptExpander(cfg.LLMBaseURL)
	gateways.image.SetPromptExpander(promptExpander)
	t2iProxy := proxy.NewT2IProxy(cfg.ZImageBaseURL, cfg.MaxUploadBytes, cfg.ImageTaskTimeout, taskMgr, store)
	t2iProxy.SetPromptExpander(promptExpander)
	i2iProxy := proxy.NewI2IProxy(cfg.QwenEditBaseURL, cfg.MaxUploadBytes, cfg.ImageTaskTimeout, taskMgr, store)
	imageProxy := proxy.NewImageProxy(cfg.ImageBaseURL, cfg.MaxUploadBytes, cfg.ImageTaskTimeout, taskMgr, store)
	imageProxy.SetPromptExpander(promptExpander)
	videoProxy := proxy.NewVideoProxy(cfg.VideoBaseURL, cfg.TurboFL2VPath, cfg.TurboRef2VPath, cfg.MaxUploadBytes, cfg.VideoTaskTimeout, taskMgr, store)
	videoProxy.SetPromptExpander(promptExpander)
	videoProxy.SetSubtitleClient(subtitleClient)
	videoProxy.SetMusicBaseURL(cfg.MusicBaseURL)
	recastProxy := proxy.NewRecastProxy(cfg.VideoBaseURL, cfg.QwenEditBaseURL, cfg.TurboRef2VPath, cfg.MaxUploadBytes, cfg.VideoTaskTimeout, taskMgr, store)
	recastProxy.SetPromptExpander(promptExpander)
	recastProxy.SetSubtitleClient(subtitleClient)
	recastProxy.SetMusicBaseURL(cfg.MusicBaseURL)
	musicProxy := proxy.NewMusicProxy(cfg.MusicBaseURL, cfg.MaxUploadBytes, cfg.MusicTaskTimeout, taskMgr, store)
	vcTimeout := cfg.MusicTaskTimeout
	vcClient := voiceclone.NewClient(cfg.VoiceCloneBaseURL, vcTimeout)
	videoProxy.SetVoiceCloneClient(vcClient)
	musicProxy.SetPromptExpander(promptExpander)
	musicProxy.SetVoiceCloneClient(vcClient)
	voiceCloneProxy := proxy.NewVoiceCloneProxy(vcClient, cfg.MaxUploadBytes, vcTimeout, taskMgr, store)
	mtvTimeout := cfg.VideoTaskTimeout * 4
	mtvProxy := proxy.NewMTVProxy(cfg.VideoBaseURL, cfg.ZImageBaseURL, cfg.TurboFL2VPath, cfg.TurboRef2VPath, cfg.MaxUploadBytes, mtvTimeout, taskMgr, store)
	mtvProxy.SetPromptExpander(promptExpander)
	mtvProxy.SetSubtitleClient(subtitleClient)
	mtvProxy.SetVoiceCloneClient(vcClient)
	mtvProxy.SetMusicBaseURL(cfg.MusicBaseURL)
	musicProxy.SetMTVProxy(mtvProxy)
	endpointsHandler := endpoints.NewHandler(cfg, checker, keyStore)
	loraReg := loras.NewRegistry(cfg.LorasDir, cfg.TurboFL2VPath, cfg.TurboRef2VPath)
	attachLoraRegistry(loraReg, gateways, t2iProxy, i2iProxy, imageProxy, videoProxy, endpointsHandler)
	telemetryCollector := telemetry.NewCollector(
		npu5Ctrl,
		taskMgr,
		chatProxy,
		map[string]telemetry.InflightCounter{
			"llm": gateways.llm, "t2i": gateways.t2i, "i2i": gateways.i2i,
			"image": gateways.image, "video": gateways.video, "music": gateways.music,
		},
		[]telemetry.Endpoint{
			{ID: "llm", Name: "Qwen3.8-27B", BaseURL: cfg.LLMBaseURL},
			{ID: "z_image", Name: "Z-Image-Turbo", BaseURL: cfg.ZImageBaseURL},
			{ID: "qwen_edit", Name: "Qwen-Image-Edit-2511", BaseURL: cfg.QwenEditBaseURL},
			{ID: "image", Name: "MiniMax-H3-Image", BaseURL: cfg.ImageBaseURL},
			{ID: "video", Name: "MiniMax-H3", BaseURL: cfg.VideoBaseURL},
			{ID: "music", Name: "YuE2-3B", BaseURL: cfg.MusicBaseURL},
		},
	)

	mux := buildMux(authenticator, checker, endpointsHandler, npu5Ctrl, gateways, chatProxy, promptExpander, t2iProxy, i2iProxy, imageProxy, videoProxy, recastProxy, musicProxy, voiceCloneProxy, mtvProxy, taskMgr, store, loraReg, telemetryCollector)
	if n := videoProxy.ResumeFromFile(filepath.Join(cfg.DataDir, "resume_video_jobs.json")); n > 0 {
		log.Printf("[INFO] resumed %d upstream video job(s)", n)
	}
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
	videoMaxBodyBytes := cfg.MaxUploadBytes
	if videoMaxBodyBytes < 512<<20 {
		videoMaxBodyBytes = 512 << 20
	}
	videoGW, err := gateway.NewModelGateway(gateway.ModelRouteConfig{
		Target: keys.TargetVideo, DisplayName: "MiniMax-H3", Prefix: "/v1/video",
		UpstreamBase: cfg.VideoBaseURL, RespTimeout: cfg.VideoTaskTimeout, MaxBodyBytes: videoMaxBodyBytes,
	}, keyStore)
	if err != nil {
		return gatewaySet{}, err
	}
	musicGW, err := gateway.NewModelGateway(gateway.ModelRouteConfig{
		Target: keys.TargetMusic, DisplayName: "YuE2-3B", Prefix: "/v1/music",
		UpstreamBase: cfg.MusicBaseURL, RespTimeout: cfg.MusicTaskTimeout, MaxBodyBytes: cfg.MaxUploadBytes,
	}, keyStore)
	if err != nil {
		return gatewaySet{}, err
	}
	return gatewaySet{llm: llmGW, t2i: t2iGW, i2i: i2iGW, image: imageGW, video: videoGW, music: musicGW}, nil
}

func attachLoraRegistry(
	loraReg *loras.Registry,
	gateways gatewaySet,
	t2iProxy *proxy.T2IProxy,
	i2iProxy *proxy.I2IProxy,
	imageProxy *proxy.ImageProxy,
	videoProxy *proxy.VideoProxy,
	endpointsHandler *endpoints.Handler,
) {
	gateways.t2i.SetLoraRegistry(loraReg)
	gateways.i2i.SetLoraRegistry(loraReg)
	gateways.image.SetLoraRegistry(loraReg)
	gateways.video.SetLoraRegistry(loraReg)
	t2iProxy.SetLoraRegistry(loraReg)
	i2iProxy.SetLoraRegistry(loraReg)
	imageProxy.SetLoraRegistry(loraReg)
	videoProxy.SetLoraRegistry(loraReg)
	endpointsHandler.SetLoraRegistry(loraReg)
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
	recastProxy *proxy.RecastProxy,
	musicProxy *proxy.MusicProxy,
	voiceCloneProxy *proxy.VoiceCloneProxy,
	mtvProxy *proxy.MTVProxy,
	taskMgr *tasks.Manager,
	store *gallery.Store,
	loraReg *loras.Registry,
	telemetryCollector *telemetry.Collector,
) *http.ServeMux {
	if loraReg == nil {
		loraReg = loras.NewRegistry("", "", "")
	}
	if telemetryCollector == nil {
		telemetryCollector = telemetry.NewCollector(npu5Ctrl, taskMgr, chatProxy, nil, nil)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("/api/auth/login", authenticator.HandleLogin)
	mux.HandleFunc("/api/auth/logout", authenticator.HandleLogout)
	mux.HandleFunc("/api/auth/session", authenticator.HandleSession)

	mux.Handle("/api/status", authenticator.RequireAuth(http.HandlerFunc(checker.HandleStatus)))
	mux.Handle("/api/telemetry", authenticator.RequireAuth(http.HandlerFunc(telemetryCollector.HandleTelemetry)))
	mux.Handle("/api/npu5/status", authenticator.RequireAuth(http.HandlerFunc(npu5Ctrl.HandleStatus)))
	mux.Handle("/api/npu5/switch", authenticator.RequireAuth(http.HandlerFunc(npu5Ctrl.HandleSwitch)))
	mux.Handle("/api/endpoints", authenticator.RequireAuth(http.HandlerFunc(endpointsHandler.HandleEndpoints)))
	mux.Handle("/api/endpoints/keys", authenticator.RequireAuth(http.HandlerFunc(endpointsHandler.HandleUpdateKey)))
	mux.Handle("/api/loras", authenticator.RequireAuth(http.HandlerFunc(loraReg.HandleList)))
	mux.Handle("/api/chat/completions", authenticator.RequireAuth(http.HandlerFunc(chatProxy.HandleChat)))
	mux.Handle("/api/chat/parse-media", authenticator.RequireAuth(http.HandlerFunc(chatProxy.HandleParseMedia)))
	mux.Handle("/api/prompt/expand", authenticator.RequireAuth(http.HandlerFunc(promptExpander.HandleExpand)))
	mux.Handle("/api/t2i/tasks", authenticator.RequireAuth(http.HandlerFunc(t2iProxy.HandleSubmit)))
	mux.Handle("/api/i2i/tasks", authenticator.RequireAuth(http.HandlerFunc(i2iProxy.HandleSubmit)))
	mux.Handle("/api/images/tasks", authenticator.RequireAuth(http.HandlerFunc(imageProxy.HandleSubmit)))
	mux.Handle("/api/videos/tasks", authenticator.RequireAuth(http.HandlerFunc(videoProxy.HandleSubmit)))
	mux.Handle("/api/recast/tasks", authenticator.RequireAuth(http.HandlerFunc(recastProxy.HandleSubmit)))
	mux.Handle("/api/music/compose-prompt", authenticator.RequireAuth(http.HandlerFunc(promptExpander.HandleMusicCompose)))
	mux.Handle("/api/music/compose-from-image", authenticator.RequireAuth(http.HandlerFunc(musicProxy.HandleComposeFromImage)))
	mux.Handle("/api/music/plan", authenticator.RequireAuth(http.HandlerFunc(musicProxy.HandlePlan)))
	mux.Handle("/api/music/transcribe", authenticator.RequireAuth(http.HandlerFunc(musicProxy.HandleTranscribe)))
	mux.Handle("/api/music/voices", authenticator.RequireAuth(http.HandlerFunc(musicProxy.HandleVoices)))
	mux.Handle("/api/music/voices/", authenticator.RequireAuth(http.HandlerFunc(musicProxy.HandleVoices)))
	mux.Handle("/api/voiceclone/tasks", authenticator.RequireAuth(http.HandlerFunc(voiceCloneProxy.HandleSubmit)))
	mux.Handle("/api/music/tasks", authenticator.RequireAuth(http.HandlerFunc(musicProxy.HandleSubmit)))
	mux.Handle("/api/music/mtv/storyboard", authenticator.RequireAuth(http.HandlerFunc(mtvProxy.HandleStoryboard)))
	mux.Handle("/api/music/mtv/extract-lyrics", authenticator.RequireAuth(http.HandlerFunc(mtvProxy.HandleExtractLyrics)))
	mux.Handle("/api/music/mtv/tasks", authenticator.RequireAuth(http.HandlerFunc(mtvProxy.HandleSubmit)))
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
	mux.Handle("/art-fonts/", http.StripPrefix("/art-fonts/", http.FileServer(http.Dir("/app/art-fonts"))))
	mux.Handle("/watch/", share.NewHandler(store.BaseDir()))

	mux.Handle("/v1/llm/", gateways.llm)
	mux.Handle("/v1/t2i/", gateways.t2i)
	mux.Handle("/v1/i2i/", gateways.i2i)
	mux.Handle("/v1/image/", gateways.image)
	mux.Handle("/v1/video/", gateways.video)
	mux.Handle("/v1/music/", gateways.music)

	mux.Handle("/", web.NewHandler())
	return mux
}
