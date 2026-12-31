package api

import (
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"onenginx/internal/platform"
)

var startedAt = time.Now()

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	sites, err := s.store.ListSites()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	certs, err := s.store.ListCerts()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	lanIP := platform.LanIP()
	decorated := make([]map[string]any, 0, len(sites))
	running, errorsCount, enabledCount, healthy := 0, 0, 0, 0
	for _, site := range sites {
		d := s.decorateSite(site, lanIP)
		decorated = append(decorated, d)
		if site.Enabled {
			enabledCount++
		}
		if site.Enabled && site.Status != "error" {
			running++
		}
		if site.Enabled && site.Status == "error" {
			errorsCount++
		}
		if h, ok := d["health"].(map[string]any); ok {
			if okVal, _ := h["ok"].(bool); okVal {
				healthy++
			}
		}
	}
	testOut, testErr := s.drv.TestNginx(s.cfg.NginxBin, s.cfg.NginxDir(), s.cfg.MainConf())
	_, visits := s.access.All(sites)
	stats := s.drv.Stats(s.cfg.DataDir)
	expiring := 0
	soon := []map[string]any{}
	for _, c := range certs {
		if c.ExpiresAt.IsZero() {
			continue
		}
		days := int(math.Ceil(time.Until(c.ExpiresAt).Hours() / 24))
		if days <= 30 {
			expiring++
			soon = append(soon, map[string]any{
				"id": c.ID, "name": c.Name, "days_left": days, "expires_at": c.ExpiresAt,
			})
		}
	}
	writeJSON(w, map[string]any{
		"sites_total":            len(sites),
		"sites_running":          running,
		"sites_enabled":          enabledCount,
		"sites_error":            errorsCount,
		"sites_healthy":          healthy,
		"certs_total":            len(certs),
		"certs_expiring":         expiring,
		"certs_soon":             soon,
		"nginx_ok":               testErr == nil,
		"nginx_message":          strings.TrimSpace(testOut),
		"nginx_error":            s.rel.LastError(),
		"nginx_running":          s.drv.NginxRunning(s.cfg.NginxDir()),
		"nginx_process":          nginxProcessInfo(s),
		"platform":               s.drv.Name(),
		"data_dir":               s.cfg.DataDir,
		"http_port":              s.cfg.HTTPPort,
		"https_port":             s.cfg.HTTPSPort,
		"lan_ip":                 lanIP,
		"lan_ipv6":               platform.LanIPv6(),
		"ipv6_enabled":           s.cfg.EnableIPv6,
		"site_port_range":        []int{s.cfg.SitePortStart, s.cfg.SitePortEnd},
		"visits":                 visits,
		"system":                 stats,
		"history":                s.sampler.History(),
		"sites":                  decorated,
		"activity":               s.activity.List(24),
		"icon_auto_refresh":      s.iconAutoRefreshMinutes(),
		"uptime":                 time.Since(startedAt).Round(time.Second).String(),
		"uptime_seconds":         int64(time.Since(startedAt).Seconds()),
		"clawhub":                s.clawhubStatusBrief(),
		"generated_at":           time.Now(),
	})
}

func (s *Server) systemInfo(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			writeErr(w, 500, fmt.Sprint(rec))
		}
	}()
	runtimes := map[string]bool{}
	for _, bin := range []string{"python", "python3", "node", "npm", "g++", "gcc", "cmake", "make", "nginx"} {
		_, err := exec.LookPath(bin)
		runtimes[bin] = err == nil
	}
	writeJSON(w, map[string]any{
		"os":                  runtime.GOOS,
		"arch":                runtime.GOARCH,
		"nginx_bin":           s.cfg.NginxBin,
		"data_dir":            s.cfg.DataDir,
		"system_cert":         s.cfg.SystemCertsDir(),
		"lan_ip":              platform.LanIP(),
		"lan_ipv6":            platform.LanIPv6(),
		"ipv6_enabled":        s.cfg.EnableIPv6,
		"runtimes":            runtimes,
		"site_port_range":     []int{s.cfg.SitePortStart, s.cfg.SitePortEnd},
		"internal_port_range": []int{s.cfg.InternalPortStart, s.cfg.InternalPortEnd},
		"stats":               s.drv.Stats(s.cfg.DataDir),
		"nginx_process":       nginxProcessInfo(s),
		"uptime_seconds":      int64(time.Since(startedAt).Seconds()),
	})
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	all, err := s.store.AllSettings()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// 过滤 ClawHub 密钥等内部设置，避免在系统设置接口中泄露
	custom := map[string]string{}
	for k, v := range all {
		if strings.HasPrefix(k, "clawhub_") {
			continue
		}
		custom[k] = v
	}
	writeJSON(w, map[string]any{
		"system_cert_dir":      s.cfg.SystemCertsDir(),
		"le_email":             s.cfg.LeEmail,
		"http_port":            s.cfg.HTTPPort,
		"https_port":           s.cfg.HTTPSPort,
		"admin_port":           s.cfg.AdminPort,
		"nginx_bin":            s.cfg.NginxBin,
		"data_dir":             s.cfg.DataDir,
		"platform":             s.drv.Name(),
		"lan_ip":               platform.LanIP(),
		"lan_ipv6":             platform.LanIPv6(),
		"ipv6_enabled":         s.cfg.EnableIPv6,
		"site_port_range":      []int{s.cfg.SitePortStart, s.cfg.SitePortEnd},
		"nginx_error":          s.rel.LastError(),
		"icon_auto_refresh":    s.iconAutoRefreshMinutes(),
		"custom":               custom,
	})
}

func (s *Server) updateSettings(w http.ResponseWriter, r *http.Request) {
	var req map[string]any
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	s.mu.Lock()
	if v, ok := req["system_cert_dir"].(string); ok && strings.TrimSpace(v) != "" {
		dir := strings.TrimSpace(v)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			s.mu.Unlock()
			writeErr(w, 400, "系统证书目录不存在: "+dir)
			return
		}
		s.cfg.SystemCertDir = dir
		_ = s.store.SetSetting("system_cert_dir", dir)
	}
	if v, ok := req["le_email"].(string); ok {
		s.cfg.LeEmail = strings.TrimSpace(v)
		_ = s.store.SetSetting("le_email", s.cfg.LeEmail)
	}
	if v, ok := req["icon_auto_refresh"]; ok {
		if n, ok := toInt(v); ok {
			if n < 0 {
				n = 0
			}
			if n > 43200 {
				n = 43200
			}
			_ = s.store.SetSetting(settingIconAutoRefresh, strconv.Itoa(n))
		}
	}
	httpChanged := false
	if v, ok := req["http_port"].(float64); ok && v > 0 && v < 65536 {
		s.cfg.HTTPPort = int(v)
		_ = s.store.SetSetting("http_port", strconv.Itoa(s.cfg.HTTPPort))
		httpChanged = true
	}
	if v, ok := req["https_port"].(float64); ok && v > 0 && v < 65536 {
		s.cfg.HTTPSPort = int(v)
		_ = s.store.SetSetting("https_port", strconv.Itoa(s.cfg.HTTPSPort))
		httpChanged = true
	}
	s.mu.Unlock()

	if httpChanged {
		if err := s.syncNginx(); err != nil {
			writeErr(w, 500, "更新端口后 Nginx 重载失败: "+err.Error())
			return
		}
		s.publishEvent("sites", map[string]any{"reason": "settings"})
	}
	s.addActivity("info", "system", "系统设置已更新")
	s.publishEvent("settings", map[string]any{})
	s.getSettings(w, r)
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(n))
		return i, err == nil
	}
	return 0, false
}

func (s *Server) reloadNginx(w http.ResponseWriter, r *http.Request) {
	if err := s.syncNginx(); err != nil {
		s.addActivity("error", "nginx", "Nginx 配置校验或热重载失败: "+err.Error())
		s.claw.Notify("nginx", "Nginx 配置错误", err.Error())
		writeErr(w, 500, err.Error())
		return
	}
	s.addActivity("success", "nginx", "Nginx 配置校验通过并已热重载")
	s.publishEvent("sites", map[string]any{"reason": "reload"})
	writeJSON(w, map[string]any{"ok": true, "message": "Nginx 配置校验通过并已热重载"})
}

func (s *Server) createBackup() (string, int, error) {
	name := time.Now().Format("20060102-150405")
	dir := filepath.Join(s.cfg.BackupsDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, err
	}
	data, err := os.ReadFile(s.cfg.DBPath())
	if err != nil {
		return "", 0, fmt.Errorf("备份数据库失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "onenginx.db"), data, 0o600); err != nil {
		return "", 0, err
	}
	files, _ := filepath.Glob(filepath.Join(s.cfg.ConfDir(), "*.conf"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err == nil {
			_ = os.WriteFile(filepath.Join(dir, filepath.Base(f)), b, 0o644)
		}
	}
	return dir, len(files) + 1, nil
}

func (s *Server) backup(w http.ResponseWriter, r *http.Request) {
	dir, count, err := s.createBackup()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	msg := fmt.Sprintf("已备份至 %s（%d 个文件）", dir, count)
	s.addActivity("success", "backup", msg)
	s.claw.Notify("backup", "配置备份完成", msg)
	writeJSON(w, map[string]any{"ok": true, "path": dir, "files": count, "message": msg})
}

type backupItem struct {
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	Files     int       `json:"files"`
	SizeBytes int64     `json:"size_bytes"`
	ModTime   time.Time `json:"mod_time"`
}

func (s *Server) listBackups(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir(s.cfg.BackupsDir())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	items := []backupItem{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(s.cfg.BackupsDir(), e.Name())
		if _, err := os.Stat(filepath.Join(dir, "onenginx.db")); err != nil {
			continue
		}
		item := backupItem{Name: e.Name(), Path: dir}
		if info, err := e.Info(); err == nil {
			item.ModTime = info.ModTime()
		}
		_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			item.Files++
			item.SizeBytes += info.Size()
			return nil
		})
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name > items[j].Name })
	writeJSON(w, map[string]any{"items": items, "dir": s.cfg.BackupsDir()})
}

func (s *Server) clawhubStatusBrief() map[string]any {
	st := s.claw.Status()
	return map[string]any{
		"configured":       st.Configured,
		"polling":          st.Polling,
		"push_enabled":     st.PushEnabled,
		"commands_enabled": st.CommandsEnabled,
		"last_error":       st.LastError,
		"last_inbound_at":  st.LastInboundAt,
	}
}
