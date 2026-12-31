package monitor

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"onenginx/internal/store"
)

// AccessStats 描述一个站点基于 Nginx access.log 的访问统计。
type AccessStats struct {
	Total         int     `json:"total"`
	Today         int     `json:"today"`
	Requests      int     `json:"requests"` // 有效动态请求（非静态资源、2xx/3xx、GET/HEAD）
	AllRequests   int     `json:"all_requests"`
	Bytes         int64   `json:"bytes"`
	Errors        int     `json:"errors"`
	Errors4xx     int     `json:"errors_4xx"`
	Errors5xx     int     `json:"errors_5xx"`
	LastVisit     string  `json:"last_visit"`
	LastStatus    int     `json:"last_status"`
	AvgLatencyMS  float64 `json:"avg_latency_ms"`
	LatencySample int     `json:"latency_samples"`
	Recent        []int   `json:"recent"` // 最近 30 分钟每分钟请求数
}

type accessState struct {
	offset      int64
	size        int64
	modTime     time.Time
	lastSeen    map[string]time.Time
	byDate      map[string]int
	total       int
	requests    int
	allRequests int
	bytes       int64
	errors      int
	err4xx      int
	err5xx      int
	lastVisit   string
	lastStatus  int
	latencySum  float64
	latencyN    int
	buckets     map[int64]int
}

func newAccessState() *accessState {
	return &accessState{
		lastSeen: map[string]time.Time{},
		byDate:   map[string]int{},
		buckets:  map[int64]int{},
	}
}

type logLine struct {
	ip      string
	at      time.Time
	date    string
	ts      string
	method  string
	path    string
	status  int
	bytes   int64
	latency float64
	hasLat   bool
}

var staticExts = map[string]bool{
	".css": true, ".js": true, ".mjs": true, ".png": true, ".jpg": true,
	".jpeg": true, ".gif": true, ".svg": true, ".webp": true, ".ico": true,
	".woff": true, ".woff2": true, ".ttf": true, ".eot": true, ".map": true,
	".mp3": true, ".mp4": true, ".wasm": true,
}

func parseAccessLine(line string) (logLine, bool) {
	var h logLine
	// 忽略平台自身的健康探测与图标抓取请求，避免污染站点访问统计
	if strings.Contains(line, "OneNginx-HealthCheck") || strings.Contains(line, "OneNginx-IconFetcher") {
		return h, false
	}
	fields := strings.Fields(line)
	if len(fields) < 9 {
		return h, false
	}
	h.ip = fields[0]
	start := strings.Index(line, "[")
	end := strings.Index(line, "]")
	if start < 0 || end <= start {
		return h, false
	}
	h.ts = line[start+1 : end]
	at, err := time.Parse("02/Jan/2006:15:04:05 -0700", h.ts)
	if err != nil {
		return h, false
	}
	h.at = at
	h.date = at.Local().Format("2006-01-02")
	q1 := strings.Index(line[start:], "\"")
	if q1 < 0 {
		return h, false
	}
	rest := line[start+q1+1:]
	q2 := strings.Index(rest, "\"")
	if q2 < 0 {
		return h, false
	}
	req := strings.Fields(rest[:q2])
	if len(req) < 2 {
		return h, false
	}
	h.method = strings.ToUpper(req[0])
	h.path = req[1]
	after := strings.Fields(rest[q2+1:])
	if len(after) == 0 {
		return h, false
	}
	status, err := strconv.Atoi(after[0])
	if err != nil {
		return h, false
	}
	h.status = status
	if len(after) > 1 {
		if n, err := strconv.ParseInt(after[1], 10, 64); err == nil {
			h.bytes = n
		}
	}
	// 新版日志在末尾附加 request_time upstream_response_time
	if len(after) >= 3 {
		last := after[len(after)-1]
		prev := after[len(after)-2]
		if f, err := strconv.ParseFloat(prev, 64); err == nil {
			h.latency = f
			h.hasLat = true
		} else if f, err := strconv.ParseFloat(last, 64); err == nil {
			h.latency = f
			h.hasLat = true
		}
	}
	return h, true
}

func isHit(h logLine) bool {
	if h.method != "GET" && h.method != "HEAD" {
		return false
	}
	qpath := h.path
	if i := strings.IndexAny(qpath, "?#"); i >= 0 {
		qpath = qpath[:i]
	}
	if staticExts[strings.ToLower(filepath.Ext(qpath))] {
		return false
	}
	return h.status >= 200 && h.status < 400
}

func (st *accessState) apply(h logLine) {
	st.allRequests++
	st.lastStatus = h.status
	if h.bytes > 0 && h.status < 400 {
		st.bytes += h.bytes
	}
	if h.status >= 400 {
		st.errors++
		if h.status >= 500 {
			st.err5xx++
		} else {
			st.err4xx++
		}
	}
	if h.hasLat {
		st.latencySum += h.latency
		st.latencyN++
	}
	minute := h.at.Unix() / 60
	st.buckets[minute]++
	if h.status >= 200 && h.status < 400 && isHit(h) {
		st.requests++
		prev, ok := st.lastSeen[h.ip]
		if !ok || h.at.Sub(prev) >= 30*time.Minute {
			st.lastSeen[h.ip] = h.at
			st.total++
			st.byDate[h.date]++
			if len(h.ts) >= 20 {
				st.lastVisit = h.ts[:20]
			}
		}
	}
}

// AccessCache 增量解析各站点 access.log，避免每次请求全量读取大日志。
type AccessCache struct {
	mu     sync.Mutex
	logDir string
	states map[string]*accessState
}

func NewAccessCache(logDir string) *AccessCache {
	return &AccessCache{logDir: logDir, states: map[string]*accessState{}}
}

func (c *AccessCache) Site(siteID string) AccessStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, ok := c.states[siteID]
	if !ok {
		st = newAccessState()
		c.states[siteID] = st
	}
	path := filepath.Join(c.logDir, siteID, "access.log")
	c.refreshLocked(path, st)
	return buildStats(st)
}

func (c *AccessCache) refreshLocked(path string, st *accessState) {
	info, err := os.Stat(path)
	if err != nil {
		if st.size > 0 {
			*st = *newAccessState()
		}
		return
	}
	if info.Size() < st.offset || (st.size > 0 && info.Size() < st.size) {
		*st = *newAccessState()
	}
	if info.Size() == st.offset {
		st.size = info.Size()
		st.modTime = info.ModTime()
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if st.offset > 0 {
		if _, err := f.Seek(st.offset, io.SeekStart); err != nil {
			return
		}
	}
	reader := bufio.NewReaderSize(f, 64*1024)
	consumed := int64(0)
	lastLineEnd := int64(0)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			consumed += int64(len(line))
			if strings.HasSuffix(line, "\n") {
				lastLineEnd = consumed
				text := strings.TrimRight(line, "\r\n")
				if h, ok := parseAccessLine(text); ok {
					st.apply(h)
				}
			}
		}
		if err != nil {
			break
		}
		if consumed > 64<<20 {
			break
		}
	}
	// 只推进到最后一个完整行，半行留待下次读取
	st.offset += lastLineEnd
	st.size = info.Size()
	st.modTime = info.ModTime()
	// 清理过期分钟桶，保留最近 2 小时
	cutoff := time.Now().Add(-2 * time.Hour).Unix() / 60
	for m := range st.buckets {
		if m < cutoff {
			delete(st.buckets, m)
		}
	}
}

func buildStats(st *accessState) AccessStats {
	today := time.Now().Format("2006-01-02")
	res := AccessStats{
		Total:         st.total,
		Today:         st.byDate[today],
		Requests:      st.requests,
		AllRequests:   st.allRequests,
		Bytes:         st.bytes,
		Errors:        st.errors,
		Errors4xx:     st.err4xx,
		Errors5xx:     st.err5xx,
		LastVisit:     st.lastVisit,
		LastStatus:    st.lastStatus,
		LatencySample: st.latencyN,
		Recent:        make([]int, 30),
	}
	if st.latencyN > 0 {
		res.AvgLatencyMS = st.latencySum / float64(st.latencyN) * 1000
	}
	nowMin := time.Now().Unix() / 60
	for i := 0; i < 30; i++ {
		res.Recent[i] = st.buckets[nowMin-int64(29-i)]
	}
	return res
}

// All 返回所有站点的统计以及汇总。
func (c *AccessCache) All(sites []store.Site) (map[string]AccessStats, AccessStats) {
	per := map[string]AccessStats{}
	var sum AccessStats
	sum.Recent = make([]int, 30)
	for _, site := range sites {
		st := c.Site(site.ID)
		per[site.ID] = st
		sum.Total += st.Total
		sum.Today += st.Today
		sum.Requests += st.Requests
		sum.AllRequests += st.AllRequests
		sum.Bytes += st.Bytes
		sum.Errors += st.Errors
		sum.Errors4xx += st.Errors4xx
		sum.Errors5xx += st.Errors5xx
		sum.LatencySample += st.LatencySample
		sum.AvgLatencyMS += st.AvgLatencyMS * float64(st.LatencySample)
		for i := 0; i < len(st.Recent) && i < len(sum.Recent); i++ {
			sum.Recent[i] += st.Recent[i]
		}
		if st.LastVisit > sum.LastVisit {
			sum.LastVisit = st.LastVisit
		}
	}
	if sum.LatencySample > 0 {
		sum.AvgLatencyMS /= float64(sum.LatencySample)
	}
	return per, sum
}

// SortStatsKeys 仅用于调试排序。
func SortStatsKeys(m map[string]AccessStats) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
