package platform

import (
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

var (
	statsMu    sync.Mutex
	cachedStat SystemStats
	cachedAt   time.Time
)

type filetime struct {
	low  uint32
	high uint32
}

func ftUint64(ft filetime) uint64 {
	return uint64(ft.high)<<32 | uint64(ft.low)
}

type memoryStatusEx struct {
	length               uint32
	memoryLoad           uint32
	totalPhys            uint64
	availPhys            uint64
	totalPageFile        uint64
	availPageFile        uint64
	totalVirtual         uint64
	availVirtual         uint64
	availExtendedVirtual uint64
}

func (d *windowsDriver) Stats(dataDir string) SystemStats {
	statsMu.Lock()
	defer statsMu.Unlock()
	if time.Since(cachedAt) < time.Second && cachedStat.CPUCores > 0 {
		return cachedStat
	}

	st := SystemStats{
		CPUCores: runtime.NumCPU(),
		CPUModel: windowsCPUModel(),
		Net:      []NetInterface{},
		Hostname: hostname(),
		OSName:   "Windows",
	}
	st.UptimeSec = windowsUptime()
	st.CPUUsage = windowsCPUUsage()
	st.MemTotal, st.MemUsed, st.MemUsage = windowsMemory()
	st.DiskTotal, st.DiskUsed, st.DiskUsage = windowsDisk(dataDir)

	ifaces, lanIP := detectInterfaces()
	for _, iface := range ifaces {
		st.Net = append(st.Net, iface)
	}
	st.LanIP = lanIP

	cachedStat = st
	cachedAt = time.Now()
	return st
}

func windowsCPUModel() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err != nil {
		return "Windows CPU"
	}
	defer k.Close()
	name, _, err := k.GetStringValue("ProcessorNameString")
	if err != nil {
		return "Windows CPU"
	}
	return name
}

func windowsCPUUsage() float64 {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getTimes := kernel32.NewProc("GetSystemTimes")
	var idle1, kern1, user1 filetime
	r1, _, _ := getTimes.Call(uintptr(unsafe.Pointer(&idle1)), uintptr(unsafe.Pointer(&kern1)), uintptr(unsafe.Pointer(&user1)))
	time.Sleep(150 * time.Millisecond)
	var idle2, kern2, user2 filetime
	r2, _, _ := getTimes.Call(uintptr(unsafe.Pointer(&idle2)), uintptr(unsafe.Pointer(&kern2)), uintptr(unsafe.Pointer(&user2)))
	if r1 == 0 || r2 == 0 {
		return 0
	}
	total := (ftUint64(kern2) - ftUint64(kern1)) + (ftUint64(user2) - ftUint64(user1))
	idle := ftUint64(idle2) - ftUint64(idle1)
	if total == 0 {
		return 0
	}
	if idle > total {
		idle = total
	}
	return float64(total-idle) / float64(total) * 100
}

func windowsUptime() int64 {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	proc := kernel32.NewProc("GetTickCount64")
	r, _, _ := proc.Call()
	return int64(r / 1000)
}

type processMemoryCountersEx struct {
	Cb                      uint32
	PageFaultCount          uint32
	PeakWorkingSetSize      uintptr
	WorkingSetSize          uintptr
	QuotaPeakPagedPoolUsage uintptr
	QuotaPagedPoolUsage     uintptr
	QuotaPeakNonPagedPool   uintptr
	QuotaNonPagedPoolUsage  uintptr
	PagefileUsage           uintptr
	PeakPagefileUsage       uintptr
	PrivateUsage            uintptr
}

type threadEntry32 struct {
	Size           uint32
	Usage          uint32
	ThreadID       uint32
	OwnerProcessID uint32
	BasePri        int32
	DeltaPri       int32
	Flags          uint32
}

func ftToTime(ft filetime) time.Time {
	// FILETIME 为 100ns 间隔，自 1601-01-01 起
	ticks := ftUint64(ft)
	sec := int64(ticks/10_000_000) - 11644473600
	nsec := int64(ticks%10_000_000) * 100
	return time.Unix(sec, nsec)
}

// ProcessRaw 通过 Win32 API 读取进程内存、线程、句柄与 CPU 累计时间。
func (d *windowsDriver) ProcessRaw(pid int) (raw ProcessRaw, ok bool) {
	if pid <= 0 {
		return raw, false
	}
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	psapi := syscall.NewLazyDLL("psapi.dll")
	openProcess := kernel32.NewProc("OpenProcess")
	closeHandle := kernel32.NewProc("CloseHandle")
	getTimes := kernel32.NewProc("GetProcessTimes")
	getHandleCount := kernel32.NewProc("GetProcessHandleCount")
	getMemInfo := psapi.NewProc("GetProcessMemoryInfo")

	const processQueryLimitedInfo = 0x1000
	h, _, _ := openProcess.Call(processQueryLimitedInfo, 0, uintptr(pid))
	if h == 0 {
		return raw, false
	}
	defer closeHandle.Call(h)

	var creation, exit, kernel, user filetime
	if r, _, _ := getTimes.Call(h, uintptr(unsafe.Pointer(&creation)),
		uintptr(unsafe.Pointer(&exit)), uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user))); r == 0 {
		return raw, false
	}
	raw.CPUTime = float64(ftUint64(kernel)+ftUint64(user)) / 1e7
	raw.StartedAt = ftToTime(creation)

	var mc processMemoryCountersEx
	mc.Cb = uint32(unsafe.Sizeof(mc))
	if r, _, _ := getMemInfo.Call(h, uintptr(unsafe.Pointer(&mc)), uintptr(mc.Cb)); r != 0 {
		raw.RSS = uint64(mc.WorkingSetSize)
		raw.VMem = uint64(mc.PrivateUsage)
	}
	var handles uint32
	if r, _, _ := getHandleCount.Call(h, uintptr(unsafe.Pointer(&handles))); r != 0 {
		raw.Handles = int(handles)
	}

	// 统计线程数
	createSnap := kernel32.NewProc("CreateToolhelp32Snapshot")
	threadFirst := kernel32.NewProc("Thread32First")
	threadNext := kernel32.NewProc("Thread32Next")
	const th32csSnapThread = 0x00000004
	snap, _, _ := createSnap.Call(th32csSnapThread, 0)
	if snap != 0 && snap != ^uintptr(0) {
		defer closeHandle.Call(snap)
		var te threadEntry32
		te.Size = uint32(unsafe.Sizeof(te))
		r, _, _ := threadFirst.Call(snap, uintptr(unsafe.Pointer(&te)))
		for r != 0 {
			if te.OwnerProcessID == uint32(pid) {
				raw.Threads++
			}
			te.Size = uint32(unsafe.Sizeof(te))
			r, _, _ = threadNext.Call(snap, uintptr(unsafe.Pointer(&te)))
		}
	}
	return raw, true
}

func windowsMemory() (total, used uint64, usage float64) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	proc := kernel32.NewProc("GlobalMemoryStatusEx")
	var ms memoryStatusEx
	ms.length = uint32(unsafe.Sizeof(ms))
	r, _, _ := proc.Call(uintptr(unsafe.Pointer(&ms)))
	if r == 0 {
		return 0, 0, 0
	}
	total = ms.totalPhys
	used = ms.totalPhys - ms.availPhys
	usage = float64(ms.memoryLoad)
	return
}

func windowsDisk(path string) (total, used uint64, usage float64) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	proc := kernel32.NewProc("GetDiskFreeSpaceExW")
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, 0
	}
	var freeAvailable, totalBytes, freeTotal uint64
	r, _, _ := proc.Call(uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeAvailable)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&freeTotal)))
	if r == 0 || totalBytes == 0 {
		return 0, 0, 0
	}
	total = totalBytes
	used = totalBytes - freeAvailable
	usage = float64(used) / float64(total) * 100
	return
}
