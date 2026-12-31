package platform

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type linuxDriver struct{}

func newDriver() Driver { return &linuxDriver{} }

func (d *linuxDriver) Name() string { return "linux" }

func (d *linuxDriver) Shell() (string, string) { return "sh", "-c" }

func (d *linuxDriver) StartProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd.Start()
}

func (d *linuxDriver) StopProcess(pid int) error {
	if pid <= 0 {
		return nil
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	return nil
}

func (d *linuxDriver) StartNginx(bin, prefix, conf string) error {
	cmd := exec.Command(bin, "-p", prefix, "-c", conf, "-g", "daemon off;")
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	// 等待一小段时间确认 master 未因端口占用等原因立即退出
	for i := 0; i < 15; i++ {
		time.Sleep(100 * time.Millisecond)
		if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
			return fmt.Errorf("Nginx 启动失败: %s", strings.TrimSpace(output.String()))
		}
	}
	return nil
}

func (d *linuxDriver) TestNginx(bin, prefix, conf string) (string, error) {
	out, err := exec.Command(bin, "-p", prefix, "-c", conf, "-t").CombinedOutput()
	return string(out), err
}

func (d *linuxDriver) ReloadNginx(bin, prefix, conf string) (string, error) {
	out, err := exec.Command(bin, "-p", prefix, "-c", conf, "-s", "reload").CombinedOutput()
	return string(out), err
}

func (d *linuxDriver) NginxRunning(prefix string) bool {
	data, err := os.ReadFile(filepath.Join(prefix, "nginx.pid"))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	return err == nil && pid > 0 && syscall.Kill(pid, 0) == nil
}
