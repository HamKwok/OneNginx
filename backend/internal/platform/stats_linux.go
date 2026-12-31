package platform

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	statsMu    sync.Mutex
	cachedStat SystemStats
	cachedAt   time.Time
)

func (d *linuxDriver) Stats(dataDir string) SystemStats {
	statsMu.Lock()
	defer statsMu.Unlock()
	if time.Since(cachedAt) < time.Second && cachedStat.CPUCores > 0 {
		return cachedStat
	}

	st := SystemStats{
		CPUCores: cpuCount(),
		CPUModel: cpuModel(),
		Net:      []NetInterface{},
		Hostname: hostname(),
		OSName:   "Linux",
	}
	st.Load1, st.Load5, st.Load15 = linuxLoadAvg()
	st.UptimeSec = linuxUptime()
	st.CPUUsage = linuxCPUUsage()
	st.MemTotal, st.MemUsed, st.MemUsage = linuxMemory()
	st.DiskTotal, st.DiskUsed, st.DiskUsage = diskUsage(dataDir)

	ifaces, lanIP := detectInterfaces()
	netBytes := linuxNetDev()
	for _, iface := range ifaces {
		if b, ok := netBytes[iface.Name]; ok {
			iface.RxBytes, iface.TxBytes = b[0], b[1]
			st.RxBytes += b[0]
			st.TxBytes += b[1]
		}
		st.Net = append(st.Net, iface)
	}
	st.LanIP = lanIP

	cachedStat = st
	cachedAt = time.Now()
	return st
}

func cpuCount() int {
	if n := len(cpuIDList()); n > 0 {
		return n
	}
	return 1
}

func cpuIDList() []string {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return nil
	}
	ids := []string{}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "cpu") && len(line) > 3 && line[3] >= '0' && line[3] <= '9' {
			ids = append(ids, strings.Fields(line)[0])
		}
	}
	return ids
}

func cpuModel() string {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return "Linux CPU"
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "model name") {
			if i := strings.Index(line, ":"); i > 0 {
				return strings.TrimSpace(line[i+1:])
			}
		}
	}
	return "Linux CPU"
}

func readCPUFields() (idle, total uint64, ok bool) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) == 0 {
		return 0, 0, false
	}
	fields := strings.Fields(lines[0])
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, false
	}
	for i := 1; i < len(fields); i++ {
		v, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			continue
		}
		total += v
		if i == 4 || i == 5 {
			idle += v
		}
	}
	return idle, total, total > 0
}

func linuxCPUUsage() float64 {
	i1, t1, ok1 := readCPUFields()
	time.Sleep(150 * time.Millisecond)
	i2, t2, ok2 := readCPUFields()
	if !ok1 || !ok2 || t2 <= t1 {
		return 0
	}
	dt := t2 - t1
	di := i2 - i1
	if di > dt {
		di = dt
	}
	return float64(dt-di) / float64(dt) * 100
}

func linuxMemory() (total, used uint64, usage float64) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0, 0
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	var avail uint64
	for scanner.Scan() {
		line := scanner.Text()
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total = v * 1024
		case "MemAvailable:":
			avail = v * 1024
		}
	}
	if total > 0 {
		if avail > total {
			avail = total
		}
		used = total - avail
		usage = float64(used) / float64(total) * 100
	}
	return
}

func linuxNetDev() map[string][2]uint64 {
	res := map[string][2]uint64{}
	data, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return res
	}
	for _, line := range strings.Split(string(data), "\n") {
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		fields := strings.Fields(line[idx+1:])
		if len(fields) < 9 {
			continue
		}
		rx, err1 := strconv.ParseUint(fields[0], 10, 64)
		tx, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 == nil && err2 == nil {
			res[name] = [2]uint64{rx, tx}
		}
	}
	return res
}

func linuxLoadAvg() (l1, l5, l15 float64) {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return
	}
	fields := strings.Fields(string(data))
	if len(fields) >= 3 {
		l1, _ = strconv.ParseFloat(fields[0], 64)
		l5, _ = strconv.ParseFloat(fields[1], 64)
		l15, _ = strconv.ParseFloat(fields[2], 64)
	}
	return
}

func linuxUptime() int64 {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(fields[0], 64)
	return int64(v)
}

func linuxBootTime() int64 {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "btime ") {
			v, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "btime ")), 10, 64)
			return v
		}
	}
	return 0
}

// ProcessRaw 读取 /proc/<pid> 的原始进程信息。
func (d *linuxDriver) ProcessRaw(pid int) (ProcessRaw, bool) {
	var raw ProcessRaw
	if pid <= 0 {
		return raw, false
	}
	statData, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return raw, false
	}
	stat := string(statData)
	closeIdx := strings.LastIndex(stat, ")")
	if closeIdx < 0 || closeIdx+2 >= len(stat) {
		return raw, false
	}
	fields := strings.Fields(stat[closeIdx+2:])
	// fields[0]=state(3), [11]=utime(14), [12]=stime(15), [17]=num_threads(20), [19]=starttime(22), [21]=rss(24)
	if len(fields) < 22 {
		return raw, false
	}
	utime, _ := strconv.ParseUint(fields[11], 10, 64)
	stime, _ := strconv.ParseUint(fields[12], 10, 64)
	threads, _ := strconv.Atoi(fields[17])
	startTicks, _ := strconv.ParseUint(fields[19], 10, 64)
	raw.CPUTime = float64(utime+stime) / 100.0 // USER_HZ 在常见 Linux 发行版为 100
	raw.Threads = threads
	if btime := linuxBootTime(); btime > 0 {
		raw.StartedAt = time.Unix(btime, 0).Add(time.Duration(startTicks) * time.Second / 100)
	}
	if status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid)); err == nil {
		for _, line := range strings.Split(string(status), "\n") {
			if strings.HasPrefix(line, "VmRSS:") || strings.HasPrefix(line, "VmSize:") {
				fs := strings.Fields(line)
				if len(fs) >= 2 {
					v, _ := strconv.ParseUint(fs[1], 10, 64)
					if strings.HasPrefix(line, "VmRSS:") {
						raw.RSS = v * 1024
					} else {
						raw.VMem = v * 1024
					}
				}
			}
		}
	}
	if fds, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid)); err == nil {
		raw.Handles = len(fds)
	}
	return raw, true
}

// 保留 filepath 引用占位

func diskUsage(path string) (total, used uint64, usage float64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, 0
	}
	total = st.Blocks * uint64(st.Bsize)
	free := st.Bfree * uint64(st.Bsize)
	if total > 0 {
		if free > total {
			free = total
		}
		used = total - free
		usage = float64(used) / float64(total) * 100
	}
	return
}
