package cert

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"onenginx/internal/config"
	"onenginx/internal/store"
)

type Candidate struct {
	Name     string    `json:"name"`
	CertPath string    `json:"cert_path"`
	KeyPath  string    `json:"key_path"`
	Domains  []string  `json:"domains"`
	Expires  time.Time `json:"expires_at"`
	Valid    bool      `json:"valid"`
	Error    string    `json:"error"`
}

type Manager struct {
	cfg   *config.Config
	store *store.Store
}

func New(cfg *config.Config, st *store.Store) *Manager {
	return &Manager{cfg: cfg, store: st}
}

// ParseCert 解析 PEM 证书链，返回覆盖的域名与最早到期时间。
func ParseCert(data []byte) ([]string, time.Time, error) {
	domains := []string{}
	var earliest time.Time
	found := false
	rest := data
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, time.Time{}, err
		}
		found = true
		if !earliest.IsZero() && c.NotAfter.Before(earliest) || earliest.IsZero() {
			earliest = c.NotAfter
		}
		for _, d := range c.DNSNames {
			if d != "" {
				domains = append(domains, d)
			}
		}
		for _, ip := range c.IPAddresses {
			domains = append(domains, ip.String())
		}
	}
	if !found {
		return nil, time.Time{}, fmt.Errorf("未找到有效的 PEM 证书")
	}
	seen := map[string]bool{}
	uniq := []string{}
	for _, d := range domains {
		if !seen[d] {
			seen[d] = true
			uniq = append(uniq, d)
		}
	}
	return uniq, earliest, nil
}

func inspectPair(certPath, keyPath string) Candidate {
	cand := Candidate{Name: filepath.Base(certPath), CertPath: certPath, KeyPath: keyPath}
	data, err := os.ReadFile(certPath)
	if err != nil {
		cand.Error = err.Error()
		return cand
	}
	domains, expires, err := ParseCert(data)
	if err != nil {
		cand.Error = err.Error()
		return cand
	}
	cand.Domains = domains
	cand.Expires = expires
	if keyPath == "" {
		cand.Error = "未找到同名私钥文件"
		return cand
	}
	if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
		cand.Error = "私钥不匹配或无法读取: " + err.Error()
		return cand
	}
	cand.Valid = true
	return cand
}

type keyFile struct {
	path    string
	modTime time.Time
}

const (
	maxCertScanDepth = 6
	maxCertScanFiles = 4000
)

// ScanSystem 递归扫描系统证书目录，兼容扁平目录与飞牛的
// <域名>/<时间戳>/<域名>.crt + <域名>.key 多层嵌套结构。
// 优先配对同目录同名私钥，找不到时按文件名在整个目录树中匹配最近修改的私钥。
func ScanSystem(dir string) ([]Candidate, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return []Candidate{}, nil
	}
	certFiles := []string{}
	keysByName := map[string][]keyFile{}
	fileCount := 0
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil // 忽略无权访问的子目录
		}
		if d.IsDir() {
			rel, err := filepath.Rel(root, p)
			if err == nil && rel != "." {
				depth := len(strings.Split(filepath.ToSlash(rel), "/"))
				if depth >= maxCertScanDepth {
					return filepath.SkipDir
				}
			}
			return nil
		}
		fileCount++
		if fileCount > maxCertScanFiles {
			return filepath.SkipAll
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		switch ext {
		case ".crt", ".pem", ".cer":
			certFiles = append(certFiles, p)
		case ".key":
			base := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
			info, err := d.Info()
			mt := time.Time{}
			if err == nil {
				mt = info.ModTime()
			}
			keysByName[base] = append(keysByName[base], keyFile{path: p, modTime: mt})
		}
		return nil
	})
	if err != nil && !errors.Is(err, filepath.SkipAll) {
		return nil, err
	}

	result := []Candidate{}
	for _, cp := range certFiles {
		base := strings.TrimSuffix(filepath.Base(cp), filepath.Ext(filepath.Base(cp)))
		keyPath := ""
		sameDirKey := filepath.Join(filepath.Dir(cp), base+".key")
		if info, err := os.Stat(sameDirKey); err == nil && !info.IsDir() {
			keyPath = sameDirKey
		} else if candidates := keysByName[base]; len(candidates) > 0 {
			sort.Slice(candidates, func(i, j int) bool {
				return candidates[i].modTime.After(candidates[j].modTime)
			})
			keyPath = candidates[0].path
		}
		c := inspectPair(cp, keyPath)
		if rel, err := filepath.Rel(root, cp); err == nil {
			// 相对路径显示更清晰，可区分同域名下多个时间戳版本
			c.Name = filepath.ToSlash(rel)
		}
		result = append(result, c)
	}
	// 可用证书优先，同域名多版本按时戳/路径倒序（较新在前）
	sort.Slice(result, func(i, j int) bool {
		if result[i].Valid != result[j].Valid {
			return result[i].Valid
		}
		return result[i].Name > result[j].Name
	})
	return result, nil
}

// SaveUpload 保存用户上传的证书与私钥，并校验两者匹配。
func (m *Manager) SaveUpload(name string, certPEM, keyPEM []byte) (*store.Certificate, error) {
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		return nil, fmt.Errorf("证书与私钥不匹配: %w", err)
	}
	domains, expires, err := ParseCert(certPEM)
	if err != nil {
		return nil, err
	}
	id := shortID()
	dir := m.cfg.CertsDir()
	certPath := filepath.Join(dir, id+".crt")
	keyPath := filepath.Join(dir, id+".key")
	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return nil, err
	}
	cert := &store.Certificate{
		ID: id, Name: name, Source: "upload",
		CertPath: certPath, KeyPath: keyPath,
		Domains: domains, ExpiresAt: expires,
	}
	if err := m.store.SaveCert(cert); err != nil {
		return nil, err
	}
	return cert, nil
}

// AdoptSystem 将系统证书目录中的一对文件注册为平台证书。
func (m *Manager) AdoptSystem(cand Candidate) (*store.Certificate, error) {
	if !cand.Valid {
		return nil, fmt.Errorf("证书不可用: %s", cand.Error)
	}
	cert := &store.Certificate{
		ID: shortID(), Name: cand.Name, Source: "system",
		CertPath: cand.CertPath, KeyPath: cand.KeyPath,
		Domains: cand.Domains, ExpiresAt: cand.Expires,
	}
	if err := m.store.SaveCert(cert); err != nil {
		return nil, err
	}
	return cert, nil
}

// EnsureSelfSigned 为域名生成自签证书，便于本机 HTTPS 测试。
func (m *Manager) EnsureSelfSigned(domain string) (*store.Certificate, error) {
	if domain == "" {
		domain = "localhost"
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: domain, Organization: []string{"OneNginx"}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:     []string{domain, "localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return m.SaveUpload("自签证书 · "+domain, certPEM, keyPEM)
}

// RenewDue 检查 ACME 证书是否临近到期并自动续期。
func (m *Manager) RenewDue() (int, error) {
	certs, err := m.store.ListCerts()
	if err != nil {
		return 0, err
	}
	renewed := 0
	for _, c := range certs {
		if c.Source != "letsencrypt" || !c.AutoRenew || c.ExpiresAt.After(time.Now().Add(30*24*time.Hour)) {
			continue
		}
		if len(c.Domains) == 0 {
			continue
		}
		if _, err := m.IssueLE(c.Domains[0], m.cfg.LeEmail); err != nil {
			return renewed, fmt.Errorf("续期 %s 失败: %w", c.Domains[0], err)
		}
		renewed++
	}
	return renewed, nil
}

func shortID() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}
