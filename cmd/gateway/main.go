package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/kesry/ai-workbranch/internal/backup"
	"github.com/kesry/ai-workbranch/internal/config"
	"github.com/kesry/ai-workbranch/internal/projects"
	"github.com/kesry/ai-workbranch/internal/releases"
	"github.com/kesry/ai-workbranch/internal/server"
)

// version 由 CI 通过 -ldflags -X main.version=... 注入。
var version = "dev"

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		time.Local = loc
	} else {
		time.Local = time.FixedZone("Asia/Shanghai", 8*3600)
	}

	dataDir := envOr("GATEWAY_DATA_DIR", "/data")
	consoleListen := envOr("GATEWAY_LISTEN", "127.0.0.1:18080")
	proxyListen := envOr("GATEWAY_PROXY_LISTEN", "127.0.0.1:18081")
	if v := os.Getenv("GATEWAY_VERSION"); v != "" {
		version = v
	}
	for _, dir := range []string{dataDir, filepath.Join(dataDir, "logs"), filepath.Join(dataDir, "backups"), filepath.Join(dataDir, "tmp")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatalf("创建数据目录失败: %v", err)
		}
	}

	store, err := config.NewStore(filepath.Join(dataDir, "config.json"))
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	gh := releases.NewClient()
	pm, err := projects.NewManager(dataDir, store, gh)
	if err != nil {
		log.Fatalf("初始化项目管理器失败: %v", err)
	}
	bm := backup.NewManager(dataDir, store, pm)
	password, err := server.ResolvePassword(dataDir)
	if err != nil {
		log.Fatalf("初始化控制台密码失败: %v", err)
	}
	srv, err := server.New(store, pm, bm, password, dataDir, version)
	if err != nil {
		log.Fatalf("初始化 HTTP 服务失败: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pm.StartAll()
	go pm.RunScheduler(ctx)
	go bm.RunScheduler(ctx)
	go func() {
		select {
		case <-time.After(5 * time.Second):
			c, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			if err := pm.CheckUpdates(c); err != nil {
				log.Printf("首次检查更新失败: %v", err)
			}
		case <-ctx.Done():
		}
	}()

	consoleServer := &http.Server{
		Addr:              consoleListen,
		Handler:           srv.ConsoleHandler(),
		ReadHeaderTimeout: 15 * time.Second,
	}
	proxyServer := &http.Server{
		Addr:              proxyListen,
		Handler:           srv.ProjectHandler(),
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = consoleServer.Shutdown(shutdownCtx)
		_ = proxyServer.Shutdown(shutdownCtx)
	}()

	log.Printf("AI 网关已启动：控制台 %s，项目代理 %s，数据目录 %s，版本 %s", consoleListen, proxyListen, dataDir, version)
	errCh := make(chan error, 2)
	go func() { errCh <- consoleServer.ListenAndServe() }()
	go func() { errCh <- proxyServer.ListenAndServe() }()
	for i := 0; i < 2; i++ {
		err := <-errCh
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("HTTP 服务退出: %v", err)
			stop()
		}
	}
	// ListenAndServe 返回后再停项目进程，避免主进程提前退出留下孤儿进程。
	pm.Shutdown()
}
