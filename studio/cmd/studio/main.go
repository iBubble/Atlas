package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"srvor-studio/internal/ai"
	"srvor-studio/internal/auth"
	"srvor-studio/internal/config"
	"srvor-studio/internal/server"
	"srvor-studio/internal/storage"
	"srvor-studio/internal/tasks"
	"srvor-studio/internal/web"
)

func main() {
	envFile := flag.String("env", ".env", "可选环境变量配置文件路径")
	flag.Parse()

	cfg, err := config.Load(*envFile)
	if err != nil {
		log.Fatalf("加载运行配置失败: %v", err)
	}

	store, err := storage.NewStore(cfg.DataDir)
	if err != nil {
		log.Fatalf("初始化项目存储失败: %v", err)
	}

	authSvc := auth.New(cfg.Username, cfg.Password, cfg.SessionSecret, cfg.CookieSecure)
	tm := tasks.NewStudioManager(cfg.LogsDir)
	aiClient := ai.NewClient(cfg.LLMBaseURL, cfg.ZImageBaseURL, cfg.QwenEditBaseURL, cfg.VideoBaseURL, cfg.TurboFL2VPath, cfg.VideoTimeout)
	srv := server.New(cfg, authSvc, store, tm, aiClient, web.StaticHandler())

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("学生设计作业 AI 视频工坊 (srvor-studio) 启动监听: http://%s", cfg.ListenAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("HTTP 服务异常退出: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	log.Println("收到停机信号，正在优雅关闭服务…")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
}
