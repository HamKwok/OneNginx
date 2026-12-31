package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"onenginx/internal/config"
	"onenginx/internal/icon"
	"onenginx/internal/monitor"
	"onenginx/internal/platform"
	"onenginx/internal/store"
	"onenginx/internal/supervisor"
)

type linkedProxy struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	URL     string   `json:"url"`
	Domains []string `json:"domains"`
	Enabled bool     `json:"enabled"`
}

func siteProxyURL(p store.Site, cfg *config.Config) string {
	if len(p.Domains) == 0 {
		return ""
	}
	scheme, port := "http", cfg.HTTPPort
	if p.CertID != "" {
		scheme, port = "https", cfg.HTTPSPort
	}
	url := scheme + "://" + p.Domains[0]
	if (scheme == "http" && port != 80) || (scheme == "https" && port != 443) {
		url += ":" + strconv.Itoa(port)
	}
	return url
}

func (s *Server) proxiesForSite(siteID string) []linkedProxy {
	all, err := s.store.ListSites()
	if err != nil {
		return []linkedProxy{}
	}
	out := []linkedProxy{}
	for _, p := range all {
		if p.TargetSiteID != siteID {
			continue
		}
		out = append(out, linkedProxy{
			ID: p.ID, Name: p.Name, Type: p.Type,
			URL: siteProxyURL(p, s.cfg), Domains: p.Domains, Enabled: p.Enabled,
		})
	}
	return out
}

// probeHost 返回可用于本地健康探测/图标抓取的 Host 头。
func probeHost(domains []string) string {
	for _, d := range domains {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if strings.HasPrefix(d, "*.") {
			d = "probe" + d[1:]
		}
		return d
	}
	return ""
}

// iconTargets 生成图标抓取的本地候选入口。
func (s *Server) iconTargets(site store.Site) []icon.Target {
	if store.IsSiteType(site.Type) {
		if site.Port <= 0 {
			return nil
		}
		return []icon.Target{{URL: "http://127.0.0.1:" + strconv.Itoa(site.Port) + "/"}}
	}
	host := probeHost(site.Domains)
	if host == "" {
		return nil
	}
	targets := []icon.Target{{URL: "http://127.0.0.1:" + strconv.Itoa(s.cfg.HTTPPort) + "/", Host: host}}
	if site.CertID != "" || site.ForceHTTPS {
		targets = append(targets, icon.Target{URL: "https://127.0.0.1:" + strconv.Itoa(s.cfg.HTTPSPort) + "/", Host: host})
	}
	return targets
}

func (s *Server) siteBaseURL(site store.Site) string {
	if store.IsSiteType(site.Type) {
		if site.Port > 0 {
			return "http://127.0.0.1:" + strconv.Itoa(site.Port)
		}
		return ""
	}
	return siteProxyURL(site, s.cfg)
}

// siteDirPath 返回站点根目录（用于磁盘占用统计）。
func (s *Server) siteDirPath(site store.Site) string {
	if strings.TrimSpace(site.SiteDir) == "" {
		return filepath.Join(s.cfg.SitesDir(), site.ID)
	}
	return s.cfg.ResolveDataPath(site.SiteDir)
}

// siteMonitorData 汇总站点的进程、磁盘、健康与访问统计。
func (s *Server) siteMonitorData(site store.Site) map[string]any {
	// 访问统计
	acc := s.access.Site(site.ID)
	// 磁盘占用
	disk := s.usage.Dir(s.siteDirPath(site))
	// 健康探测
	health, hasHealth := s.prober.Get(site.ID)
	healthMap := map[string]any{"ok": false, "status_code": 0, "latency_ms": 0, "checked_at": nil}
	if hasHealth {
		healthMap["ok"] = health.OK
		healthMap["status_code"] = health.StatusCode
		healthMap["latency_ms"] = health.LatencyMS
		healthMap["checked_at"] = health.CheckedAt
		if health.Error != "" {
			healthMap["error"] = health.Error
		}
	}
	// 进程信息
	var proc map[string]any
	if site.Type == "python" || site.Type == "nodejs" || site.Type == "cpp" {
		running, internalPort, pid, startedAt := s.sup.Status(site.ID)
		info := platform.ProcessInfoOf(s.drv, pid)
		uptime := int64(0)
		if running && !startedAt.IsZero() {
			uptime = int64(time.Since(startedAt).Seconds())
		}
		proc = map[string]any{
			"running":       running,
			"pid":           pid,
			"cpu_percent":   info.CPUPercent,
			"rss":           info.RSS,
			"vmem":          info.VMem,
			"threads":       info.Threads,
			"handles":       info.Handles,
			"uptime_sec":    uptime,
			"restarts":      s.sup.Restarts(site.ID),
			"internal_port": internalPort,
			"command":       s.sup.Command(site.ID),
			"started_at":    startedAt,
		}
	}
	return map[string]any{
		"stats":   acc,
		"disk":    disk,
		"health":  healthMap,
		"process": proc,
	}
}

func (s *Server) decorateSite(site store.Site, lanIP string) map[string]any {
	m := map[string]any{}
	b, _ := json.Marshal(site)
	_ = json.Unmarshal(b, &m)
	url := ""
	if store.IsSiteType(site.Type) {
		url = "http://" + lanIP + ":" + strconv.Itoa(site.Port)
	} else {
		url = siteProxyURL(site, s.cfg)
	}
	m["url"] = url
	if site.Enabled && !supervisor.IsDynamic(site.Type) && site.Status != "error" {
		m["status"] = "running"
	}
	ipv6URL := ""
	if store.IsSiteType(site.Type) && s.cfg.EnableIPv6 {
		if v6 := platform.LanIPv6(); v6 != "" {
			ipv6URL = "http://[" + v6 + "]:" + strconv.Itoa(site.Port)
		}
	}
	m["ipv6_url"] = ipv6URL
	m["proxies"] = s.proxiesForSite(site.ID)
	mon := s.siteMonitorData(site)
	for k, v := range mon {
		m[k] = v
	}
	m["icon_url"] = s.icons.URL(site.ID)
	m["icon_info"] = s.icons.Info(site.ID)
	s.icons.EnsureAsync(site.ID, s.iconTargets(site))
	return m
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	sites, err := s.store.ListSites()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	perSite, sum := s.access.All(sites)
	writeJSON(w, map[string]any{
		"total": sum.Total, "today": sum.Today, "requests": sum.Requests,
		"last_visit": sum.LastVisit, "sites": perSite, "summary": sum,
		"system": s.drv.Stats(s.cfg.DataDir),
	})
}

// 保持 monitor 包类型引用，便于外部工具读取。
var _ monitor.AccessStats
