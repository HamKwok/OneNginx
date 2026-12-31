package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"onenginx/internal/clawhub"
	"onenginx/internal/store"
)

type commandDoc struct {
	Cmd     string   `json:"cmd"`
	Aliases []string `json:"aliases"`
	Args    string   `json:"args"`
	Desc    string   `json:"desc"`
}

var clawhubCommands = []commandDoc{
	{Cmd: "/help", Aliases: []string{"/帮助"}, Desc: "查看全部可用命令"},
	{Cmd: "/status", Aliases: []string{"/状态", "/overview", "/概览"}, Desc: "宿主机资源、Nginx 与站点运行概况"},
	{Cmd: "/sites", Aliases: []string{"/站点"}, Desc: "列出全部站点及其状态、资源占用与访问量"},
	{Cmd: "/site", Aliases: []string{"/详情"}, Args: "<站点名或ID>", Desc: "查看单个站点的详细监控、进程与访问信息"},
	{Cmd: "/start", Aliases: []string{"/启动"}, Args: "<站点名>", Desc: "启动站点"},
	{Cmd: "/stop", Aliases: []string{"/停止"}, Args: "<站点名>", Desc: "停止站点"},
	{Cmd: "/restart", Aliases: []string{"/重启"}, Args: "<站点名>", Desc: "重启站点（重建 Nginx 配置并重启进程）"},
	{Cmd: "/logs", Aliases: []string{"/日志"}, Args: "<站点名> [app|build|access|error] [行数]", Desc: "查看站点日志尾部（默认 20 行，最多 60 行）"},
	{Cmd: "/health", Aliases: []string{"/巡检"}, Desc: "立即对所有启用站点执行 HTTP 健康检查"},
	{Cmd: "/certs", Aliases: []string{"/证书"}, Desc: "查看证书库及剩余有效期"},
	{Cmd: "/reload", Aliases: []string{"/重载"}, Desc: "校验并热重载 Nginx 配置"},
	{Cmd: "/backup", Aliases: []string{"/备份"}, Desc: "立即备份数据库与 Nginx 配置"},
	{Cmd: "/backups", Aliases: []string{"/备份列表"}, Desc: "查看最近的配置备份"},
	{Cmd: "/icons", Aliases: []string{"/图标", "/刷新图标"}, Args: "[all|站点名]", Desc: "刷新全部或指定站点的网站图标"},
	{Cmd: "/push", Aliases: []string{"/alerts", "/推送"}, Args: "on|off", Desc: "开启或关闭主动事件推送"},
	{Cmd: "/ping", Aliases: []string{}, Desc: "连通性测试，返回 pong"},
}

func (s *Server) getClawhubConfig(w http.ResponseWriter, r *http.Request) {
	cfg := clawhub.LoadConfig(s.store)
	writeJSON(w, cfg)
}

func (s *Server) updateClawhubConfig(w http.ResponseWriter, r *http.Request) {
	var req clawhub.Config
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	old := clawhub.LoadConfig(s.store)
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	req.ServiceID = strings.TrimSpace(req.ServiceID)
	req.Token = strings.TrimSpace(req.Token)
	if req.BaseURL != "" {
		u, err := url.Parse(req.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			writeErr(w, 400, "API 地址格式不正确，应形如 https://clawhub.example.com")
			return
		}
	}
	if req.Events == nil {
		req.Events = old.Events
	}
	if err := clawhub.SaveConfig(s.store, req); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if old.ServiceID != req.ServiceID || old.BaseURL != req.BaseURL {
		s.claw.ResetCursor()
	}
	s.addActivity("info", "clawhub", "ClawHub 推送配置已更新")
	s.publishEvent("clawhub", map[string]any{})
	writeJSON(w, map[string]any{"ok": true, "config": clawhub.LoadConfig(s.store), "status": s.claw.Status()})
}

func (s *Server) testClawhub(w http.ResponseWriter, r *http.Request) {
	cfg := clawhub.LoadConfig(s.store)
	if cfg.BaseURL == "" || cfg.ServiceID == "" || cfg.Token == "" {
		writeErr(w, 400, "请先填写并保存 API 地址、服务 ID 与 Token")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	text := fmt.Sprintf("【OneNginx】连接测试成功\n主机：%s\n时间：%s", s.hostnameLabel(), time.Now().Format("2006-01-02 15:04:05"))
	if err := s.claw.SendText(ctx, text); err != nil {
		writeErr(w, 400, "发送失败: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "message": "测试消息已发送到 ClawHub，请在对应会话中查看"})
}

func (s *Server) hostnameLabel() string {
	st := s.drv.Stats(s.cfg.DataDir)
	if st.Hostname != "" {
		return st.Hostname + " (" + st.LanIP + ")"
	}
	return st.LanIP
}

func (s *Server) clawhubStatus(w http.ResponseWriter, r *http.Request) {
	st := s.claw.Status()
	writeJSON(w, map[string]any{
		"status":   st,
		"config":   clawhub.LoadConfig(s.store),
		"commands": clawhubCommands,
	})
}

func (s *Server) resetClawhubCursor(w http.ResponseWriter, r *http.Request) {
	s.claw.ResetCursor()
	s.addActivity("info", "clawhub", "已重置 ClawHub 命令游标（下一轮将重新定位到最新消息）")
	s.publishEvent("clawhub", map[string]any{})
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) clearClawhubLogs(w http.ResponseWriter, r *http.Request) {
	s.claw.ClearLogs()
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) clawhubCommandDocs() []commandDoc { return clawhubCommands }

func commandAliasMap() map[string]string {
	m := map[string]string{"help": "help", "帮助": "help", "?": "help"}
	add := func(canonical string, aliases ...string) {
		m[canonical] = canonical
		for _, a := range aliases {
			m[a] = canonical
		}
	}
	add("status", "状态", "overview", "概览")
	add("sites", "站点")
	add("site", "详情")
	add("start", "启动")
	add("stop", "停止")
	add("restart", "重启")
	add("logs", "日志")
	add("health", "巡检")
	add("certs", "证书")
	add("reload", "重载")
	add("backup", "备份")
	add("backups", "备份列表")
	add("icons", "图标", "刷新图标")
	add("push", "alerts", "推送")
	add("ping")
	return m
}

func (s *Server) handleClawhubCommand(ctx context.Context, msg clawhub.Message) string {
	text := strings.TrimSpace(msg.Text)
	// 容忍 "@机器人 /命令" 形式
	if strings.HasPrefix(text, "@") {
		if i := strings.IndexAny(text, " \t\n"); i > 0 {
			text = strings.TrimSpace(text[i+1:])
		}
	}
	text = strings.TrimLeft(text, "/／")
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return s.clawhubHelpText()
	}
	rawCmd := strings.ToLower(fields[0])
	args := fields[1:]
	aliasMap := commandAliasMap()
	cmd, ok := aliasMap[rawCmd]
	if !ok {
		return "未识别的命令：" + fields[0] + "\n发送 /help 查看全部可用命令"
	}
	s.addActivity("info", "clawhub", "收到远程命令："+strings.Join(fields, " "))

	switch cmd {
	case "help":
		return s.clawhubHelpText()
	case "ping":
		return "pong · " + time.Now().Format("15:04:05")
	case "status":
		return s.cmdStatus()
	case "sites":
		return s.cmdSites()
	case "site":
		if len(args) == 0 {
			return "用法：/site <站点名或ID>"
		}
		return s.cmdSite(strings.Join(args, " "))
	case "start", "stop", "restart":
		if len(args) == 0 {
			return "用法：/" + cmd + " <站点名或ID>"
		}
		return s.cmdSiteAction(cmd, strings.Join(args, " "))
	case "logs":
		if len(args) == 0 {
			return "用法：/logs <站点名> [app|build|access|error] [行数]"
		}
		return s.cmdLogs(args)
	case "health":
		return s.cmdHealth()
	case "certs":
		return s.cmdCerts()
	case "reload":
		if err := s.syncNginx(); err != nil {
			s.addActivity("error", "nginx", "远程重载失败："+err.Error())
			return "重载失败：" + err.Error()
		}
		s.addActivity("success", "nginx", "通过 ClawHub 远程重载 Nginx 成功")
		s.publishEvent("sites", map[string]any{"reason": "reload"})
		return "Nginx 配置校验通过，已热重载"
	case "backup":
		dir, count, err := s.createBackup()
		if err != nil {
			return "备份失败：" + err.Error()
		}
		msg := fmt.Sprintf("已备份 %d 个文件至 %s", count, dir)
		s.addActivity("success", "backup", msg)
		return msg
	case "backups":
		return s.cmdBackups()
	case "icons":
		return s.cmdIcons(ctx, args)
	case "push":
		return s.cmdPush(args)
	}
	return "未识别的命令"
}

func (s *Server) clawhubHelpText() string {
	var b strings.Builder
	b.WriteString("OneNginx 远程命令\n")
	for _, c := range clawhubCommands {
		b.WriteString("• " + c.Cmd)
		if c.Args != "" {
			b.WriteString(" " + c.Args)
		}
		if len(c.Aliases) > 0 {
			b.WriteString("（" + strings.Join(c.Aliases, " ") + "）")
		}
		b.WriteString(" — " + c.Desc + "\n")
	}
	b.WriteString("提示：也可以不带 / 直接发送「状态」「站点」等中文命令")
	return strings.TrimRight(b.String(), "\n")
}

func siteStatusLabel(site store.Site) string {
	if !site.Enabled {
		return "已停止"
	}
	if site.Status == "error" {
		return "异常"
	}
	return "运行中"
}

func formatBytes(n uint64) string {
	if n == 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v := float64(n)
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f %s", v, units[i])
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

func formatDuration(sec int64) string {
	if sec <= 0 {
		return "-"
	}
	d := sec / 86400
	h := (sec % 86400) / 3600
	m := (sec % 3600) / 60
	parts := []string{}
	if d > 0 {
		parts = append(parts, strconv.FormatInt(d, 10)+"天")
	}
	if h > 0 {
		parts = append(parts, strconv.FormatInt(h, 10)+"小时")
	}
	if m > 0 || len(parts) == 0 {
		parts = append(parts, strconv.FormatInt(m, 10)+"分钟")
	}
	return strings.Join(parts, "")
}

func (s *Server) cmdStatus() string {
	sites, err := s.store.ListSites()
	if err != nil {
		return "读取站点失败：" + err.Error()
	}
	certs, _ := s.store.ListCerts()
	st := s.drv.Stats(s.cfg.DataDir)
	latest := s.sampler.Latest()
	running, stopped, errCount, unhealthy := 0, 0, 0, 0
	for _, site := range sites {
		if !site.Enabled {
			stopped++
			continue
		}
		if site.Status == "error" {
			errCount++
		} else {
			running++
		}
		if h, ok := s.prober.Get(site.ID); ok && !h.OK {
			unhealthy++
		}
	}
	nginxText := "正常"
	if !s.drv.NginxRunning(s.cfg.NginxDir()) {
		nginxText = "未运行"
	}
	var b strings.Builder
	b.WriteString("OneNginx 运行概览\n")
	b.WriteString(fmt.Sprintf("主机：%s (%s %s)\n", st.Hostname, st.OSName, st.LanIP))
	b.WriteString(fmt.Sprintf("运行时长：%s（OneNginx 已运行 %s）\n", formatDuration(st.UptimeSec), time.Since(startedAt).Round(time.Second)))
	b.WriteString(fmt.Sprintf("CPU：%.1f%% / %d 核 · 负载 %.2f\n", st.CPUUsage, st.CPUCores, st.Load1))
	b.WriteString(fmt.Sprintf("内存：%.1f%%（%s / %s）\n", st.MemUsage, formatBytes(st.MemUsed), formatBytes(st.MemTotal)))
	b.WriteString(fmt.Sprintf("磁盘：%.1f%%（%s / %s）\n", st.DiskUsage, formatBytes(st.DiskUsed), formatBytes(st.DiskTotal)))
	b.WriteString(fmt.Sprintf("网络：↓ %s/s ↑ %s/s\n", formatBytes(uint64(latest.RxRate)), formatBytes(uint64(latest.TxRate))))
	b.WriteString(fmt.Sprintf("Nginx：%s · 网关 HTTP %d / HTTPS %d\n", nginxText, s.cfg.HTTPPort, s.cfg.HTTPSPort))
	b.WriteString(fmt.Sprintf("站点：%d 个（运行 %d · 停止 %d · 异常 %d · 健康异常 %d）\n", len(sites), running, stopped, errCount, unhealthy))
	b.WriteString(fmt.Sprintf("证书：%d 张", len(certs)))
	return b.String()
}

func (s *Server) cmdSites() string {
	sites, err := s.store.ListSites()
	if err != nil {
		return "读取站点失败：" + err.Error()
	}
	if len(sites) == 0 {
		return "还没有站点"
	}
	lanIP := s.lanIP()
	var b strings.Builder
	b.WriteString(fmt.Sprintf("站点列表（%d）\n", len(sites)))
	for i, site := range sites {
		if i >= 40 {
			b.WriteString(fmt.Sprintf("… 还有 %d 个站点，请在控制台查看\n", len(sites)-40))
			break
		}
		icon := "●"
		if !site.Enabled {
			icon = "○"
		} else if site.Status == "error" {
			icon = "✕"
		}
		url := ""
		if site.Type == "static" || site.Type == "python" || site.Type == "nodejs" || site.Type == "cpp" {
			url = fmt.Sprintf("%s:%d", lanIP, site.Port)
		} else if len(site.Domains) > 0 {
			url = site.Domains[0]
		}
		extra := ""
		if site.Type == "python" || site.Type == "nodejs" || site.Type == "cpp" {
			info := s.siteMonitorData(site)
			if proc, ok := info["process"].(map[string]any); ok {
				if running, _ := proc["running"].(bool); running {
					extra = fmt.Sprintf(" · CPU %.1f%% 内存 %s", proc["cpu_percent"], formatBytes(toUint64(proc["rss"])))
				}
			}
		}
		acc := s.access.Site(site.ID)
		b.WriteString(fmt.Sprintf("%s %s（%s）%s\n   %s · 今日访问 %d / 累计 %d%s\n", icon, site.Name, site.Type, urlSuffix(url), siteStatusLabel(site), acc.Today, acc.Total, extra))
	}
	return strings.TrimRight(b.String(), "\n")
}

func toUint64(v any) uint64 {
	switch n := v.(type) {
	case uint64:
		return n
	case int64:
		return uint64(n)
	case int:
		return uint64(n)
	case float64:
		return uint64(n)
	}
	return 0
}

func urlSuffix(u string) string {
	if u == "" {
		return ""
	}
	return " · " + u
}

func (s *Server) lanIP() string {
	st := s.drv.Stats(s.cfg.DataDir)
	if st.LanIP != "" {
		return st.LanIP
	}
	return "127.0.0.1"
}

func (s *Server) resolveSite(query string) (*store.Site, []store.Site) {
	query = strings.TrimSpace(query)
	sites, err := s.store.ListSites()
	if err != nil {
		return nil, nil
	}
	if s0, err := s.store.GetSite(query); err == nil {
		return s0, nil
	}
	q := strings.ToLower(query)
	exact := []store.Site{}
	partial := []store.Site{}
	for _, site := range sites {
		name := strings.ToLower(site.Name)
		dirBase := strings.ToLower(strings.TrimPrefix(filepathBase(site.SiteDir), "sites/"))
		if name == q || dirBase == q {
			exact = append(exact, site)
		} else if strings.Contains(name, q) || strings.Contains(dirBase, q) {
			partial = append(partial, site)
		}
	}
	if len(exact) == 1 {
		return &exact[0], nil
	}
	if len(exact) > 1 {
		return nil, exact
	}
	if len(partial) == 1 {
		return &partial[0], nil
	}
	if len(partial) > 1 {
		return nil, partial
	}
	return nil, nil
}

func filepathBase(p string) string {
	p = strings.TrimRight(strings.ReplaceAll(p, "\\", "/"), "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

func (s *Server) siteNotFoundText(query string, matches []store.Site) string {
	if len(matches) > 1 {
		names := []string{}
		for i, m := range matches {
			if i >= 6 {
				names = append(names, "…")
				break
			}
			names = append(names, m.Name)
		}
		return "匹配到多个站点：" + strings.Join(names, "、") + "，请给出更精确的名称"
	}
	return "未找到站点：" + query + "（可发送 /sites 查看列表）"
}

func (s *Server) cmdSite(query string) string {
	site, matches := s.resolveSite(query)
	if site == nil {
		return s.siteNotFoundText(query, matches)
	}
	site.Normalize()
	lanIP := s.lanIP()
	var b strings.Builder
	b.WriteString(fmt.Sprintf("站点：%s（%s）\n", site.Name, site.ID))
	b.WriteString(fmt.Sprintf("类型：%s · 状态：%s\n", site.Type, siteStatusLabel(*site)))
	if site.Type == "static" || site.Type == "python" || site.Type == "nodejs" || site.Type == "cpp" {
		b.WriteString(fmt.Sprintf("地址：http://%s:%d\n", lanIP, site.Port))
	} else if len(site.Domains) > 0 {
		b.WriteString(fmt.Sprintf("域名：%s\n", strings.Join(site.Domains, ", ")))
	}
	if site.Upstream != "" {
		b.WriteString("上游：" + site.Upstream + "\n")
	}
	if site.StatusMessage != "" {
		b.WriteString("状态信息：" + site.StatusMessage + "\n")
	}
	if site.SiteDir != "" {
		b.WriteString("目录：" + site.SiteDir + "\n")
	}
	mon := s.siteMonitorData(*site)
	if proc, ok := mon["process"].(map[string]any); ok && proc != nil {
		if running, _ := proc["running"].(bool); running {
			b.WriteString(fmt.Sprintf("进程：PID %v · CPU %.1f%% · 内存 %s · 线程 %v · 句柄 %v\n",
				proc["pid"], proc["cpu_percent"], formatBytes(toUint64(proc["rss"])), proc["threads"], proc["handles"]))
			b.WriteString(fmt.Sprintf("运行：%s · 自动重启 %v 次 · 内部端口 %v\n",
				formatDuration(toInt64(proc["uptime_sec"])), proc["restarts"], proc["internal_port"]))
			if cmdStr, _ := proc["command"].(string); cmdStr != "" {
				b.WriteString("指令：" + cmdStr + "\n")
			}
		} else {
			b.WriteString("进程：未运行\n")
		}
	}
	if disk, ok := mon["disk"].(map[string]any); ok {
		b.WriteString(fmt.Sprintf("占用：%s（%v 个文件）\n", formatBytes(toUint64(disk["bytes"])), disk["files"]))
	}
	if acc, ok := mon["stats"].(map[string]any); ok {
		b.WriteString(fmt.Sprintf("访问：今日 %v · 累计 %v · 请求 %v · 错误 %v · 平均延迟 %v ms\n",
			acc["today"], acc["total"], acc["requests"], acc["errors"], formatLatency(toFloat(acc["avg_latency_ms"]))))
	}
	if h, ok := mon["health"].(map[string]any); ok && h["checked_at"] != nil {
		if okVal, _ := h["ok"].(bool); okVal {
			b.WriteString(fmt.Sprintf("健康：正常（HTTP %v · %v ms）\n", h["status_code"], formatLatency(toFloat(h["latency_ms"]))))
		} else {
			b.WriteString(fmt.Sprintf("健康：异常（%v）\n", h["error"]))
		}
	}
	proxies := s.proxiesForSite(site.ID)
	if len(proxies) > 0 {
		b.WriteString("关联代理：\n")
		for _, p := range proxies {
			b.WriteString("  · " + p.Name + " → " + p.URL + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	}
	return 0
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	}
	return 0
}

func formatLatency(ms float64) string {
	if ms <= 0 {
		return "0"
	}
	if ms < 10 {
		return fmt.Sprintf("%.1f", ms)
	}
	return fmt.Sprintf("%.0f", ms)
}

func (s *Server) cmdSiteAction(action, query string) string {
	site, matches := s.resolveSite(query)
	if site == nil {
		return s.siteNotFoundText(query, matches)
	}
	switch action {
	case "start":
		site.Enabled = true
		if err := s.apply(site); err != nil {
			s.addActivity("error", "site", "远程启动站点「"+site.Name+"」失败："+err.Error())
			return "启动失败：" + err.Error()
		}
		s.addActivity("success", "site", "通过 ClawHub 启动站点「"+site.Name+"」")
		s.publishEvent("sites", map[string]any{"site_id": site.ID, "reason": "start"})
		return "已启动「" + site.Name + "」"
	case "stop":
		site.Enabled = false
		if err := s.apply(site); err != nil {
			return "停止失败：" + err.Error()
		}
		s.addActivity("info", "site", "通过 ClawHub 停止站点「"+site.Name+"」")
		s.publishEvent("sites", map[string]any{"site_id": site.ID, "reason": "stop"})
		return "已停止「" + site.Name + "」"
	case "restart":
		if !site.Enabled {
			return "站点「" + site.Name + "」当前未启用，请使用 /start 启动"
		}
		s.sup.Stop(site.ID)
		if err := s.apply(site); err != nil {
			s.addActivity("error", "site", "远程重启站点「"+site.Name+"」失败："+err.Error())
			return "重启失败：" + err.Error()
		}
		s.addActivity("success", "site", "通过 ClawHub 重启站点「"+site.Name+"」")
		s.publishEvent("sites", map[string]any{"site_id": site.ID, "reason": "restart"})
		return "已重启「" + site.Name + "」"
	}
	return "未知操作"
}

func (s *Server) cmdLogs(args []string) string {
	if len(args) == 0 {
		return "用法：/logs <站点名> [app|build|access|error] [行数]"
	}
	// 从尾部解析可选的日志类型与行数，其余部分作为站点名（支持带空格的名称）
	kind := ""
	lines := 20
	end := len(args)
	if end > 0 {
		if n, err := strconv.Atoi(args[end-1]); err == nil {
			if n <= 0 {
				return "行数需要是正整数"
			}
			lines = n
			end--
		}
	}
	if end > 0 {
		switch strings.ToLower(args[end-1]) {
		case "app", "app.log":
			kind = "app.log"
			end--
		case "build", "build.log":
			kind = "build.log"
			end--
		case "access", "access.log":
			kind = "access.log"
			end--
		case "error", "error.log", "err":
			kind = "error.log"
			end--
		}
	}
	if end <= 0 {
		return "用法：/logs <站点名> [app|build|access|error] [行数]"
	}
	// 若第一个参数本身是未知类型且后面还有内容，提示用法
	query := strings.Join(args[:end], " ")
	site, matches := s.resolveSite(query)
	if site == nil {
		return s.siteNotFoundText(query, matches)
	}
	if kind == "" {
		if site.Type == "static" || site.Type == "proxy" || site.Type == "redirect" {
			kind = "access.log"
		} else {
			kind = "app.log"
		}
	}
	if lines > 60 {
		lines = 60
	}
	text, err := s.sup.ReadLog(site.ID, kind)
	if err != nil {
		return "读取日志失败：" + err.Error()
	}
	text = strings.TrimRight(text, "\r\n")
	if strings.TrimSpace(text) == "" {
		return site.Name + " · " + kind + " 暂无日志"
	}
	all := strings.Split(text, "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	body := strings.Join(all, "\n")
	runes := []rune(body)
	if len(runes) > 2800 {
		body = "…" + string(runes[len(runes)-2800:])
	}
	return fmt.Sprintf("%s · %s（最近 %d 行）\n%s", site.Name, kind, len(all), body)
}

func (s *Server) cmdHealth() string {
	sites, err := s.store.ListSites()
	if err != nil {
		return "读取站点失败：" + err.Error()
	}
	s.prober.ProbeAll(sites, s.cfg)
	var b strings.Builder
	okCount, failCount := 0, 0
	b.WriteString("健康检查结果\n")
	for _, site := range sites {
		if !site.Enabled {
			continue
		}
		h, _ := s.prober.Get(site.ID)
		if h.OK {
			okCount++
			b.WriteString(fmt.Sprintf("✓ %s · HTTP %d · %.0f ms\n", site.Name, h.StatusCode, h.LatencyMS))
		} else {
			failCount++
			reason := h.Error
			if reason == "" {
				reason = fmt.Sprintf("HTTP %d", h.StatusCode)
			}
			if reason == "站点未启用" {
				continue
			}
			b.WriteString(fmt.Sprintf("✕ %s · %s\n", site.Name, reason))
		}
	}
	b.WriteString(fmt.Sprintf("正常 %d · 异常 %d", okCount, failCount))
	return b.String()
}

func (s *Server) cmdCerts() string {
	certs, err := s.store.ListCerts()
	if err != nil {
		return "读取证书失败：" + err.Error()
	}
	if len(certs) == 0 {
		return "证书库为空"
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("证书库（%d 张）\n", len(certs)))
	for _, c := range certs {
		line := fmt.Sprintf("• %s [%s]", c.Name, c.Source)
		if c.IsDefault {
			line += "（默认）"
		}
		if !c.ExpiresAt.IsZero() {
			days := int(time.Until(c.ExpiresAt).Hours() / 24)
			if days < 0 {
				line += fmt.Sprintf(" · 已过期 %d 天", -days)
			} else {
				line += fmt.Sprintf(" · 剩余 %d 天", days)
			}
		}
		if len(c.Domains) > 0 {
			line += "\n  " + strings.Join(c.Domains, ", ")
		}
		b.WriteString(line + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (s *Server) cmdBackups() string {
	entries, err := os.ReadDir(s.cfg.BackupsDir())
	if err != nil {
		return "读取备份目录失败：" + err.Error()
	}
	names := []string{}
	for _, e := range entries {
		if e.IsDir() {
			if _, err := os.Stat(s.cfg.BackupsDir() + "/" + e.Name() + "/onenginx.db"); err == nil {
				names = append(names, e.Name())
			}
		}
	}
	if len(names) == 0 {
		return "暂无配置备份"
	}
	if len(names) > 8 {
		names = names[len(names)-8:]
	}
	return "最近配置备份（新→旧）：\n" + strings.Join(names, "\n")
}

func (s *Server) cmdIcons(ctx context.Context, args []string) string {
	target := ""
	if len(args) > 0 {
		target = strings.Join(args, " ")
	}
	if target == "" || strings.EqualFold(target, "all") || target == "全部" {
		sites, err := s.store.ListSites()
		if err != nil {
			return "读取站点失败：" + err.Error()
		}
		okCount := 0
		sem := make(chan struct{}, 5)
		var wg sync.WaitGroup
		var mu sync.Mutex
		for _, site := range sites {
			wg.Add(1)
			sem <- struct{}{}
			go func(site store.Site) {
				defer wg.Done()
				defer func() { <-sem }()
				if err := s.icons.Refresh(site.ID, s.iconTargets(site)); err == nil {
					mu.Lock()
					okCount++
					mu.Unlock()
				}
			}(site)
		}
		wg.Wait()
		s.publishEvent("sites", map[string]any{"reason": "icons"})
		return fmt.Sprintf("已刷新图标：成功 %d / %d", okCount, len(sites))
	}
	site, matches := s.resolveSite(target)
	if site == nil {
		return s.siteNotFoundText(target, matches)
	}
	if err := s.icons.Refresh(site.ID, s.iconTargets(*site)); err != nil {
		return "刷新失败：" + err.Error()
	}
	s.publishEvent("sites", map[string]any{"site_id": site.ID, "reason": "icon"})
	return "已刷新「" + site.Name + "」的图标"
}

func (s *Server) cmdPush(args []string) string {
	if len(args) == 0 {
		cfg := clawhub.LoadConfig(s.store)
		state := "关闭"
		if cfg.PushEnabled {
			state = "开启"
		}
		return "主动推送当前为" + state + "。用法：/push on|off"
	}
	switch strings.ToLower(args[0]) {
	case "on", "开", "开启", "1":
		_ = s.store.SetSetting(clawhub.SettingPushEnabled, "1")
		s.publishEvent("clawhub", map[string]any{})
		return "主动事件推送已开启"
	case "off", "关", "关闭", "0":
		_ = s.store.SetSetting(clawhub.SettingPushEnabled, "0")
		s.publishEvent("clawhub", map[string]any{})
		return "主动事件推送已关闭"
	}
	return "用法：/push on|off"
}
