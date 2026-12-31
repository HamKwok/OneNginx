package supervisor

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"onenginx/internal/config"
	"onenginx/internal/platform"
	"onenginx/internal/store"
)

type procEntry struct {
	cmd       *exec.Cmd
	port      int
	startedAt time.Time
	stopped   bool
	restarts  int
	command   string
	log       *logWriter
	cancel    chan struct{}
}

// Manager 负责动态站点进程的构建、启停、端口分配与崩溃自愈。
type Manager struct {
	cfg   *config.Config
	drv   platform.Driver
	store *store.Store
	mu    sync.Mutex
	procs map[string]*procEntry
	// OnProcessExit 在动态站点进程异常退出并准备自动重启时回调。
	OnProcessExit func(siteID string, restarts int, reason string)
}

func New(cfg *config.Config, drv platform.Driver, st *store.Store) *Manager {
	return &Manager{cfg: cfg, drv: drv, store: st, procs: map[string]*procEntry{}}
}

func IsDynamic(t string) bool {
	return t == "python" || t == "nodejs" || t == "cpp"
}

func (m *Manager) Status(siteID string) (running bool, port int, pid int, startedAt time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.procs[siteID]; ok && p.cmd != nil && p.cmd.Process != nil {
		// 进程可能已退出而处于自动重启退避期，需确认进程仍然存活
		if _, alive := m.drv.ProcessRaw(p.cmd.Process.Pid); alive {
			return true, p.port, p.cmd.Process.Pid, p.startedAt
		}
	}
	return false, 0, 0, time.Time{}
}

// Restarts 返回站点进程因异常退出被自动重启的次数。
func (m *Manager) Restarts(siteID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.procs[siteID]; ok {
		return p.restarts
	}
	return 0
}

// Command 返回站点当前的启动指令。
func (m *Manager) Command(siteID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.procs[siteID]; ok {
		return p.command
	}
	return ""
}

func (m *Manager) allocatePort(exclude string) (int, error) {
	used := map[int]bool{}
	for id, p := range m.procs {
		if id != exclude && p.port > 0 {
			used[p.port] = true
		}
	}
	for port := m.cfg.InternalPortStart; port <= m.cfg.InternalPortEnd; port++ {
		if used[port] {
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		_ = ln.Close()
		return port, nil
	}
	return 0, fmt.Errorf("没有可用的站点端口（范围 %d-%d）", m.cfg.InternalPortStart, m.cfg.InternalPortEnd)
}

func (m *Manager) siteDir(site *store.Site) string {
	dir := m.cfg.ResolveDataPath(site.SiteDir)
	if site.SiteDir == "" {
		dir = filepath.Join(m.cfg.SitesDir(), site.ID)
	}
	if site.DocRoot != "" && site.DocRoot != "." {
		dir = filepath.Join(dir, filepath.FromSlash(site.DocRoot))
	}
	return dir
}

// Start 启动或重启一个动态站点；静态/代理站点不产生进程。
func (m *Manager) Start(site *store.Site) error {
	if !IsDynamic(site.Type) {
		return nil
	}
	m.Stop(site.ID)

	dir := m.siteDir(site)
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("站点目录不存在: %s", dir)
	}
	if site.InternalPort <= 0 {
		port, err := m.allocatePort(site.ID)
		if err != nil {
			return err
		}
		site.InternalPort = port
	} else {
		// 端口被其他站点占用时重新分配
		m.mu.Lock()
		conflict := false
		for id, p := range m.procs {
			if id != site.ID && p.port == site.InternalPort {
				conflict = true
			}
		}
		m.mu.Unlock()
		if conflict {
			port, err := m.allocatePort(site.ID)
			if err != nil {
				return err
			}
			site.InternalPort = port
		}
	}

	logDir := filepath.Join(m.cfg.LogsDir(), site.ID)
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}
	appLog, err := newLogWriter(filepath.Join(logDir, "app.log"))
	if err != nil {
		return err
	}

	if site.AutoInstallDeps && strings.TrimSpace(site.BuildCommand) != "" {
		buildLog, err := newLogWriter(filepath.Join(logDir, "build.log"))
		if err != nil {
			return err
		}
		if err := m.runBuild(site.BuildCommand, dir, site, buildLog); err != nil {
			_ = buildLog.Close()
			return fmt.Errorf("构建失败: %w（详见 build.log）", err)
		}
		_ = buildLog.Close()
	}

	command := expandPort(site.StartCommand, site.InternalPort)
	if strings.TrimSpace(command) == "" {
		return fmt.Errorf("未设置启动指令")
	}
	shell, flag, arg, err := m.shellCommand(site.ID, command)
	if err != nil {
		_ = appLog.Close()
		return err
	}
	entry := &procEntry{
		port:      site.InternalPort,
		startedAt: time.Now(),
		command:   command,
		log:       appLog,
		cancel:    make(chan struct{}),
	}
	if err := m.launch(entry, shell, flag, arg, dir, site); err != nil {
		_ = appLog.Close()
		return err
	}

	m.mu.Lock()
	m.procs[site.ID] = entry
	m.mu.Unlock()

	go m.watch(site, entry, shell, flag, arg, dir)
	return nil
}

// shellCommand 生成跨平台可执行的命令参数。
// Windows 下 cmd /C 对含引号的复杂命令转义不可靠，改为写入临时 .bat 文件执行。
func (m *Manager) shellCommand(siteID, command string) (string, string, string, error) {
	if m.drv.Name() == "windows" {
		dir := filepath.Join(m.cfg.DataDir, "tmp")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", "", "", err
		}
		p := filepath.Join(dir, fmt.Sprintf("run-%s-%d.bat", siteID, time.Now().UnixNano()))
		script := "@echo off\r\nchcp 65001 >nul\r\n" + command + "\r\n"
		if err := os.WriteFile(p, []byte(script), 0o644); err != nil {
			return "", "", "", err
		}
		return "cmd", "/C", p, nil
	}
	shell, flag := m.drv.Shell()
	return shell, flag, command, nil
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if !strings.HasPrefix(e, prefix) {
			out = append(out, e)
		}
	}
	return append(out, prefix+value)
}

var blockedSiteEnv = map[string]bool{
	// 平台自身配置与密钥，不向站点进程暴露
	"DATA_DIR":            true,
	"ADMIN_USER":          true,
	"ADMIN_PASSWORD":      true,
	"ADMIN_PORT":          true,
	"HTTP_PORT":           true,
	"HTTPS_PORT":          true,
	"SYSTEM_CERT_DIR":     true,
	"LE_EMAIL":            true,
	"LE_STAGING":          true,
	"SITE_PORT_START":     true,
	"SITE_PORT_END":       true,
	"INTERNAL_PORT_START": true,
	"INTERNAL_PORT_END":   true,
	"NGINX_BIN":           true,
	"ENABLE_IPV6":         true,
	"WITH_CPP_TOOLCHAIN":  true,
	"EXTRA_DIRS":          true,
	"ONENGINX_VERSION":    true,
	"ONENGINX_DATA_DIR":   true,
	"ONENGINX_SITE_ID":    true,
	"ONENGINX_SITE_DIR":   true,
}

// sanitizedBaseEnv 过滤平台专用/敏感环境变量，避免站点进程误用平台 DATA_DIR
// 或继承 ADMIN_PASSWORD 等密钥。
func sanitizedBaseEnv() []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+8)
	for _, e := range base {
		key := e
		if idx := strings.IndexByte(e, '='); idx >= 0 {
			key = e[:idx]
		}
		if blockedSiteEnv[strings.ToUpper(key)] {
			continue
		}
		out = append(out, e)
	}
	return out
}

// siteProcessEnv 构造站点构建/运行进程的环境变量。
// 默认不注入 DATA_DIR，让应用使用自身工作目录下的相对 data/；
// 平台数据目录通过 ONENGINX_DATA_DIR 单独提供，避免与业务应用的 DATA_DIR 冲突。
func (m *Manager) siteProcessEnv(dir string, port int, siteID string) []string {
	env := sanitizedBaseEnv()
	env = setEnv(env, "HOST", "127.0.0.1")
	env = setEnv(env, "PORT", strconv.Itoa(port))
	env = setEnv(env, "SITE_ID", siteID)
	env = setEnv(env, "SITE_DIR", dir)
	env = setEnv(env, "ONENGINX_SITE_ID", siteID)
	env = setEnv(env, "ONENGINX_SITE_DIR", dir)
	env = setEnv(env, "ONENGINX_DATA_DIR", m.cfg.DataDir)
	return env
}

func (m *Manager) launch(entry *procEntry, shell, flag, arg, dir string, site *store.Site) error {
	cmd := exec.Command(shell, flag, arg)
	cmd.Dir = dir
	env := m.siteProcessEnv(dir, entry.port, site.ID)
	if site.Type == "python" {
		for _, binDir := range []string{
			filepath.Join(dir, ".venv", "bin"), filepath.Join(dir, ".venv", "Scripts"),
			filepath.Join(dir, "venv", "bin"), filepath.Join(dir, "venv", "Scripts"),
		} {
			if info, err := os.Stat(binDir); err == nil && info.IsDir() {
				env = setEnv(env, "VIRTUAL_ENV", filepath.Dir(binDir))
				env = setEnv(env, "PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
				break
			}
		}
	}
	for k, v := range site.EnvVars {
		if k != "" {
			env = setEnv(env, k, v)
		}
	}
	cmd.Env = env
	cmd.Stdout = entry.log
	cmd.Stderr = entry.log
	if err := m.drv.StartProcess(cmd); err != nil {
		return err
	}
	entry.cmd = cmd
	entry.startedAt = time.Now()
	return nil
}

func (m *Manager) watch(site *store.Site, entry *procEntry, shell, flag, arg, dir string) {
	select {
	case <-entry.cancel:
		return
	case err := <-waitChan(entry.cmd):
		m.mu.Lock()
		stopped := entry.stopped
		m.mu.Unlock()
		if stopped {
			return
		}
		_, _ = fmt.Fprintf(entry.log, "\n[onenginx] 进程异常退出: %v，准备自动重启...\n", err)
		backoff := time.Duration(1<<min(entry.restarts, 5)) * time.Second
		m.mu.Lock()
		entry.restarts++
		restarts := entry.restarts
		m.mu.Unlock()
		if m.OnProcessExit != nil {
			go m.OnProcessExit(site.ID, restarts, fmt.Sprintf("%v", err))
		}
		timer := time.NewTimer(backoff)
		defer timer.Stop()
		select {
		case <-entry.cancel:
			return
		case <-timer.C:
		}
		if launchErr := m.launch(entry, shell, flag, arg, dir, site); launchErr != nil {
			_, _ = fmt.Fprintf(entry.log, "\n[onenginx] 自动重启失败: %v\n", launchErr)
			return
		}
		go m.watch(site, entry, shell, flag, arg, dir)
	}
}

func waitChan(cmd *exec.Cmd) <-chan error {
	ch := make(chan error, 1)
	go func() { ch <- cmd.Wait() }()
	return ch
}

func (m *Manager) Stop(siteID string) {
	m.mu.Lock()
	entry, ok := m.procs[siteID]
	if ok {
		entry.stopped = true
		close(entry.cancel)
		delete(m.procs, siteID)
	}
	m.mu.Unlock()
	if ok && entry.cmd != nil && entry.cmd.Process != nil {
		_ = m.drv.StopProcess(entry.cmd.Process.Pid)
		_ = entry.log.Close()
	}
}

func (m *Manager) StopAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.procs))
	for id := range m.procs {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Stop(id)
	}
}

func (m *Manager) runBuild(command, dir string, site *store.Site, w *logWriter) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	expanded := expandPort(command, site.InternalPort)
	shell, flag, arg, err := m.shellCommand(site.ID+"-build", expanded)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, shell, flag, arg)
	cmd.Dir = dir
	cmd.Stdout = w
	cmd.Stderr = w
	env := m.siteProcessEnv(dir, site.InternalPort, site.ID)
	for k, v := range site.EnvVars {
		if k != "" {
			env = setEnv(env, k, v)
		}
	}
	cmd.Env = env
	return cmd.Run()
}

func expandPort(command string, port int) string {
	return strings.ReplaceAll(command, "{{PORT}}", strconv.Itoa(port))
}

func (m *Manager) ReadLog(siteID, name string) (string, error) {
	if name != "app.log" && name != "build.log" && name != "access.log" && name != "error.log" {
		return "", fmt.Errorf("不支持的日志文件")
	}
	p := filepath.Join(m.cfg.LogsDir(), siteID, name)
	data, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(data), err
}

type logWriter struct {
	mu  sync.Mutex
	f   *os.File
	buf []byte
	max int
}

func newLogWriter(path string) (*logWriter, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	return &logWriter{f: f, max: 256 << 10}, nil
}

func (w *logWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _ = w.f.Write(p)
	w.buf = append(w.buf, p...)
	if len(w.buf) > w.max {
		w.buf = append([]byte(nil), w.buf[len(w.buf)-w.max:]...)
	}
	return len(p), nil
}

func (w *logWriter) Tail() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(bytes.TrimRight(w.buf, "\r\n"))
}

func (w *logWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}
