package platform

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type windowsDriver struct{}

func newDriver() Driver { return &windowsDriver{} }

func (d *windowsDriver) Name() string { return "windows" }

func (d *windowsDriver) Shell() (string, string) { return "cmd", "/C" }

func (d *windowsDriver) StartProcess(cmd *exec.Cmd) error {
	return cmd.Start()
}

func (d *windowsDriver) StopProcess(pid int) error {
	if pid <= 0 {
		return nil
	}
	cmd := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("taskkill %d: %w: %s", pid, err, string(out))
	}
	return nil
}

// killNginxByPrefix 停止命令行中包含本实例 prefix 的所有 nginx.exe 进程。
// Windows 版 Nginx 会额外保留 launcher 父进程，仅按 pid 文件杀进程会残留占用端口的旧 worker。
func (d *windowsDriver) killNginxByPrefix(prefix string) {
	prefix = strings.ReplaceAll(prefix, "'", "''")
	ps := fmt.Sprintf(`Get-CimInstance Win32_Process -Filter "Name='nginx.exe'" | Where-Object { $_.CommandLine -like '*%s*' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`, prefix)
	_ = exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps).Run()
	time.Sleep(200 * time.Millisecond)
}

func (d *windowsDriver) StartNginx(bin, prefix, conf string) error {
	d.killNginxByPrefix(prefix)
	pidFile := filepath.Join(prefix, "nginx.pid")
	_ = os.Remove(pidFile)
	cmd := exec.Command(bin, "-p", prefix, "-c", conf)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	for i := 0; i < 20; i++ {
		if _, err := os.Stat(pidFile); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

func (d *windowsDriver) TestNginx(bin, prefix, conf string) (string, error) {
	out, err := exec.Command(bin, "-p", prefix, "-c", conf, "-t").CombinedOutput()
	return string(out), err
}

// ReloadNginx 在 Windows 上用「先停本实例全部进程、再启动新配置」替代热重载。
// 配置已在上游通过 nginx -t 校验，仅测试环境使用；Linux 保持无损热重载。
func (d *windowsDriver) ReloadNginx(bin, prefix, conf string) (string, error) {
	d.killNginxByPrefix(prefix)
	if err := d.StartNginx(bin, prefix, conf); err != nil {
		return "", err
	}
	return "nginx configuration reloaded (windows restart)", nil
}

func (d *windowsDriver) NginxRunning(prefix string) bool {
	data, err := os.ReadFile(filepath.Join(prefix, "nginx.pid"))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return false
	}
	out, err := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid)).CombinedOutput()
	return err == nil && strings.Contains(string(out), strconv.Itoa(pid))
}
