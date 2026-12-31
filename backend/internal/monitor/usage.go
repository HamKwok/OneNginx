package monitor

import (
	"io/fs"
	"path/filepath"
	"sync"
	"time"
)

// Usage 描述一个目录的磁盘占用。
type Usage struct {
	Bytes     int64     `json:"bytes"`
	Files     int64     `json:"files"`
	UpdatedAt time.Time `json:"updated_at"`
}

type usageEntry struct {
	usage Usage
	exp   time.Time
}

// UsageCache 带缓存地统计各站点目录占用，避免频繁深度遍历磁盘。
type UsageCache struct {
	mu    sync.Mutex
	ttl   time.Duration
	items map[string]*usageEntry
}

func NewUsageCache(ttl time.Duration) *UsageCache {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	return &UsageCache{ttl: ttl, items: map[string]*usageEntry{}}
}

func (c *UsageCache) Dir(path string) Usage {
	key := filepath.Clean(path)
	now := time.Now()
	c.mu.Lock()
	if e, ok := c.items[key]; ok && now.Before(e.exp) {
		u := e.usage
		c.mu.Unlock()
		return u
	}
	c.mu.Unlock()

	var u Usage
	_ = filepath.WalkDir(key, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
			u.Bytes += info.Size()
			u.Files++
		}
		return nil
	})
	u.UpdatedAt = now
	c.mu.Lock()
	c.items[key] = &usageEntry{usage: u, exp: now.Add(c.ttl)}
	c.mu.Unlock()
	return u
}

// Invalidate 清除指定目录缓存。
func (c *UsageCache) Invalidate(path string) {
	c.mu.Lock()
	delete(c.items, filepath.Clean(path))
	c.mu.Unlock()
}
