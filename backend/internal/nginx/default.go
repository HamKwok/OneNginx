package nginx

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"onenginx/internal/config"
)

// EnsureDefaultCert 为默认拒绝 server 生成自签证书（HTTPS 监听必须提供证书）。
func (g *Generator) EnsureDefaultCert() (string, string, error) {
	dir := g.cfg.NginxDir()
	certPath := filepath.Join(dir, "default.crt")
	keyPath := filepath.Join(dir, "default.key")
	if _, err := os.Stat(certPath); err == nil {
		if _, ok := os.Stat(keyPath); ok == nil {
			if _, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil {
				return certPath, keyPath, nil
			}
		}
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", "", err
	}
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "localhost", Organization: []string{"OneNginx"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return "", "", err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return "", "", err
	}
	return certPath, keyPath, nil
}

// DefaultServerConf 生成显式默认 server，拦截未绑定域名的请求，避免回落到第一个业务站点。
func (g *Generator) DefaultServerConf() (string, error) {
	certPath, keyPath, err := g.EnsureDefaultCert()
	if err != nil {
		return "", err
	}
	ipv6 := func(port int, extra string) string {
		if !g.cfg.EnableIPv6 {
			return ""
		}
		return fmt.Sprintf("\n    listen [::]:%d%s default_server;", port, extra)
	}
	acmeRoot := config.Slash(filepath.Join(g.cfg.NginxDir(), "acme"))
	access := config.Slash(filepath.Join(g.cfg.NginxDir(), "default-access.log"))
	errLog := config.Slash(filepath.Join(g.cfg.NginxDir(), "default-error.log"))
	body := "    location / {\n        return 404 \"404 Not Found: no site configured for this host\\n\";\n    }\n"
	return fmt.Sprintf(`# default catch-all: reject unbound domains
server {
    listen %d default_server;%s
    server_name _;
    access_log %s;
    error_log %s;

    location ^~ /.well-known/acme-challenge/ {
        root %s;
    }
%s}

server {
    listen %d ssl default_server;%s
    server_name _;
    http2 on;
    ssl_certificate %s;
    ssl_certificate_key %s;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_session_cache shared:SSL:10m;
    error_page 497 =301 https://$http_host$request_uri;
    error_page 400 =301 https://$http_host$request_uri;
    access_log %s;
    error_log %s;
%s}
`,
		g.cfg.HTTPPort, ipv6(g.cfg.HTTPPort, ""), access, errLog, acmeRoot, body,
		g.cfg.HTTPSPort, ipv6(g.cfg.HTTPSPort, " ssl"),
		config.Slash(certPath), config.Slash(keyPath), access, errLog, body,
	), nil
}
