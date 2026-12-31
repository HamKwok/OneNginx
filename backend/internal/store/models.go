package store

import "time"

// Site 描述一个站点服务或一条代理规则。
// 站点（static/python/nodejs/cpp）通过「局域网 IP + Port」直接访问，不设置域名；
// 代理（proxy/redirect）通过 Domains 对外提供域名访问，可快捷关联已有站点作为上游。
type Site struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Type            string            `json:"type"` // static | python | nodejs | cpp | proxy | redirect
	Enabled         bool              `json:"enabled"`
	Port            int               `json:"port"`             // 站点对外监听端口；代理/重定向为 0
	InternalPort    int               `json:"internal_port"`    // 动态站点进程监听的本地端口
	TargetSiteID    string            `json:"target_site_id"`   // 代理快捷关联的站点 ID
	SiteDir         string            `json:"site_dir"`
	DocRoot         string            `json:"doc_root"`
	Domains         []string          `json:"domains"`          // 仅代理/重定向使用
	PathPrefix      string            `json:"path_prefix"`
	BuildCommand    string            `json:"build_command"`
	StartCommand    string            `json:"start_command"`
	AutoInstallDeps bool              `json:"auto_install_deps"`
	EnvVars         map[string]string `json:"env_vars"`
	Upstream        string            `json:"upstream"`
	UpstreamScheme  string            `json:"upstream_scheme"` // http | https
	UpstreamHost    string            `json:"upstream_host"`   // IP 或域名，不含端口
	UpstreamPort    int               `json:"upstream_port"`
	ProxyHeaders    map[string]string `json:"proxy_headers"`
	Websocket       bool              `json:"websocket"`
	RedirectURL     string            `json:"redirect_url"`
	RedirectCode    int               `json:"redirect_code"`
	CertID          string            `json:"cert_id"`
	ForceHTTPS      bool              `json:"force_https"`
	SPA             bool              `json:"spa"`
	BasicAuthUser   string            `json:"basic_auth_user"`
	BasicAuthPass   string            `json:"basic_auth_pass"`
	CustomNginx     string            `json:"custom_nginx"`
	CustomLocation  string            `json:"custom_location"` // 自定义 location 块，非空时替换默认 location
	Status          string            `json:"status"` // running | stopped | error
	StatusMessage   string            `json:"status_message"`
	Description     string            `json:"description"`
	DepHash         string            `json:"dep_hash"`
	TreeHash        string            `json:"tree_hash"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

func (s *Site) Normalize() {
	if s.Domains == nil {
		s.Domains = []string{}
	}
	if s.EnvVars == nil {
		s.EnvVars = map[string]string{}
	}
	if s.ProxyHeaders == nil {
		s.ProxyHeaders = map[string]string{}
	}
	if s.Type == "" {
		s.Type = "static"
	}
	if s.DocRoot == "" {
		s.DocRoot = "."
	}
	if s.Status == "" {
		s.Status = "stopped"
	}
	if s.RedirectCode == 0 {
		s.RedirectCode = 301
	}
	if s.CreatedAt.IsZero() {
		s.CreatedAt = time.Now()
	}
	s.UpdatedAt = time.Now()
}

func IsSiteType(t string) bool {
	return t == "static" || t == "python" || t == "nodejs" || t == "cpp"
}

func IsProxyType(t string) bool {
	return t == "proxy" || t == "redirect"
}

// Certificate 描述可用于 HTTPS 的证书。
type Certificate struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Source    string    `json:"source"` // system | upload | letsencrypt | selfsigned
	CertPath  string    `json:"cert_path"`
	KeyPath   string    `json:"key_path"`
	Domains   []string  `json:"domains"`
	ExpiresAt time.Time `json:"expires_at"`
	AutoRenew bool      `json:"auto_renew"`
	IsDefault bool      `json:"is_default"`
	CreatedAt time.Time `json:"created_at"`
}

func (c *Certificate) Normalize() {
	if c.Domains == nil {
		c.Domains = []string{}
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now()
	}
}

// User 保存平台管理员账号。
type User struct {
	ID           string `json:"id"`
	Username     string `json:"username"`
	PasswordHash string `json:"password_hash"`
}
