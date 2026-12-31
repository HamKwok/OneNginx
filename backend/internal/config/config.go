package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"onenginx/internal/platform"
)

// Config 保存平台运行配置，全部可通过环境变量覆盖。
type Config struct {
	DataDir       string
	HTTPPort      int
	HTTPSPort     int
	AdminPort     int
	NginxBin      string
	SystemCertDir string
	AdminUser     string
	AdminPassword string
	LeEmail            string
	SitePortStart      int
	SitePortEnd        int
	InternalPortStart  int
	InternalPortEnd    int
	GoOS               string
	IsWindows          bool
	EnableIPv6         bool
	NPMRegistry        string
	PIPIndex           string
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

// Load 读取配置并创建必要的数据子目录。
func Load() (*Config, error) {
	defaultData := "/data"
	if runtime.GOOS == "windows" {
		exe, err := os.Executable()
		if err != nil {
			exe = "."
		}
		defaultData = filepath.Join(filepath.Dir(exe), "data")
	}
	dataDir := env("DATA_DIR", defaultData)
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	dataDir = abs

	cfg := &Config{
		DataDir:       dataDir,
		HTTPPort:      envInt("HTTP_PORT", 8080),
		HTTPSPort:     envInt("HTTPS_PORT", 8443),
		AdminPort:     envInt("ADMIN_PORT", 8081),
		NginxBin:      env("NGINX_BIN", ""),
		SystemCertDir: env("SYSTEM_CERT_DIR", filepath.Join(dataDir, "system-certs")),
		AdminUser:     env("ADMIN_USER", "admin"),
		AdminPassword: env("ADMIN_PASSWORD", ""),
		LeEmail:       env("LE_EMAIL", ""),
		SitePortStart:     envInt("SITE_PORT_START", 20000),
		SitePortEnd:       envInt("SITE_PORT_END", 20999),
		InternalPortStart: envInt("INTERNAL_PORT_START", 18000),
		InternalPortEnd:   envInt("INTERNAL_PORT_END", 19999),
		GoOS:              runtime.GOOS,
		IsWindows:         runtime.GOOS == "windows",
		NPMRegistry:       env("NPM_CONFIG_REGISTRY", "https://registry.npmmirror.com"),
		PIPIndex:          env("PIP_INDEX_URL", "https://mirrors.aliyun.com/pypi/simple"),
	}
	if cfg.SitePortEnd <= cfg.SitePortStart {
		cfg.SitePortEnd = cfg.SitePortStart + 999
	}
	if cfg.InternalPortEnd <= cfg.InternalPortStart {
		cfg.InternalPortEnd = cfg.InternalPortStart + 1999
	}
	if cfg.NginxBin == "" {
		if cfg.IsWindows {
			cfg.NginxBin = "nginx.exe"
		} else {
			cfg.NginxBin = "nginx"
		}
	}

	switch strings.ToLower(strings.TrimSpace(os.Getenv("ENABLE_IPV6"))) {
	case "0", "false", "off":
		cfg.EnableIPv6 = false
	case "1", "true", "on":
		cfg.EnableIPv6 = true
	default:
		cfg.EnableIPv6 = platform.IPv6Supported()
	}

	for _, sub := range []string{
		"db", "sites", "certs", "logs", "nginx/conf.d", "nginx/logs", "nginx/tmp", "backups", "system-certs",
	} {
		if err := os.MkdirAll(filepath.Join(dataDir, sub), 0o755); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

// Slash 将路径统一为 Nginx 配置可接受的正斜杠形式。
func Slash(p string) string {
	return filepath.ToSlash(filepath.Clean(p))
}

func (c *Config) NginxDir() string      { return filepath.Join(c.DataDir, "nginx") }
func (c *Config) ConfDir() string       { return filepath.Join(c.DataDir, "nginx", "conf.d") }
func (c *Config) MainConf() string      { return filepath.Join(c.DataDir, "nginx", "nginx.conf") }
func (c *Config) DBPath() string        { return filepath.Join(c.DataDir, "db", "onenginx.db") }
func (c *Config) SitesDir() string      { return filepath.Join(c.DataDir, "sites") }
func (c *Config) CertsDir() string      { return filepath.Join(c.DataDir, "certs") }
func (c *Config) LogsDir() string       { return filepath.Join(c.DataDir, "logs") }
func (c *Config) BackupsDir() string    { return filepath.Join(c.DataDir, "backups") }
func (c *Config) SystemCertsDir() string { return c.SystemCertDir }

// ResolveDataPath 将相对路径解析到 DATA_DIR 下；绝对路径原样返回。
func (c *Config) ResolveDataPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return c.DataDir
	}
	if filepath.IsAbs(p) || (len(p) > 1 && p[1] == ':') {
		return filepath.Clean(p)
	}
	return filepath.Join(c.DataDir, p)
}
