package api

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"onenginx/internal/platform"
	"onenginx/internal/store"
	"onenginx/internal/supervisor"
	"onenginx/internal/upload"
)

func (s *Server) certMap() (map[string]store.Certificate, error) {
	certs, err := s.store.ListCerts()
	if err != nil {
		return nil, err
	}
	m := map[string]store.Certificate{}
	for _, c := range certs {
		m[c.ID] = c
	}
	return m, nil
}

func (s *Server) syncNginx() error {
	sites, err := s.store.ListSites()
	if err != nil {
		return err
	}
	certs, err := s.certMap()
	if err != nil {
		return err
	}
	return s.rel.Sync(sites, certs)
}

// allocateSitePort 为站点分配一个对外可访问的空闲端口。
func (s *Server) allocateSitePort(excludeID string) (int, error) {
	sites, err := s.store.ListSites()
	if err != nil {
		return 0, err
	}
	used := map[int]bool{}
	for _, site := range sites {
		if site.ID != excludeID && site.Port > 0 {
			used[site.Port] = true
		}
	}
	for port := s.cfg.SitePortStart; port <= s.cfg.SitePortEnd; port++ {
		if used[port] {
			continue
		}
		ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
		if err != nil {
			continue
		}
		_ = ln.Close()
		return port, nil
	}
	return 0, fmt.Errorf("没有可用的站点端口（范围 %d-%d）", s.cfg.SitePortStart, s.cfg.SitePortEnd)
}

// certDomainSuffix 从证书域名推断可拼接的域名后缀，如 *.moya.dpdns.org -> .moya.dpdns.org。
func certDomainSuffix(domains []string) string {
	for _, d := range domains {
		d = strings.TrimPrefix(strings.TrimSpace(d), "*")
		if strings.HasPrefix(d, ".") {
			return d
		}
		if i := strings.Index(d, "."); i > 0 {
			return d[i:]
		}
	}
	return ""
}

func (s *Server) normalizeSitePort(site *store.Site) error {
	if store.IsProxyType(site.Type) {
		site.Port = 0
		site.InternalPort = 0
		if site.Type == "proxy" && strings.TrimSpace(site.TargetSiteID) != "" {
			target, err := s.store.GetSite(site.TargetSiteID)
			if err != nil || !store.IsSiteType(target.Type) || target.Port <= 0 {
				return fmt.Errorf("关联的目标站点不存在或尚未分配端口")
			}
			site.UpstreamScheme = "http"
			site.UpstreamHost = "127.0.0.1"
			site.UpstreamPort = target.Port
		}
		host := strings.TrimSpace(site.UpstreamHost)
		if host != "" {
			scheme := strings.ToLower(strings.TrimSpace(site.UpstreamScheme))
			if scheme != "https" {
				scheme = "http"
			}
			port := site.UpstreamPort
			if port <= 0 || port > 65535 {
				if scheme == "https" {
					port = 443
				} else {
					port = 80
				}
			}
			site.UpstreamScheme = scheme
			site.UpstreamPort = port
			site.Upstream = fmt.Sprintf("%s://%s:%d", scheme, host, port)
		}
		if site.CertID != "" {
			if cert, err := s.store.GetCert(site.CertID); err == nil && len(cert.Domains) > 0 {
				suffix := certDomainSuffix(cert.Domains)
				if suffix != "" {
					if !strings.HasPrefix(suffix, ".") {
						suffix = "." + suffix
					}
					for i, d := range site.Domains {
						if !strings.Contains(d, ".") {
							site.Domains[i] = d + suffix
						}
					}
				}
			}
		}
		return nil
	}
	if site.Port <= 0 {
		port, err := s.allocateSitePort(site.ID)
		if err != nil {
			return err
		}
		site.Port = port
	}
	if site.Port < 1024 || site.Port > 65535 {
		return fmt.Errorf("站点端口需在 1024-65535 之间")
	}
	// 域名与证书由反向代理统一管理
	site.Domains = []string{}
	site.CertID = ""
	site.ForceHTTPS = false
	return nil
}

// apply 持久化站点、同步进程并按最新配置校验重载 Nginx。
func (s *Server) apply(site *store.Site) error {
	if site.Enabled && supervisor.IsDynamic(site.Type) {
		site.Status = "running"
		site.StatusMessage = ""
		if err := s.sup.Start(site); err != nil {
			site.Status = "error"
			site.StatusMessage = err.Error()
			_ = s.store.SaveSite(site)
			return fmt.Errorf("启动服务失败: %w", err)
		}
	} else if site.Enabled {
		s.sup.Stop(site.ID)
		site.Status = "running"
		site.StatusMessage = ""
	} else {
		s.sup.Stop(site.ID)
		site.Status = "stopped"
		site.StatusMessage = ""
	}
	if err := s.store.SaveSite(site); err != nil {
		return err
	}
	if err := s.syncNginx(); err != nil {
		s.sup.Stop(site.ID)
		site.Status = "error"
		site.StatusMessage = err.Error()
		_ = s.store.SaveSite(site)
		return err
	}
	return nil
}

func (s *Server) listSites(w http.ResponseWriter, r *http.Request) {
	sites, err := s.store.ListSites()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	lanIP := platform.LanIP()
	out := make([]map[string]any, 0, len(sites))
	for _, site := range sites {
		out = append(out, s.decorateSite(site, lanIP))
	}
	writeJSON(w, out)
}

func (s *Server) getSite(w http.ResponseWriter, r *http.Request) {
	site, err := s.store.GetSite(r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, "站点不存在")
		return
	}
	writeJSON(w, s.decorateSite(*site, platform.LanIP()))
}

func (s *Server) createSite(w http.ResponseWriter, r *http.Request) {
	var site store.Site
	if err := decodeJSON(r, &site); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	if strings.TrimSpace(site.Name) == "" {
		writeErr(w, 400, "请填写站点名称")
		return
	}
	site.ID = shortID()
	site.Normalize()
	if err := s.normalizeSitePort(&site); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if site.SiteDir == "" {
		site.SiteDir = filepath.ToSlash(filepath.Join("sites", site.ID))
	}
	dir := s.cfg.ResolveDataPath(site.SiteDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeErr(w, 500, "创建站点目录失败: "+err.Error())
		return
	}
	if err := s.apply(&site); err != nil {
		s.publishEvent("sites", map[string]any{"site_id": site.ID, "reason": "create"})
		writeJSON(w, map[string]any{"site": s.decorateSite(site, platform.LanIP()), "warning": err.Error()})
		return
	}
	s.autoRefreshIcon(site)
	s.addActivity("success", "site", "创建站点「"+site.Name+"」")
	s.claw.Notify("site", "新站点已上线", "站点「"+site.Name+"」已创建并启用")
	s.publishEvent("sites", map[string]any{"site_id": site.ID, "reason": "create"})
	writeJSON(w, s.decorateSite(site, platform.LanIP()))
}

func (s *Server) updateSite(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	old, err := s.store.GetSite(id)
	if err != nil {
		writeErr(w, 404, "站点不存在")
		return
	}
	var updated store.Site
	if err := decodeJSON(r, &updated); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	updated.ID = id
	updated.CreatedAt = old.CreatedAt
	if updated.InternalPort == 0 {
		updated.InternalPort = old.InternalPort
	}
	if updated.Port == 0 && store.IsSiteType(updated.Type) {
		updated.Port = old.Port
	}
	updated.Normalize()
	if err := s.normalizeSitePort(&updated); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.apply(&updated); err != nil {
		s.publishEvent("sites", map[string]any{"site_id": id, "reason": "update"})
		writeJSON(w, map[string]any{"site": s.decorateSite(updated, platform.LanIP()), "warning": err.Error()})
		return
	}
	s.autoRefreshIcon(updated)
	s.addActivity("success", "site", "更新站点「"+updated.Name+"」配置")
	s.publishEvent("sites", map[string]any{"site_id": id, "reason": "update"})
	writeJSON(w, s.decorateSite(updated, platform.LanIP()))
}

func (s *Server) deleteSite(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	site, err := s.store.GetSite(id)
	if err != nil {
		writeErr(w, 404, "站点不存在")
		return
	}
	s.sup.Stop(id)
	if err := s.store.DeleteSite(id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	_ = s.icons.Clear(id)
	s.usage.Invalidate(s.siteDirPath(*site))
	if r.URL.Query().Get("remove_files") == "1" {
		dir := s.cfg.ResolveDataPath(site.SiteDir)
		sitesRoot, _ := filepath.Abs(s.cfg.SitesDir())
		abs, _ := filepath.Abs(dir)
		if abs != sitesRoot && strings.HasPrefix(abs, sitesRoot+string(os.PathSeparator)) {
			_ = os.RemoveAll(abs)
		}
	}
	if err := s.syncNginx(); err != nil {
		writeErr(w, 500, "Nginx 重载失败: "+err.Error())
		return
	}
	s.addActivity("info", "site", "删除站点「"+site.Name+"」")
	s.claw.Notify("site", "站点已删除", "站点「"+site.Name+"」及其配置已删除")
	s.publishEvent("sites", map[string]any{"site_id": id, "reason": "delete"})
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) siteAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	site, err := s.store.GetSite(id)
	if err != nil {
		writeErr(w, 404, "站点不存在")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	switch req.Action {
	case "start":
		site.Enabled = true
		if err := s.apply(site); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	case "stop":
		site.Enabled = false
		if err := s.apply(site); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	case "restart":
		s.sup.Stop(id)
		if err := s.apply(site); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	case "sync":
		if err := s.syncNginx(); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	default:
		writeErr(w, 400, "未知操作")
		return
	}
	latest, err := s.store.GetSite(id)
	if err != nil {
		writeErr(w, 404, "站点不存在")
		return
	}
	label := map[string]string{"start": "启动", "stop": "停止", "restart": "重启", "sync": "同步配置"}[req.Action]
	if label != "" {
		s.addActivity("success", "site", label+"站点「"+latest.Name+"」")
		if req.Action != "sync" {
			s.claw.Notify("site", "站点状态变更", "站点「"+latest.Name+"」已"+label)
		}
	}
	s.publishEvent("sites", map[string]any{"site_id": id, "reason": req.Action})
	writeJSON(w, s.decorateSite(*latest, platform.LanIP()))
}

func (s *Server) siteLogs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	name := r.URL.Query().Get("name")
	if name == "" {
		name = "app.log"
	}
	text, err := s.sup.ReadLog(id, name)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]any{"name": name, "content": text})
}

func (s *Server) uploadArchive(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(200 << 20); err != nil {
		writeErr(w, 400, "上传文件过大或格式错误")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeErr(w, 400, "请选择要上传的压缩包")
		return
	}
	defer file.Close()

	id := shortID()
	tmpDir := filepath.Join(s.cfg.DataDir, "tmp")
	_ = os.MkdirAll(tmpDir, 0o755)
	tmpPath := filepath.Join(tmpDir, id+"-"+filepath.Base(header.Filename))
	out, err := os.Create(tmpPath)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if _, err := io.Copy(out, io.LimitReader(file, 200<<20)); err != nil {
		_ = out.Close()
		writeErr(w, 500, err.Error())
		return
	}
	_ = out.Close()
	defer os.Remove(tmpPath)

	dest := filepath.Join(s.cfg.SitesDir(), id)
	files, err := upload.ExtractArchive(tmpPath, dest)
	if err != nil {
		_ = os.RemoveAll(dest)
		writeErr(w, 400, "解压失败: "+err.Error())
		return
	}
	det := upload.Detect(dest)
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = strings.TrimSuffix(header.Filename, filepath.Ext(header.Filename))
	}
	siteType := strings.TrimSpace(r.FormValue("type"))
	if siteType == "" {
		siteType = det.Type
	}
	site := &store.Site{
		ID: id, Name: name, Type: siteType, Enabled: true,
		SiteDir: filepath.ToSlash(filepath.Join("sites", id)),
		DocRoot: ".", BuildCommand: det.BuildCommand, StartCommand: det.StartCommand,
		SPA: siteType == "static", Description: det.Reason,
	}
	if err := s.normalizeSitePort(site); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := s.apply(site); err != nil {
		s.publishEvent("sites", map[string]any{"site_id": site.ID, "reason": "create"})
		writeJSON(w, map[string]any{"site": s.decorateSite(*site, platform.LanIP()), "detection": det, "files": len(files), "warning": err.Error()})
		return
	}
	s.autoRefreshIcon(*site)
	s.addActivity("success", "site", "上传项目并上线站点「"+site.Name+"」（"+strconv.Itoa(len(files))+" 个文件）")
	s.claw.Notify("site", "新站点已上线", "站点「"+site.Name+"」已上传并分配到端口 "+strconv.Itoa(site.Port))
	s.publishEvent("sites", map[string]any{"site_id": site.ID, "reason": "create"})
	writeJSON(w, map[string]any{"site": s.decorateSite(*site, platform.LanIP()), "detection": det, "files": len(files)})
}

func (s *Server) uploadFiles(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(200 << 20); err != nil {
		writeErr(w, 400, "上传失败")
		return
	}
	id := strings.TrimSpace(r.FormValue("site_id"))
	if id == "" {
		id = shortID()
	}
	site, err := s.store.GetSite(id)
	if err != nil {
		site = &store.Site{
			ID: id, Name: "上传目录 · " + id, Type: "static", Enabled: false,
			SiteDir: filepath.ToSlash(filepath.Join("sites", id)), DocRoot: ".", SPA: true,
		}
	}
	dir := s.cfg.ResolveDataPath(site.SiteDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	formFiles := r.MultipartForm.File["files"]
	paths := r.MultipartForm.Value["paths"]
	count := 0
	for i, fh := range formFiles {
		rel := ""
		if i < len(paths) {
			rel = paths[i]
		} else {
			rel = fh.Filename
		}
		target, err := upload.SafeJoin(dir, rel)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		src, err := fh.Open()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		_ = os.MkdirAll(filepath.Dir(target), 0o755)
		dst, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err == nil {
			_, err = io.Copy(dst, io.LimitReader(src, upload.MaxFileSize))
			_ = dst.Close()
		}
		_ = src.Close()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		count++
	}
	s.usage.Invalidate(dir)
	det := upload.Detect(dir)
	if site.StartCommand == "" && det.StartCommand != "" {
		site.StartCommand = det.StartCommand
	}
	if site.BuildCommand == "" && det.BuildCommand != "" {
		site.BuildCommand = det.BuildCommand
	}
	if err := s.normalizeSitePort(site); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := s.store.SaveSite(site); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.autoRefreshIcon(*site)
	s.addActivity("info", "site", "向站点「"+site.Name+"」上传 "+strconv.Itoa(count)+" 个文件")
	s.publishEvent("sites", map[string]any{"site_id": site.ID, "reason": "upload"})
	writeJSON(w, map[string]any{"site": s.decorateSite(*site, platform.LanIP()), "uploaded": count, "detection": det})
}

func splitCSV(s string) []string {	s = strings.TrimSpace(s)
	if s == "" {
		return []string{}
	}
	parts := strings.Split(s, ",")
	res := []string{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			res = append(res, p)
		}
	}
	return res
}

// autoRefreshIcon 在站点内容或配置变化后自动重新抓取图标（不覆盖自定义上传的图标）。
func (s *Server) autoRefreshIcon(site store.Site) {
	if s.icons.IsCustom(site.ID) {
		return
	}
	go func() {
		_ = s.icons.Refresh(site.ID, s.iconTargets(site))
	}()
}
