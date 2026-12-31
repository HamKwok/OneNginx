package icon

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"onenginx/internal/config"
	"onenginx/internal/store"
)

const (
	maxIconSize   = 512 << 10
	maxPageSize   = 512 << 10
	defaultTTL    = 24 * time.Hour
	maxCandidate  = 8
)

var (
	linkTagRe = regexp.MustCompile(`(?is)<link\b[^>]*>`)
	attrRe    = regexp.MustCompile(`(?is)([a-zA-Z_:][-a-zA-Z0-9_:.]*)\s*=\s*("([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
	metaTagRe = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	allowedExt = map[string]bool{".ico": true, ".png": true, ".svg": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true}
)

// Target 描述一个可用于抓取图标的本地入口，Host 非空时以该 Host 头发起请求（用于代理域名）。
type Target struct {
	URL  string
	Host string
}

type Manager struct {
	cfg    *config.Config
	store  *store.Store
	client *http.Client
	page   *http.Client

	mu       sync.Mutex
	inFlight map[string]bool
	locks    map[string]*sync.Mutex
	attempts map[string]time.Time
	onChange func(siteID string)
}

func New(cfg *config.Config, st *store.Store) *Manager {
	_ = os.MkdirAll(filepath.Join(cfg.DataDir, "icons"), 0o755)
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	return &Manager{
		cfg:   cfg,
		store: st,
		client: &http.Client{
			Timeout:   6 * time.Second,
			Transport: transport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 4 {
					return http.ErrUseLastResponse
				}
				return nil
			},
		},
		page: &http.Client{
			Timeout:   5 * time.Second,
			Transport: transport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		inFlight: map[string]bool{},
		locks:    map[string]*sync.Mutex{},
		attempts: map[string]time.Time{},
	}
}

func (m *Manager) siteLock(siteID string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.locks[siteID]
	if !ok {
		l = &sync.Mutex{}
		m.locks[siteID] = l
	}
	return l
}

// SetOnChange 设置图标更新回调（用于 SSE 通知前端刷新）。
func (m *Manager) SetOnChange(fn func(siteID string)) { m.onChange = fn }

func (m *Manager) iconDir() string { return filepath.Join(m.cfg.DataDir, "icons") }

func (m *Manager) customMarker(siteID string) string {
	return filepath.Join(m.iconDir(), siteID+".custom")
}

func (m *Manager) IsCustom(siteID string) bool {
	_, err := os.Stat(m.customMarker(siteID))
	return err == nil
}

func (m *Manager) findFile(siteID string) string {
	entries, err := os.ReadDir(m.iconDir())
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, siteID+".") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if allowedExt[ext] {
			return filepath.Join(m.iconDir(), name)
		}
	}
	return ""
}

// URL 返回带文件版本号的图标地址，内容变化时 URL 随之变化，避免浏览器缓存旧图标。
func (m *Manager) URL(siteID string) string {
	if p := m.findFile(siteID); p != "" {
		if info, err := os.Stat(p); err == nil {
			return "/api/icons/" + siteID + "?v=" + strconv.FormatInt(info.ModTime().UnixNano(), 10)
		}
	}
	return "/api/icons/" + siteID + "?v=0"
}

// Info 返回图标元信息。
func (m *Manager) Info(siteID string) map[string]any {
	p := m.findFile(siteID)
	res := map[string]any{
		"exists": false,
		"source": "",
		"url":    m.URL(siteID),
	}
	if p == "" {
		return res
	}
	if info, err := os.Stat(p); err == nil {
		source := "auto"
		if m.IsCustom(siteID) {
			source = "custom"
		}
		res["exists"] = true
		res["source"] = source
		res["size"] = info.Size()
		res["updated_at"] = info.ModTime()
		res["url"] = m.URL(siteID)
	}
	return res
}

// FilePath 返回图标文件路径与 MIME。
func (m *Manager) FilePath(siteID string) (string, string) {
	p := m.findFile(siteID)
	if p == "" {
		return "", ""
	}
	return p, mimeOf(p)
}

// Age 返回图标文件的修改时间。
func (m *Manager) Age(siteID string) time.Time {
	if p := m.findFile(siteID); p != "" {
		if info, err := os.Stat(p); err == nil {
			return info.ModTime()
		}
	}
	return time.Time{}
}

// EnsureAsync 在图标缺失时后台抓取，不阻塞列表请求；已被自定义上传的图标不会被覆盖。
func (m *Manager) EnsureAsync(siteID string, targets []Target) {
	if len(targets) == 0 || m.findFile(siteID) != "" {
		return
	}
	m.mu.Lock()
	if m.inFlight[siteID] {
		m.mu.Unlock()
		return
	}
	m.inFlight[siteID] = true
	m.mu.Unlock()
	go func() {
		defer func() {
			m.mu.Lock()
			delete(m.inFlight, siteID)
			m.mu.Unlock()
		}()
		if err := m.fetchAndWrite(siteID, targets, false); err == nil && m.onChange != nil {
			m.onChange(siteID)
		}
	}()
}

// Get 返回图标：缓存存在直接返回，否则同步尝试抓取一次。
func (m *Manager) Get(siteID string, targets []Target) (string, string) {
	if p := m.findFile(siteID); p != "" {
		return p, mimeOf(p)
	}
	if len(targets) == 0 {
		return "", ""
	}
	_ = m.fetchAndWrite(siteID, targets, false)
	p := m.findFile(siteID)
	if p == "" {
		return "", ""
	}
	return p, mimeOf(p)
}

// Refresh 手动刷新站点图标；失败时保留旧图标。
func (m *Manager) Refresh(siteID string, targets []Target) error {
	_ = os.Remove(m.customMarker(siteID))
	return m.fetchAndWrite(siteID, targets, true)
}

// RefreshIfStale 在图标缺失或超过 maxAge 时刷新，供自动刷新任务使用。
func (m *Manager) RefreshIfStale(siteID string, targets []Target, maxAge time.Duration) (bool, error) {
	if len(targets) == 0 {
		return false, nil
	}
	if m.IsCustom(siteID) {
		return false, nil
	}
	age := m.Age(siteID)
	if age.IsZero() {
		m.mu.Lock()
		lastTry := m.attempts[siteID]
		m.mu.Unlock()
		if !lastTry.IsZero() && maxAge > 0 && time.Since(lastTry) < maxAge {
			return false, nil
		}
	}
	lock := m.siteLock(siteID)
	lock.Lock()
	defer lock.Unlock()
	age = m.Age(siteID)
	if !age.IsZero() && maxAge > 0 && time.Since(age) < maxAge {
		return false, nil
	}
	if age.IsZero() {
		m.mu.Lock()
		lastTry := m.attempts[siteID]
		m.mu.Unlock()
		if !lastTry.IsZero() && maxAge > 0 && time.Since(lastTry) < maxAge {
			return false, nil
		}
	}
	m.mu.Lock()
	m.attempts[siteID] = time.Now()
	m.mu.Unlock()
	data, ext, err := m.downloadIcon(targets)
	if err != nil {
		return false, err
	}
	if err := m.storeIcon(siteID, data, ext); err != nil {
		return false, err
	}
	return true, nil
}

// Clear 删除站点缓存图标。
func (m *Manager) Clear(siteID string) error {
	entries, err := os.ReadDir(m.iconDir())
	if err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), siteID+".") {
				_ = os.Remove(filepath.Join(m.iconDir(), e.Name()))
			}
		}
	}
	_ = os.Remove(m.customMarker(siteID))
	return nil
}

// Upload 保存管理员手动上传的自定义图标，自动刷新不会覆盖它。
func (m *Manager) Upload(siteID, filename string, data []byte) error {
	if len(data) < 16 || len(data) > maxIconSize*2 {
		return fmt.Errorf("图标文件大小需在 16B - 1MB 之间")
	}
	ext := detectImageExt(data)
	if ext == "" {
		return fmt.Errorf("不支持的图片格式（支持 png/jpg/svg/webp/gif/ico）")
	}
	if err := os.MkdirAll(m.iconDir(), 0o755); err != nil {
		return err
	}
	for _, e := range m.listSiteFiles(siteID) {
		_ = os.Remove(e)
	}
	p := filepath.Join(m.iconDir(), siteID+ext)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(m.customMarker(siteID), []byte(time.Now().Format(time.RFC3339)), 0o644); err != nil {
		return err
	}
	if m.onChange != nil {
		m.onChange(siteID)
	}
	return nil
}

func (m *Manager) listSiteFiles(siteID string) []string {
	entries, err := os.ReadDir(m.iconDir())
	if err != nil {
		return nil
	}
	out := []string{}
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), siteID+".") {
			out = append(out, filepath.Join(m.iconDir(), e.Name()))
		}
	}
	return out
}

func (m *Manager) fetchAndWrite(siteID string, targets []Target, force bool) error {
	lock := m.siteLock(siteID)
	lock.Lock()
	defer lock.Unlock()
	if !force {
		if p := m.findFile(siteID); p != "" {
			return nil
		}
	}
	m.mu.Lock()
	m.attempts[siteID] = time.Now()
	m.mu.Unlock()
	data, ext, err := m.downloadIcon(targets)
	if err != nil {
		return err
	}
	return m.storeIcon(siteID, data, ext)
}

func (m *Manager) storeIcon(siteID string, data []byte, ext string) error {
	if err := os.MkdirAll(m.iconDir(), 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(m.iconDir(), "."+siteID+ext+".tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	// 成功下载后再替换旧图标
	for _, f := range m.listSiteFiles(siteID) {
		_ = os.Remove(f)
	}
	return os.Rename(tmp, filepath.Join(m.iconDir(), siteID+ext))
}

type candidate struct {
	url  string
	host string
}

func (m *Manager) downloadIcon(targets []Target) ([]byte, string, error) {
	if len(targets) == 0 {
		return nil, "", fmt.Errorf("缺少可访问地址")
	}
	var pageTarget *Target
	var pageBody []byte
	var pageStatus int
	for i := range targets {
		t := targets[i]
		body, status, err := m.fetchPage(t.URL, t.Host)
		if err != nil {
			continue
		}
		if status >= 200 && status < 300 {
			pageTarget = &t
			pageBody = body
			pageStatus = status
			break
		}
		// 记录未跟随的重定向状态，继续尝试其它入口（如 HTTPS）
		if pageStatus == 0 {
			pageStatus = status
		}
	}
	if pageTarget == nil {
		return nil, "", fmt.Errorf("无法访问站点首页")
	}
	_ = pageStatus

	baseHost := pageTarget.Host
	if baseHost == "" {
		if u, err := url.Parse(pageTarget.URL); err == nil {
			baseHost = u.Hostname()
		}
	}
	cands := []candidate{}
	seen := map[string]bool{}
	addCand := func(raw, hostOverride string) {
		if raw == "" {
			return
		}
		if hostOverride != "" {
			if !sameHost(raw, hostOverride) {
				return
			}
			raw = rewriteToLocal(raw, pageTarget.URL)
		}
		if seen[raw] || len(cands) >= maxCandidate {
			return
		}
		seen[raw] = true
		cands = append(cands, candidate{url: raw, host: hostOverride})
	}

	iconLinks := extractIconLinks(pageBody, pageTarget.URL, baseHost)
	for _, raw := range iconLinks {
		if baseHost != "" {
			addCand(raw, pageTarget.Host)
		} else {
			if seen[raw] || len(cands) >= maxCandidate {
				continue
			}
			seen[raw] = true
			cands = append(cands, candidate{url: raw})
		}
	}
	for _, suffix := range []string{"/favicon.ico", "/favicon.png", "/apple-touch-icon.png"} {
		addCand(strings.TrimRight(pageTarget.URL, "/")+suffix, pageTarget.Host)
	}
	// 页面上的 og:image 兜底
	for _, raw := range extractMetaImages(pageBody, pageTarget.URL, baseHost) {
		if baseHost != "" {
			addCand(raw, pageTarget.Host)
		}
	}
	for _, c := range cands {
		data, err := m.download(c.url, c.host)
		if err != nil {
			continue
		}
		ext := detectImageExt(data)
		if ext == "" {
			continue
		}
		return data, ext, nil
	}
	return nil, "", fmt.Errorf("icon not found")
}

func (m *Manager) fetchPage(raw, host string) ([]byte, int, error) {
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		return nil, 0, err
	}
	if host != "" {
		req.Host = host
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 OneNginx-IconFetcher")
	resp, err := m.page.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxPageSize))
	return body, resp.StatusCode, nil
}

func (m *Manager) download(raw, host string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	if host != "" {
		req.Host = host
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 OneNginx-IconFetcher")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxIconSize+1))
	if err != nil || len(data) < 16 || len(data) > maxIconSize {
		return nil, fmt.Errorf("invalid size")
	}
	return data, nil
}

func sameHost(raw, host string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), host)
}

func rewriteToLocal(raw, localBase string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	base, err := url.Parse(localBase)
	if err != nil {
		return raw
	}
	u.Scheme = base.Scheme
	u.Host = base.Host
	return u.String()
}

func extractIconLinks(body []byte, pageURL, baseHost string) []string {
	page, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	type link struct {
		href string
		rel  string
		size string
	}
	links := []link{}
	for _, tag := range linkTagRe.FindAllString(string(body), -1) {
		attrs := parseAttrs(tag)
		rel := strings.ToLower(attrs["rel"])
		href := strings.TrimSpace(attrs["href"])
		if href == "" || !strings.Contains(rel, "icon") {
			continue
		}
		links = append(links, link{href: href, rel: rel, size: attrs["sizes"]})
	}
	// 优先普通 icon / shortcut icon，其次 apple-touch-icon
	score := func(l link) int {
		switch {
		case l.rel == "icon" || strings.Contains(l.rel, "shortcut"):
			return 0
		case strings.Contains(l.rel, "apple-touch"):
			return 1
		default:
			return 2
		}
	}
	for i := 1; i < len(links); i++ {
		for j := i; j > 0 && score(links[j]) < score(links[j-1]); j-- {
			links[j], links[j-1] = links[j-1], links[j]
		}
	}
	out := []string{}
	for _, l := range links {
		u, err := url.Parse(l.href)
		if err != nil {
			continue
		}
		abs := page.ResolveReference(u).String()
		out = append(out, abs)
	}
	return out
}

func extractMetaImages(body []byte, pageURL, baseHost string) []string {
	page, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, tag := range metaTagRe.FindAllString(string(body), -1) {
		attrs := parseAttrs(tag)
		prop := strings.ToLower(attrs["property"] + attrs["name"])
		if prop != "og:image" && prop != "twitter:image" {
			continue
		}
		content := strings.TrimSpace(attrs["content"])
		if content == "" {
			continue
		}
		if u, err := url.Parse(content); err == nil {
			abs := page.ResolveReference(u).String()
			if baseHost == "" || sameHost(abs, baseHost) {
				out = append(out, abs)
			}
		}
	}
	return out
}

func parseAttrs(tag string) map[string]string {
	out := map[string]string{}
	for _, m := range attrRe.FindAllStringSubmatch(tag, -1) {
		key := strings.ToLower(m[1])
		val := m[3]
		if val == "" {
			val = m[4]
		}
		if val == "" {
			val = m[5]
		}
		if _, exists := out[key]; !exists {
			out[key] = val
		}
	}
	return out
}

// detectImageExt 通过文件魔数识别图片类型，拒绝 HTML 错误页等伪图片。
func detectImageExt(data []byte) string {
	if len(data) < 4 {
		return ""
	}
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return ".png"
	case bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}):
		return ".jpg"
	case bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")):
		return ".gif"
	case bytes.HasPrefix(data, []byte{0x00, 0x00, 0x01, 0x00}):
		return ".ico"
	case len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return ".webp"
	}
	trimmed := bytes.TrimSpace(data)
	if bytes.HasPrefix(trimmed, []byte("\xef\xbb\xbf")) {
		trimmed = bytes.TrimSpace(trimmed[3:])
	}
	lower := bytes.ToLower(trimmed)
	if bytes.Contains(lower, []byte("<svg")) && !bytes.Contains(lower, []byte("<html")) {
		return ".svg"
	}
	return ""
}

func mimeOf(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".svg":
		return "image/svg+xml"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return "image/x-icon"
	}
}
