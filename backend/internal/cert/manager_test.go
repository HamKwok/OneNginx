package cert

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"onenginx/internal/config"
	"onenginx/internal/store"
)

func TestScanSystemNested(t *testing.T) {
	tmp := t.TempDir()
	_ = os.MkdirAll(filepath.Join(tmp, "certs"), 0o755)
	cfg := &config.Config{DataDir: tmp}
	st, err := store.Open(filepath.Join(tmp, "db", "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := New(cfg, st)
	issued, err := m.EnsureSelfSigned("nas.example.com")
	if err != nil {
		t.Fatal(err)
	}
	certData, err := os.ReadFile(issued.CertPath)
	if err != nil {
		t.Fatal(err)
	}
	keyData, err := os.ReadFile(issued.KeyPath)
	if err != nil {
		t.Fatal(err)
	}

	// 模拟飞牛结构：<域名>/<时间戳>/<域名>.crt + .key
	certRoot := filepath.Join(tmp, "system-certs")
	for _, ts := range []string{"1730000000", "1735000000"} {
		dir := filepath.Join(certRoot, "nas.example.com", ts)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "nas.example.com.crt"), certData, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "nas.example.com.key"), keyData, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// 兼容扁平结构
	flat := filepath.Join(certRoot, "flat")
	_ = os.MkdirAll(flat, 0o755)
	_ = os.WriteFile(filepath.Join(flat, "flat.example.com.crt"), certData, 0o644)
	_ = os.WriteFile(filepath.Join(flat, "flat.example.com.key"), keyData, 0o600)

	cands, err := ScanSystem(certRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 3 {
		t.Fatalf("expected 3 candidates, got %d: %+v", len(cands), cands)
	}
	for _, c := range cands {
		if !c.Valid || c.KeyPath == "" {
			t.Errorf("candidate not valid: %+v", c)
		}
		if len(c.Domains) == 0 || c.Domains[0] != "nas.example.com" {
			t.Errorf("unexpected domains: %+v", c.Domains)
		}
	}
	if !strings.Contains(cands[0].Name, "1735000000") {
		t.Errorf("newest version should come first, got %s", cands[0].Name)
	}
}
