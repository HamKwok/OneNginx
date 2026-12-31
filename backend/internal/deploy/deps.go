package deploy

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"onenginx/internal/config"
)

// DetectRuntime 按文件清单推断运行时：package.json -> nodejs，requirements/pyproject -> python。
func DetectRuntime(files map[string][]byte) string {
	for k := range files {
		if strings.EqualFold(filepath.Base(k), "package.json") {
			return "nodejs"
		}
	}
	for k := range files {
		base := strings.ToLower(filepath.Base(k))
		if base == "requirements.txt" || base == "pyproject.toml" || base == "pipfile" {
			return "python"
		}
	}
	return ""
}

func runShell(ctx context.Context, dir, command string, isWindows bool, out io.Writer, cfg *config.Config) error {
	var cmd *exec.Cmd
	if isWindows {
		bat := filepath.Join(dir, ".deploy-install.bat")
		script := "@echo off\r\nchcp 65001 >nul\r\n" + command + "\r\n"
		if err := os.WriteFile(bat, []byte(script), 0o644); err != nil {
			return err
		}
		defer os.Remove(bat)
		cmd = exec.CommandContext(ctx, "cmd", "/C", bat)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	cmd.Dir = dir
	cmd.Stdout = out
	cmd.Stderr = out
	// 国内网络下依赖源容易超时，使用可覆盖的镜像默认值
	env := append([]string{}, os.Environ()...)
	if cfg != nil {
		if cfg.NPMRegistry != "" {
			env = append(env, "NPM_CONFIG_REGISTRY="+cfg.NPMRegistry)
		}
		if cfg.PIPIndex != "" {
			env = append(env, "PIP_INDEX_URL="+cfg.PIPIndex)
			host := strings.TrimPrefix(strings.TrimPrefix(cfg.PIPIndex, "https://"), "http://")
			if i := strings.Index(host, "/"); i > 0 {
				host = host[:i]
			}
			env = append(env, "PIP_TRUSTED_HOST="+host)
		}
	}
	cmd.Env = env
	return cmd.Run()
}

// InstallDeps 按运行时安装依赖，日志写入 out，超时 10 分钟。
func InstallDeps(dir, runtime string, isWindows bool, out io.Writer, cfg *config.Config) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}

	switch runtime {
	case "nodejs":
		if !has("package.json") {
			return "no package.json, skip", nil
		}
		cmd := "npm install --no-audit --no-fund"
		if has("package-lock.json") {
			cmd = "npm ci --no-audit --no-fund"
		}
		if err := runShell(ctx, dir, cmd, isWindows, out, cfg); err != nil {
			return "", fmt.Errorf("npm 依赖安装失败: %w", err)
		}
		return cmd, nil
	case "python":
		py := "python3"
		venvPy := filepath.Join(".venv", "bin", "python")
		if isWindows {
			py = "python"
			venvPy = filepath.Join(".venv", "Scripts", "python.exe")
		}
		_, _ = fmt.Fprintf(out, "> %s -m venv .venv\n", py)
		if err := runShell(ctx, dir, py+" -m venv .venv", isWindows, out, cfg); err != nil {
			return "", fmt.Errorf("创建 Python venv 失败: %w", err)
		}
		var cmd string
		switch {
		case has("requirements.txt"):
			cmd = venvPy + " -m pip install -r requirements.txt"
		case has("pyproject.toml"):
			cmd = venvPy + " -m pip install ."
		default:
			return "venv created, no manifest", nil
		}
		_, _ = fmt.Fprintf(out, "> %s\n", cmd)
		if err := runShell(ctx, dir, cmd, isWindows, out, cfg); err != nil {
			return "", fmt.Errorf("pip 依赖安装失败: %w", err)
		}
		return cmd, nil
	default:
		return "no runtime, skip", nil
	}
}

// RunBuild 执行部署清单中的 build_command（如 npm run build），失败返回错误。
func RunBuild(dir, command string, isWindows bool, out io.Writer, cfg *config.Config) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := runShell(ctx, dir, command, isWindows, out, cfg); err != nil {
		return fmt.Errorf("构建命令执行失败: %w", err)
	}
	return nil
}
