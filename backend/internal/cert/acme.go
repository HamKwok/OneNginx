package cert

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-acme/lego/v4/certcrypto"
	"github.com/go-acme/lego/v4/certificate"
	"github.com/go-acme/lego/v4/lego"
	"github.com/go-acme/lego/v4/registration"

	"onenginx/internal/store"
)

type acmeUser struct {
	email        string
	registration *registration.Resource
	key          crypto.PrivateKey
}

func (u *acmeUser) GetEmail() string                        { return u.email }
func (u *acmeUser) GetRegistration() *registration.Resource { return u.registration }
func (u *acmeUser) GetPrivateKey() crypto.PrivateKey        { return u.key }

// fileProvider 将 ACME HTTP-01 token 写入 Nginx 的 acme 目录，由 /.well-known/acme-challenge/ 提供。
type fileProvider struct{ root string }

func (p *fileProvider) Present(domain, token, keyAuth string) error {
	dir := filepath.Join(p.root, ".well-known", "acme-challenge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, token), []byte(keyAuth), 0o644)
}

func (p *fileProvider) CleanUp(domain, token, keyAuth string) error {
	return os.Remove(filepath.Join(p.root, ".well-known", "acme-challenge", token))
}

func (m *Manager) loadACMEUser(email string) (*acmeUser, error) {
	if email == "" {
		email = m.cfg.LeEmail
	}
	if email == "" {
		return nil, fmt.Errorf("签发 Let's Encrypt 证书前，请先在设置中填写邮箱")
	}
	keyPath := filepath.Join(m.cfg.CertsDir(), "acme-account.key")
	var key *rsa.PrivateKey
	if data, err := os.ReadFile(keyPath); err == nil {
		block, _ := pem.Decode(data)
		if block != nil {
			if parsed, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
				key = parsed
			}
		}
	}
	if key == nil {
		var err error
		key, err = rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, err
		}
		pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
		if err := os.WriteFile(keyPath, pemBytes, 0o600); err != nil {
			return nil, err
		}
	}
	return &acmeUser{email: email, key: key}, nil
}

// IssueLE 使用 HTTP-01 申请或续期 Let's Encrypt 证书。
func (m *Manager) IssueLE(domain, email string) (*store.Certificate, error) {
	domain = strings.TrimSpace(domain)
	if domain == "" {
		return nil, fmt.Errorf("域名不能为空")
	}
	user, err := m.loadACMEUser(email)
	if err != nil {
		return nil, err
	}
	legoCfg := lego.NewConfig(user)
	if os.Getenv("LE_STAGING") == "1" {
		legoCfg.CADirURL = lego.LEDirectoryStaging
	} else {
		legoCfg.CADirURL = lego.LEDirectoryProduction
	}
	legoCfg.Certificate.KeyType = certcrypto.RSA2048
	client, err := lego.NewClient(legoCfg)
	if err != nil {
		return nil, err
	}
	provider := &fileProvider{root: filepath.Join(m.cfg.NginxDir(), "acme")}
	if err := client.Challenge.SetHTTP01Provider(provider); err != nil {
		return nil, err
	}
	if user.registration == nil {
		reg, err := client.Registration.ResolveAccountByKey()
		if err != nil {
			reg, err = client.Registration.Register(registration.RegisterOptions{TermsOfServiceAgreed: true})
			if err != nil {
				return nil, fmt.Errorf("注册 ACME 账户失败: %w", err)
			}
		}
		user.registration = reg
	}

	existing, _ := m.store.GetCert("le-" + domain)
	var res *certificate.Resource
	if existing != nil && existing.KeyPath != "" {
		certPEM, err1 := os.ReadFile(existing.CertPath)
		keyPEM, err2 := os.ReadFile(existing.KeyPath)
		if err1 == nil && err2 == nil {
			old := certificate.Resource{Certificate: certPEM, PrivateKey: keyPEM}
			res, err = client.Certificate.Renew(old, true, false, "")
			if err != nil {
				res = nil
			}
		}
	}
	if res == nil {
		res, err = client.Certificate.Obtain(certificate.ObtainRequest{
			Domains: []string{domain}, Bundle: true,
		})
		if err != nil {
			return nil, fmt.Errorf("Let's Encrypt 签发失败（请确认域名已解析到本机且 80 端口可访问）: %w", err)
		}
	}

	domains, expires, err := ParseCert(res.Certificate)
	if err != nil {
		return nil, err
	}
	id := "le-" + domain
	certPath := filepath.Join(m.cfg.CertsDir(), id+".crt")
	keyPath := filepath.Join(m.cfg.CertsDir(), id+".key")
	if err := os.WriteFile(certPath, res.Certificate, 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, res.PrivateKey, 0o600); err != nil {
		return nil, err
	}
	cert := &store.Certificate{
		ID: id, Name: "Let's Encrypt · " + domain, Source: "letsencrypt",
		CertPath: certPath, KeyPath: keyPath,
		Domains: domains, ExpiresAt: expires, AutoRenew: true,
	}
	if existing != nil {
		cert.IsDefault = existing.IsDefault
		cert.CreatedAt = existing.CreatedAt
	}
	if err := m.store.SaveCert(cert); err != nil {
		return nil, err
	}
	return cert, nil
}

// StartRenewLoop 每日检查并续期即将到期的 ACME 证书。
func (m *Manager) StartRenewLoop() {
	ticker := time.NewTicker(24 * time.Hour)
	go func() {
		for range ticker.C {
			_, _ = m.RenewDue()
		}
	}()
}
