package nginx

import (
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/template"

	"onenginx/internal/config"
	"onenginx/internal/store"
)

const mimeTypes = `types {
    text/html                             html htm shtml;
    text/css                              css;
    text/xml                              xml rss;
    image/gif                             gif;
    image/jpeg                            jpeg jpg;
    image/png                             png;
    image/svg+xml                         svg svgz;
    image/webp                            webp;
    image/x-icon                          ico;
    application/javascript                js mjs;
    application/json                      json map;
    application/wasm                      wasm;
    application/pdf                       pdf;
    application/zip                       zip;
    application/octet-stream              bin exe dll dmg pkg deb rpm;
    font/woff                             woff;
    font/woff2                            woff2;
    audio/mpeg                            mp3;
    video/mp4                             mp4;
}
`

const mainConfTpl = `{{.UserLine}}
worker_processes {{.Workers}};
error_log {{.ErrorLog}} warn;
pid {{.PidFile}};

events {
    worker_connections 1024;
}

http {
    include {{.MimeTypes}};
    client_body_temp_path {{.TmpDir}}/client_body;
    proxy_temp_path {{.TmpDir}}/proxy;
    fastcgi_temp_path {{.TmpDir}}/fastcgi;
    uwsgi_temp_path {{.TmpDir}}/uwsgi;
    scgi_temp_path {{.TmpDir}}/scgi;
    default_type application/octet-stream;
    log_format onenginx '$remote_addr - $remote_user [$time_local] "$request" $status $body_bytes_sent "$http_referer" "$http_user_agent" $request_time $upstream_response_time';
    access_log {{.AccessLog}} onenginx;
    sendfile on;
    tcp_nopush on;
    keepalive_timeout 65;
    gzip on;
    gzip_comp_level 5;
    gzip_min_length 1024;
    gzip_types text/plain text/css application/json application/javascript text/xml application/xml image/svg+xml;
    client_max_body_size 200m;
    server_tokens off;

    map $http_upgrade $connection_upgrade {
        default upgrade;
        ''      close;
    }
    map $http_x_forwarded_scheme $x_forwarded_scheme {
        default $scheme;
        https   https;
        http    http;
    }
    map $http_x_forwarded_scheme $x_forwarded_proto {
        default $scheme;
        https   https;
        http    http;
    }

    include {{.Include}};
}
`

// serverTpl 用于站点端口块与代理域名块。
const serverTpl = `# {{.Kind}}: {{.Site.ID}} ({{.Site.Name}})
server {
    listen {{.Listen}}{{.ListenExtra}};{{.IPv6Listen}}
    server_name {{.ServerName}};
{{if .IsHTTPS}}
    ssl_certificate {{.CertPath}};
    ssl_certificate_key {{.KeyPath}};
    http2 on;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_session_cache shared:SSL:10m;
    ssl_session_timeout 10m;
    error_page 497 =301 https://$http_host$request_uri;
    error_page 400 =301 https://$http_host$request_uri;
{{end}}
    access_log {{.AccessLog}} onenginx;
    error_log {{.ErrorLog}};
{{if .ACMERoot}}
    location ^~ /.well-known/acme-challenge/ {
        root {{.ACMERoot}};
    }
{{end}}
{{.Body}}
}
`

type serverData struct {
	Kind       string
	Site       store.Site
	Listen     int
	ListenExtra string
	IPv6Listen  string
	ServerName string
	IsHTTPS    bool
	CertPath   string
	KeyPath    string
	ACMERoot   string
	AccessLog  string
	ErrorLog   string
	Body       string
}

type Generator struct {
	cfg *config.Config
}

func New(cfg *config.Config) *Generator { return &Generator{cfg: cfg} }

func (g *Generator) mainConf(include string) string {
	data := struct {
		ErrorLog  string
		PidFile   string
		MimeTypes string
		AccessLog string
		Include   string
		TmpDir    string
		Workers   string
		UserLine  string
	}{
		Workers:   "auto",
		ErrorLog:  config.Slash(filepath.Join(g.cfg.NginxDir(), "error.log")),
		PidFile:   config.Slash(filepath.Join(g.cfg.NginxDir(), "nginx.pid")),
		MimeTypes: config.Slash(filepath.Join(g.cfg.NginxDir(), "mime.types")),
		AccessLog: config.Slash(filepath.Join(g.cfg.NginxDir(), "access.log")),
		Include:   config.Slash(include),
		TmpDir:    config.Slash(filepath.Join(g.cfg.NginxDir(), "tmp")),
	}
	if g.cfg.IsWindows {
		data.Workers = "1"
	} else {
		data.UserLine = "user root;"
	}
	t := template.Must(template.New("main").Parse(mainConfTpl))
	var b strings.Builder
	_ = t.Execute(&b, data)
	return b.String()
}

// EnsureBase 写入主配置与 mime.types。
func (g *Generator) EnsureBase() error {
	dir := g.cfg.NginxDir()
	if err := os.MkdirAll(filepath.Join(dir, "conf.d"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "mime.types"), []byte(mimeTypes), 0o644); err != nil {
		return err
	}
	main := g.mainConf(filepath.Join(dir, "conf.d", "*.conf"))
	path := g.cfg.MainConf()
	old, err := os.ReadFile(path)
	if err == nil && string(old) == main {
		return nil
	}
	return os.WriteFile(path, []byte(main), 0o644)
}

// Render 为一个站点或代理生成完整的 Nginx server 块（代理可能包含 HTTP + HTTPS 两块）。
func (g *Generator) Render(site store.Site, certs map[string]store.Certificate) (string, error) {
	logDir := filepath.Join(g.cfg.LogsDir(), site.ID)
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return "", err
	}
	access := config.Slash(filepath.Join(logDir, "access.log"))
	errLog := config.Slash(filepath.Join(logDir, "error.log"))
	t := template.Must(template.New("server").Parse(serverTpl))
	var out strings.Builder

	renderBlock := func(d serverData) error {
		d.AccessLog = access
		d.ErrorLog = errLog
		return t.Execute(&out, d)
	}
	ipv6 := func(port int, extra string) string {
		if !g.cfg.EnableIPv6 {
			return ""
		}
		return fmt.Sprintf("\n    listen [::]:%d%s;", port, extra)
	}

	if store.IsSiteType(site.Type) {
		// 站点通过「局域网 IP + 独立端口」直接访问，不设置域名与证书
		port := site.Port
		if port <= 0 {
			port = g.cfg.SitePortStart
		}
		if err := renderBlock(serverData{
			Kind: "site", Site: site, Listen: port, IPv6Listen: ipv6(port, ""),
			ServerName: "_", Body: g.body(site),
		}); err != nil {
			return "", err
		}
		return out.String(), nil
	}

	// 代理与重定向：域名监听在 80 / 443
	cert, hasCert := certs[site.CertID]
	hasCert = hasCert && site.CertID != "" && cert.CertPath != "" && cert.KeyPath != ""
	serverName := serverNames(site.Domains)
	acmeRoot := config.Slash(filepath.Join(g.cfg.NginxDir(), "acme"))

	httpBody := g.body(site)
	if site.ForceHTTPS && hasCert && site.Type != "redirect" {
		target := "https://$host"
		if g.cfg.HTTPSPort != 443 {
			target += ":" + strconv.Itoa(g.cfg.HTTPSPort)
		}
		httpBody = "    return 301 " + target + "$request_uri;\n"
	}
	if err := renderBlock(serverData{
		Kind: "proxy-http", Site: site, Listen: g.cfg.HTTPPort,
		IPv6Listen: ipv6(g.cfg.HTTPPort, ""),
		ServerName: serverName, ACMERoot: acmeRoot, Body: httpBody,
	}); err != nil {
		return "", err
	}
	if hasCert {
		out.WriteString("\n")
		if err := renderBlock(serverData{
			Kind: "proxy-https", Site: site, Listen: g.cfg.HTTPSPort,
			ListenExtra: " ssl", IPv6Listen: ipv6(g.cfg.HTTPSPort, " ssl"),
			ServerName: serverName, IsHTTPS: true,
			CertPath: config.Slash(cert.CertPath), KeyPath: config.Slash(cert.KeyPath),
			Body: g.body(site),
		}); err != nil {
			return "", err
		}
	}
	return out.String(), nil
}

func serverNames(domains []string) string {
	clean := []string{}
	for _, d := range domains {
		d = strings.TrimSpace(d)
		if d != "" && !strings.ContainsAny(d, " \t{};") {
			clean = append(clean, d)
		}
	}
	if len(clean) == 0 {
		return "_"
	}
	return strings.Join(clean, " ")
}

func (g *Generator) body(site store.Site) string {
	var b strings.Builder
	if site.BasicAuthUser != "" && site.BasicAuthPass != "" {
		ht := g.ensureHtpasswd(site.ID, site.BasicAuthUser, site.BasicAuthPass)
		if ht != "" {
			b.WriteString("    auth_basic \"Restricted\";\n")
			b.WriteString("    auth_basic_user_file " + config.Slash(ht) + ";\n")
		}
	}
	if strings.TrimSpace(site.CustomNginx) != "" {
		for _, line := range strings.Split(site.CustomNginx, "\n") {
			b.WriteString("    " + strings.TrimRight(line, "\r") + "\n")
		}
	}
	if strings.TrimSpace(site.CustomLocation) != "" {
		upstream := strings.TrimSpace(site.Upstream)
		if store.IsSiteType(site.Type) {
			port := site.InternalPort
			if port <= 0 {
				port = g.cfg.InternalPortStart
			}
			upstream = fmt.Sprintf("http://127.0.0.1:%d", port)
		}
		custom := strings.ReplaceAll(site.CustomLocation, "{{UPSTREAM}}", upstream)
		b.WriteString(strings.TrimRight(custom, "\r\n") + "\n")
		return b.String()
	}
	location := "location /"
	if p := normalizePrefix(site.PathPrefix); p != "" {
		location = "location " + p + "/"
	}
	b.WriteString(location + " {\n")
	b.WriteString(g.locationBody(site))
	b.WriteString("    }\n")
	return b.String()
}

func normalizePrefix(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return ""
	}
	p = "/" + strings.Trim(p, "/")
	return p
}

func (g *Generator) locationBody(site store.Site) string {
	var b strings.Builder
	writeProxy := func(upstream string, defaultWS bool) {
		b.WriteString("        proxy_pass " + upstream + ";\n")
		b.WriteString("        proxy_http_version 1.1;\n")
		b.WriteString("        proxy_set_header Host $host;\n")
		b.WriteString("        proxy_set_header X-Real-IP $remote_addr;\n")
		b.WriteString("        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n")
		b.WriteString("        proxy_set_header X-Forwarded-Proto $scheme;\n")
		b.WriteString("        proxy_connect_timeout 60s;\n")
		b.WriteString("        proxy_read_timeout 300s;\n")
		b.WriteString("        proxy_send_timeout 300s;\n")
		b.WriteString("        proxy_buffering off;\n")
		if site.Websocket || defaultWS {
			b.WriteString("        proxy_set_header Upgrade $http_upgrade;\n")
			b.WriteString("        proxy_set_header Connection \"upgrade\";\n")
		}
		keys := make([]string, 0, len(site.ProxyHeaders))
		for k := range site.ProxyHeaders {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k != "" && !strings.ContainsAny(k, " \t;{}") {
				b.WriteString("        proxy_set_header " + k + " " + site.ProxyHeaders[k] + ";\n")
			}
		}
	}

	switch site.Type {
	case "static":
		dir := g.cfg.ResolveDataPath(site.SiteDir)
		if site.SiteDir == "" {
			dir = filepath.Join(g.cfg.SitesDir(), site.ID)
		}
		if site.DocRoot != "" && site.DocRoot != "." {
			dir = filepath.Join(dir, filepath.FromSlash(site.DocRoot))
		}
		b.WriteString("        root " + config.Slash(dir) + ";\n")
		b.WriteString("        index index.html index.htm;\n")
		if site.SPA {
			b.WriteString("        try_files $uri $uri/ /index.html;\n")
		} else {
			b.WriteString("        try_files $uri $uri/ =404;\n")
		}
		b.WriteString("        location ~* \\.(css|js|png|jpg|jpeg|gif|svg|webp|woff2?|ico)$ {\n")
		b.WriteString("            expires 7d;\n")
		b.WriteString("            add_header Cache-Control \"public, max-age=604800\";\n")
		b.WriteString("        }\n")
	case "proxy":
		up := strings.TrimSpace(site.Upstream)
		if up == "" {
			up = "http://127.0.0.1:8080"
		}
		writeProxy(up, false)
	case "redirect":
		url := strings.TrimSpace(site.RedirectURL)
		if url == "" {
			url = "https://example.com"
		}
		code := site.RedirectCode
		if code != 301 && code != 302 && code != 307 && code != 308 {
			code = 301
		}
		fmt.Fprintf(&b, "        return %d %s;\n", code, url)
	case "python", "nodejs", "cpp":
		port := site.InternalPort
		if port <= 0 {
			port = g.cfg.InternalPortStart
		}
		writeProxy(fmt.Sprintf("http://127.0.0.1:%d", port), true)
	default:
		b.WriteString("        return 404;\n")
	}
	return b.String()
}

func (g *Generator) ensureHtpasswd(siteID, user, pass string) string {
	dir := filepath.Join(g.cfg.DataDir, "nginx", "htpasswd")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	sum := sha1.Sum([]byte(pass))
	line := user + ":{SHA}" + base64.StdEncoding.EncodeToString(sum[:]) + "\n"
	p := filepath.Join(dir, siteID)
	_ = os.WriteFile(p, []byte(line), 0o600)
	return p
}
