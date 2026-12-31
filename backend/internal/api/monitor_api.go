package api

import (
	"context"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"onenginx/internal/nginx"
	"onenginx/internal/platform"
	"onenginx/internal/store"
)

const settingIconAutoRefresh = "icon_auto_refresh_minutes"

func (s *Server) iconAutoRefreshMinutes() int {
	raw := strings.TrimSpace(s.store.GetSetting(settingIconAutoRefresh, "1440"))
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 1440
	}
	return n
}

func (s *Server) siteConfig(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	site, err := s.store.GetSite(id)
	if err != nil {
		writeErr(w, 404, "站点不存在")
		return
	}
	certs, err := s.certMap()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	gen := nginx.New(s.cfg)
	text, err := gen.Render(*site, certs)
	if err != nil {
		writeErr(w, 500, "生成配置失败: "+err.Error())
		return
	}
	prefix := "# 站点未启用，以下为启用后将生成的配置\n"
	if !site.Enabled {
		text = prefix + text
	}
	writeJSON(w, map[string]any{"site_id": site.ID, "name": site.Name, "enabled": site.Enabled, "config": text})
}

func (s *Server) siteHealth(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	site, err := s.store.GetSite(id)
	if err != nil {
		writeErr(w, 404, "站点不存在")
		return
	}
	h := s.prober.Probe(*site, s.cfg)
	s.publishEvent("sites", map[string]any{"site_id": id, "reason": "health"})
	writeJSON(w, h)
}

func (s *Server) probeLoop(ctx context.Context) {
	timer := time.NewTimer(800 * time.Millisecond)
	select {
	case <-ctx.Done():
		timer.Stop()
		return
	case <-timer.C:
	}
	run := func() {
		sites, err := s.store.ListSites()
		if err != nil {
			return
		}
		s.prober.ProbeAll(sites, s.cfg)
		s.publishEvent("monitor", map[string]any{"reason": "health"})
	}
	run()
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

func (s *Server) alertLoop(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	// 启动后稍等采样器积累数据
	first := time.NewTimer(20 * time.Second)
	defer first.Stop()
	select {
	case <-ctx.Done():
		return
	case <-first.C:
	}
	for {
		s.checkAlerts()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) bumpAlert(key string, active bool) int {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	if !active {
		delete(s.alertState, key)
		return 0
	}
	s.alertState[key]++
	return s.alertState[key]
}

func (s *Server) checkAlerts() {
	latest := s.sampler.Latest()
	check := func(key, label, unit string, value, threshold float64, count int) {
		n := s.bumpAlert("res:"+key, value >= threshold)
		if n == count {
			msg := label + " 持续高于阈值：" + strconv.FormatFloat(value, 'f', 1, 64) + unit + "（阈值 " + strconv.FormatFloat(threshold, 'f', 0, 64) + unit + "）"
			s.addActivity("warn", "system", msg)
			s.claw.Notify("resource", "资源使用率告警", msg)
		}
	}
	check("cpu", "CPU 使用率", "%", latest.CPU, 90, 4)
	check("mem", "内存使用率", "%", latest.Mem, 90, 4)
	check("disk", "磁盘使用率", "%", latest.Disk, 90, 4)

	// 站点健康
	sites, err := s.store.ListSites()
	if err == nil {
		for _, site := range sites {
			if !site.Enabled {
				continue
			}
			h, ok := s.prober.Get(site.ID)
			if !ok {
				continue
			}
			n := s.bumpAlert("down:"+site.ID, !h.OK)
			if n == 2 {
				reason := h.Error
				if reason == "" {
					reason = "HTTP " + strconv.Itoa(h.StatusCode)
				}
				msg := "站点「" + site.Name + "」健康检查连续失败：" + reason
				s.addActivity("warn", "site", msg)
				s.claw.Notify("site", "站点无法访问", msg)
			}
		}
	}

	// 证书到期
	certs, err := s.store.ListCerts()
	if err == nil {
		today := time.Now().Format("2006-01-02")
		for _, c := range certs {
			if c.ExpiresAt.IsZero() {
				continue
			}
			days := int(math.Ceil(time.Until(c.ExpiresAt).Hours() / 24))
			if days > 14 {
				continue
			}
			s.alertMu.Lock()
			notified := s.certAlert[c.ID] == today
			if !notified {
				s.certAlert[c.ID] = today
			}
			s.alertMu.Unlock()
			if notified {
				continue
			}
			level := "warn"
			title := "证书即将到期"
			if days <= 0 {
				level = "error"
				title = "证书已过期"
			}
			msg := "证书「" + c.Name + "」将在 " + strconv.Itoa(days) + " 天后到期（" + c.ExpiresAt.Format("2006-01-02") + "）"
			if days <= 0 {
				msg = "证书「" + c.Name + "」已过期（" + c.ExpiresAt.Format("2006-01-02") + "）"
			}
			s.addActivity(level, "cert", msg)
			s.claw.Notify("cert", title, msg)
		}
	}
}

func (s *Server) iconAutoLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			minutes := s.iconAutoRefreshMinutes()
			if minutes <= 0 {
				continue
			}
			maxAge := time.Duration(minutes) * time.Minute
			sites, err := s.store.ListSites()
			if err != nil {
				continue
			}
			sem := make(chan struct{}, 4)
			var wg sync.WaitGroup
			changed := false
			var mu sync.Mutex
			for _, site := range sites {
				if s.icons.IsCustom(site.ID) {
					continue
				}
				age := s.icons.Age(site.ID)
				if !age.IsZero() && time.Since(age) < maxAge {
					continue
				}
				wg.Add(1)
				sem <- struct{}{}
				go func(site store.Site) {
					defer wg.Done()
					defer func() { <-sem }()
					if refreshed, err := s.icons.RefreshIfStale(site.ID, s.iconTargets(site), maxAge); err == nil && refreshed {
						mu.Lock()
						changed = true
						mu.Unlock()
					}
				}(site)
			}
			wg.Wait()
			if changed {
				s.publishEvent("sites", map[string]any{"reason": "icons"})
			}
		}
	}
}

func nginxProcessInfo(s *Server) map[string]any {
	pidPath := filepath.Join(s.cfg.NginxDir(), "nginx.pid")
	data, err := os.ReadFile(pidPath)
	if err != nil {
		return map[string]any{"running": false, "pid": 0}
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return map[string]any{"running": false, "pid": 0}
	}
	info := platform.ProcessInfoOf(s.drv, pid)
	return map[string]any{
		"running":     info.Running,
		"pid":         pid,
		"cpu_percent": info.CPUPercent,
		"rss":         info.RSS,
		"vmem":        info.VMem,
		"threads":     info.Threads,
		"handles":     info.Handles,
		"uptime_sec":  info.UptimeSec,
	}
}

func readFileTail(path string, maxBytes int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	start := int64(0)
	if info.Size() > maxBytes {
		start = info.Size() - maxBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	data, _ := io.ReadAll(f)
	text := string(data)
	if start > 0 {
		if i := strings.Index(text, "\n"); i >= 0 {
			text = text[i+1:]
		}
	}
	return text
}

func (s *Server) nginxLogs(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	path := ""
	switch name {
	case "error":
		path = filepath.Join(s.cfg.NginxDir(), "error.log")
	case "access":
		path = filepath.Join(s.cfg.NginxDir(), "access.log")
	default:
		writeErr(w, 400, "不支持的日志类型")
		return
	}
	writeJSON(w, map[string]any{"name": name, "path": path, "content": readFileTail(path, 96<<10)})
}

var _ = context.Background
