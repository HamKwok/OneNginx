package nginx

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"onenginx/internal/config"
	"onenginx/internal/platform"
	"onenginx/internal/store"
)

// Reloader 通过 staging 目录先校验完整配置，再原子替换并热重载，失败时回滚。
type Reloader struct {
	cfg       *config.Config
	drv       platform.Driver
	gen       *Generator
	mu        sync.Mutex
	lastError string
}

func NewReloader(cfg *config.Config, drv platform.Driver) *Reloader {
	return &Reloader{cfg: cfg, drv: drv, gen: New(cfg)}
}

func (r *Reloader) LastError() string { return r.lastError }

func (r *Reloader) Sync(sites []store.Site, certs map[string]store.Certificate) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := r.gen.EnsureBase(); err != nil {
		return fmt.Errorf("初始化 Nginx 主配置失败: %w", err)
	}
	staging := filepath.Join(r.cfg.NginxDir(), "staging")
	backup := filepath.Join(r.cfg.NginxDir(), "rollback")
	_ = os.RemoveAll(staging)
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return err
	}
	stagingMain := filepath.Join(r.cfg.NginxDir(), "staging-main.conf")
	if err := os.WriteFile(stagingMain,
		[]byte(r.gen.mainConf(filepath.Join(staging, "*.conf"))), 0o644); err != nil {
		return err
	}

	for _, site := range sites {
		if !site.Enabled {
			continue
		}
		text, err := r.gen.Render(site, certs)
		if err != nil {
			return fmt.Errorf("生成站点 %s 配置失败: %w", site.Name, err)
		}
		name := fmt.Sprintf("site-%s.conf", site.ID)
		if err := os.WriteFile(filepath.Join(staging, name), []byte(text), 0o644); err != nil {
			return err
		}
	}
	defaultConf, err := r.gen.DefaultServerConf()
	if err != nil {
		return fmt.Errorf("生成默认拒绝 server 失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(staging, "000-default.conf"), []byte(defaultConf), 0o644); err != nil {
		return err
	}

	out, err := r.drv.TestNginx(r.cfg.NginxBin, r.cfg.NginxDir(), stagingMain)
	if err != nil {
		r.lastError = strings.TrimSpace(out)
		return fmt.Errorf("Nginx 配置校验未通过，已保留原配置：\n%s", strings.TrimSpace(out))
	}

	_ = os.RemoveAll(backup)
	if err := os.MkdirAll(backup, 0o755); err != nil {
		return err
	}
	confDir := r.cfg.ConfDir()
	oldFiles, _ := filepath.Glob(filepath.Join(confDir, "*.conf"))
	for _, f := range oldFiles {
		if data, err := os.ReadFile(f); err == nil {
			_ = os.WriteFile(filepath.Join(backup, filepath.Base(f)), data, 0o644)
		}
	}
	for _, f := range oldFiles {
		_ = os.Remove(f)
	}
	stagedFiles, _ := filepath.Glob(filepath.Join(staging, "*.conf"))
	for _, f := range stagedFiles {
		data, err := os.ReadFile(f)
		if err != nil {
			r.restore(backup, confDir)
			return err
		}
		if err := os.WriteFile(filepath.Join(confDir, filepath.Base(f)), data, 0o644); err != nil {
			r.restore(backup, confDir)
			return err
		}
	}
	_ = os.RemoveAll(staging)

	if r.nginxRunning() {
		out, err := r.drv.ReloadNginx(r.cfg.NginxBin, r.cfg.NginxDir(), r.cfg.MainConf())
		if err != nil {
			r.restore(backup, confDir)
			r.lastError = strings.TrimSpace(out)
			return fmt.Errorf("Nginx 重载失败，已回滚配置：\n%s", strings.TrimSpace(out))
		}
	} else {
		if err := r.drv.StartNginx(r.cfg.NginxBin, r.cfg.NginxDir(), r.cfg.MainConf()); err != nil {
			r.restore(backup, confDir)
			return fmt.Errorf("Nginx 启动失败: %w", err)
		}
	}
	r.lastError = ""
	return nil
}

func (r *Reloader) restore(backup, confDir string) {
	_ = os.RemoveAll(confDir)
	_ = os.MkdirAll(confDir, 0o755)
	files, _ := filepath.Glob(filepath.Join(backup, "*.conf"))
	for _, f := range files {
		if data, err := os.ReadFile(f); err == nil {
			_ = os.WriteFile(filepath.Join(confDir, filepath.Base(f)), data, 0o644)
		}
	}
}

func (r *Reloader) nginxRunning() bool {
	return r.drv.NginxRunning(r.cfg.NginxDir())
}
