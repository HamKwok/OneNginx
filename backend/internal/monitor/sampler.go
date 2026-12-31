package monitor

import (
	"context"
	"sync"
	"time"

	"onenginx/internal/platform"
)

// Sample 是一次系统资源采样点。
type Sample struct {
	T         int64   `json:"t"` // Unix 毫秒
	CPU       float64 `json:"cpu"`
	Mem       float64 `json:"mem"`
	Disk      float64 `json:"disk"`
	RxRate    float64 `json:"rx_rate"` // bytes/s
	TxRate    float64 `json:"tx_rate"`
	MemUsed   uint64  `json:"mem_used"`
	MemTotal  uint64  `json:"mem_total"`
	DiskUsed  uint64  `json:"disk_used"`
	DiskTotal uint64  `json:"disk_total"`
}

// Sampler 后台周期采样系统资源并保留滚动历史，用于总览图表与告警。
type Sampler struct {
	drv      platform.Driver
	dataDir  string
	interval time.Duration
	max      int

	mu      sync.RWMutex
	history []Sample
	latest  Sample
	hasLast bool

	prevRx uint64
	prevTx uint64
	prevAt time.Time
}

func NewSampler(drv platform.Driver, dataDir string, interval time.Duration) *Sampler {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	return &Sampler{drv: drv, dataDir: dataDir, interval: interval, max: 120}
}

func (s *Sampler) Start(ctx context.Context) {
	s.sampleOnce()
	go func() {
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.sampleOnce()
			}
		}
	}()
}

func (s *Sampler) sampleOnce() {
	st := s.drv.Stats(s.dataDir)
	now := time.Now()
	sample := Sample{
		T:         now.UnixMilli(),
		CPU:       st.CPUUsage,
		Mem:       st.MemUsage,
		Disk:      st.DiskUsage,
		MemUsed:   st.MemUsed,
		MemTotal:  st.MemTotal,
		DiskUsed:  st.DiskUsed,
		DiskTotal: st.DiskTotal,
	}
	if s.hasLast && now.After(s.prevAt) {
		dt := now.Sub(s.prevAt).Seconds()
		if st.RxBytes >= s.prevRx {
			sample.RxRate = float64(st.RxBytes-s.prevRx) / dt
		}
		if st.TxBytes >= s.prevTx {
			sample.TxRate = float64(st.TxBytes-s.prevTx) / dt
		}
	}
	s.prevRx = st.RxBytes
	s.prevTx = st.TxBytes
	s.prevAt = now
	s.hasLast = true

	s.mu.Lock()
	s.latest = sample
	s.history = append(s.history, sample)
	if len(s.history) > s.max {
		s.history = append([]Sample(nil), s.history[len(s.history)-s.max:]...)
	}
	s.mu.Unlock()
}

func (s *Sampler) Latest() Sample {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.latest
}

func (s *Sampler) History() []Sample {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Sample, len(s.history))
	copy(out, s.history)
	return out
}
