package monitor

import (
	"context"
	"crypto/tls"
	"net/http"
	"strings"
	"sync"
	"time"

	"onenginx/internal/config"
	"onenginx/internal/store"
)

// Health 描述一次站点可用性探测结果。
type Health struct {
	OK        bool      `json:"ok"`
	StatusCode int      `json:"status_code"`
	LatencyMS float64   `json:"latency_ms"`
	CheckedAt time.Time `json:"checked_at"`
	Error     string    `json:"error,omitempty"`
}

// Prober 通过本地网关对站点进行 HTTP 健康探测。
type Prober struct {
	mu      sync.RWMutex
	cache   map[string]Health
	client  *http.Client
	timeout time.Duration
}

func NewProber() *Prober {
	client := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig:     &tls.Config{InsecureSkipVerify: true},
			DisableKeepAlives:   true,
			MaxIdleConnsPerHost: 2,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &Prober{cache: map[string]Health{}, client: client, timeout: 4 * time.Second}
}

func (p *Prober) Get(siteID string) (Health, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	h, ok := p.cache[siteID]
	return h, ok
}

func (p *Prober) set(siteID string, h Health) Health {
	h.CheckedAt = time.Now()
	p.mu.Lock()
	p.cache[siteID] = h
	p.mu.Unlock()
	return h
}

func probeURL(site store.Site, cfg *config.Config) (string, string) {
	if store.IsSiteType(site.Type) {
		if site.Port <= 0 {
			return "", ""
		}
		return "http://127.0.0.1:" + itoa(site.Port) + "/", ""
	}
	if len(site.Domains) == 0 {
		return "", ""
	}
	host := strings.TrimSpace(site.Domains[0])
	if host == "" {
		return "", ""
	}
	// 通配符域名取一个具体可匹配的 Host 进行探测
	host = strings.ReplaceAll(host, "*.", "probe.")
	return "http://127.0.0.1:" + itoa(cfg.HTTPPort) + "/", host
}

func itoa(n int) string {
	if n <= 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

// Probe 立即对站点执行一次健康探测。
func (p *Prober) Probe(site store.Site, cfg *config.Config) Health {
	url, host := probeURL(site, cfg)
	if url == "" {
		return p.set(site.ID, Health{OK: false, Error: "未分配端口或域名"})
	}
	if !site.Enabled {
		h := Health{OK: false, Error: "站点未启用"}
		h.CheckedAt = time.Now()
		p.mu.Lock()
		p.cache[site.ID] = h
		p.mu.Unlock()
		return h
	}
	ctx, cancel := context.WithTimeout(context.Background(), p.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return p.set(site.ID, Health{OK: false, Error: err.Error()})
	}
	if host != "" {
		req.Host = host
	}
	req.Header.Set("User-Agent", "OneNginx-HealthCheck/1.0")
	start := time.Now()
	resp, err := p.client.Do(req)
	lat := float64(time.Since(start).Microseconds()) / 1000
	if err != nil {
		return p.set(site.ID, Health{OK: false, LatencyMS: lat, Error: err.Error()})
	}
	defer resp.Body.Close()
	return p.set(site.ID, Health{OK: resp.StatusCode > 0 && resp.StatusCode < 400, StatusCode: resp.StatusCode, LatencyMS: lat})
}

// ProbeAll 并发探测所有启用站点。
func (p *Prober) ProbeAll(sites []store.Site, cfg *config.Config) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for _, site := range sites {
		if !site.Enabled {
			p.mu.Lock()
			h := Health{OK: false, Error: "站点未启用", CheckedAt: time.Now()}
			p.cache[site.ID] = h
			p.mu.Unlock()
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(site store.Site) {
			defer wg.Done()
			defer func() { <-sem }()
			p.Probe(site, cfg)
		}(site)
	}
	wg.Wait()
}
