package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"onenginx/internal/api"
	"onenginx/internal/cert"
	"onenginx/internal/config"
	"onenginx/internal/nginx"
	"onenginx/internal/platform"
	"onenginx/internal/store"
	"onenginx/internal/supervisor"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	restoreSettings(cfg, st)
	drv := platform.New()
	rel := nginx.NewReloader(cfg, drv)
	sup := supervisor.New(cfg, drv, st)
	cm := cert.New(cfg, st)

	if err := rel.Sync(nil, nil); err != nil {
		log.Printf("启动 Nginx 失败: %v", err)
	}

	sites, err := st.ListSites()
	if err == nil {
		certs, _ := st.ListCerts()
		certMap := map[string]store.Certificate{}
		for _, c := range certs {
			certMap[c.ID] = c
		}
		for _, site := range sites {
			if !site.Enabled || !supervisor.IsDynamic(site.Type) {
				continue
			}
			if err := sup.Start(&site); err != nil {
				log.Printf("恢复站点 %s 失败: %v", site.Name, err)
				site.Status = "error"
				site.StatusMessage = err.Error()
				_ = st.SaveSite(&site)
			}
		}
		if err := rel.Sync(sites, certMap); err != nil {
			log.Printf("恢复站点配置失败: %v", err)
		}
	}

	srv, err := api.New(cfg, drv, st, sup, rel, cm)
	if err != nil {
		log.Fatalf("初始化 API 失败: %v", err)
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	defer bgCancel()
	srv.StartBackground(bgCtx)
	cm.StartRenewLoop()

	httpServer := &http.Server{
		Handler:          srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	listen4, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", cfg.AdminPort))
	if err != nil {
		log.Fatalf("管理端口 IPv4 监听失败: %v", err)
	}
	go func() {
		log.Printf("OneNginx 控制台已启动: http://127.0.0.1:%d  (平台: %s)", cfg.AdminPort, drv.Name())
		log.Printf("网关端口: HTTP %d / HTTPS %d，数据目录: %s，IPv6: %v", cfg.HTTPPort, cfg.HTTPSPort, cfg.DataDir, cfg.EnableIPv6)
		if err := httpServer.Serve(listen4); err != nil && err != http.ErrServerClosed {
			log.Fatalf("管理服务器启动失败: %v", err)
		}
	}()
	if cfg.EnableIPv6 {
		listen6, err := net.Listen("tcp6", fmt.Sprintf("[::]:%d", cfg.AdminPort))
		if err == nil {
			go func() { _ = httpServer.Serve(listen6) }()
		} else {
			log.Printf("管理端口 IPv6 监听失败: %v", err)
		}
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
	<-quit
	bgCancel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
	sup.StopAll()
	log.Println("OneNginx 已退出")
}

func restoreSettings(cfg *config.Config, st *store.Store) {
	if v := st.GetSetting("system_cert_dir", ""); v != "" {
		if info, err := os.Stat(v); err == nil && info.IsDir() {
			cfg.SystemCertDir = v
		}
	}
	if v := st.GetSetting("le_email", ""); v != "" {
		cfg.LeEmail = v
	}
	if v, err := strconv.Atoi(st.GetSetting("http_port", "")); err == nil && v > 0 {
		cfg.HTTPPort = v
	}
	if v, err := strconv.Atoi(st.GetSetting("https_port", "")); err == nil && v > 0 {
		cfg.HTTPSPort = v
	}
}
