package platform

import (
	"os/exec"
	"sync"
	"time"
)

// NetInterface 描述一块网卡的基本信息与累计流量。
type NetInterface struct {
	Name    string `json:"name"`
	IPv4    string `json:"ipv4"`
	IPv6    string `json:"ipv6"`
	RxBytes uint64 `json:"rx_bytes"`
	TxBytes uint64 `json:"tx_bytes"`
}

// SystemStats 用于总览页的资源检视。
type SystemStats struct {
	Hostname  string         `json:"hostname"`
	OSName    string         `json:"os_name"`
	CPUCores  int            `json:"cpu_cores"`
	CPUModel  string         `json:"cpu_model"`
	CPUUsage  float64        `json:"cpu_usage"`
	Load1     float64        `json:"load1"`
	Load5     float64        `json:"load5"`
	Load15    float64        `json:"load15"`
	MemTotal  uint64         `json:"mem_total"`
	MemUsed   uint64         `json:"mem_used"`
	MemUsage  float64        `json:"mem_usage"`
	Net       []NetInterface `json:"net"`
	RxBytes   uint64         `json:"rx_bytes"`
	TxBytes   uint64         `json:"tx_bytes"`
	DiskTotal uint64         `json:"disk_total"`
	DiskUsed  uint64         `json:"disk_used"`
	DiskUsage float64        `json:"disk_usage"`
	LanIP     string         `json:"lan_ip"`
	UptimeSec int64          `json:"uptime_sec"`
}

// ProcessRaw 是平台原始的进程采样（CPU 时间为累计秒数）。
type ProcessRaw struct {
	CPUTime   float64
	RSS       uint64
	VMem      uint64
	Threads   int
	Handles   int
	StartedAt time.Time
}

// ProcessInfo 是带增量 CPU 使用率的进程监控信息。
type ProcessInfo struct {
	PID        int       `json:"pid"`
	Running    bool      `json:"running"`
	CPUPercent float64   `json:"cpu_percent"`
	RSS        uint64    `json:"rss"`
	VMem       uint64    `json:"vmem"`
	Threads    int       `json:"threads"`
	Handles    int       `json:"handles"`
	UptimeSec  int64     `json:"uptime_sec"`
	StartedAt  time.Time `json:"started_at,omitempty"`
}

// Driver 封装 Windows 与 Linux 在进程管理、Shell、Nginx 控制与资源采样上的差异。
type Driver interface {
	Name() string
	Shell() (string, string)
	StartProcess(cmd *exec.Cmd) error
	StopProcess(pid int) error
	StartNginx(bin, prefix, conf string) error
	TestNginx(bin, prefix, conf string) (string, error)
	ReloadNginx(bin, prefix, conf string) (string, error)
	NginxRunning(prefix string) bool
	Stats(dataDir string) SystemStats
	ProcessRaw(pid int) (ProcessRaw, bool)
}

func New() Driver { return newDriver() }

type procPrev struct {
	cpuTime   float64
	at        time.Time
	startedAt time.Time
	cpu       float64
}

var (
	procMu    sync.Mutex
	procCache = map[int]procPrev{}
)

// ProcessInfoOf 读取进程信息，并根据两次采样的累计 CPU 时间计算使用率。
func ProcessInfoOf(drv Driver, pid int) ProcessInfo {
	info := ProcessInfo{PID: pid}
	if pid <= 0 || drv == nil {
		return info
	}
	raw, ok := drv.ProcessRaw(pid)
	if !ok {
		procMu.Lock()
		delete(procCache, pid)
		procMu.Unlock()
		return info
	}
	info.Running = true
	info.RSS = raw.RSS
	info.VMem = raw.VMem
	info.Threads = raw.Threads
	info.Handles = raw.Handles
	info.StartedAt = raw.StartedAt
	if !raw.StartedAt.IsZero() {
		info.UptimeSec = int64(time.Since(raw.StartedAt).Seconds())
		if info.UptimeSec < 0 {
			info.UptimeSec = 0
		}
	}
	now := time.Now()
	procMu.Lock()
	prev, has := procCache[pid]
	if has && !prev.startedAt.IsZero() && !raw.StartedAt.IsZero() && !prev.startedAt.Equal(raw.StartedAt) {
		has = false // PID 被复用
	}
	if has && now.After(prev.at) && raw.CPUTime >= prev.cpuTime {
		delta := raw.CPUTime - prev.cpuTime
		cpu := delta / now.Sub(prev.at).Seconds() * 100
		if cpu < 0 {
			cpu = 0
		}
		// 平滑，避免瞬时抖动
		if prev.cpu > 0 {
			info.CPUPercent = prev.cpu*0.4 + cpu*0.6
		} else {
			info.CPUPercent = cpu
		}
		prev.cpu = info.CPUPercent
		prev.cpuTime = raw.CPUTime
		prev.at = now
		procCache[pid] = prev
	} else {
		prev = procPrev{cpuTime: raw.CPUTime, at: now, startedAt: raw.StartedAt}
		procCache[pid] = prev
		if !raw.StartedAt.IsZero() {
			// 首次采样以平均 CPU 估算，避免一直显示 0
			if elapsed := time.Since(raw.StartedAt).Seconds(); elapsed > 1 && raw.CPUTime > 0 {
				info.CPUPercent = raw.CPUTime / elapsed * 100
			}
		}
	}
	procMu.Unlock()
	return info
}
