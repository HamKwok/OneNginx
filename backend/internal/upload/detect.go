package upload

import (
	"os"
	"path/filepath"
	"strings"
)

type Detection struct {
	Type         string `json:"type"`
	BuildCommand string `json:"build_command"`
	StartCommand string `json:"start_command"`
	Reason       string `json:"reason"`
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func findExt(dir, ext string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ext) {
			return e.Name()
		}
	}
	return ""
}

// Detect 根据站点目录中的标志性文件推断运行类型与推荐命令。
// {{PORT}} 占位符由平台在启动时替换为实际分配端口，避免跨平台环境变量语法差异。
func Detect(dir string) Detection {
	if exists(dir, "package.json") {
		cmd := "npm start"
		if data, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
			text := string(data)
			if strings.Contains(text, `"dev"`) && !strings.Contains(text, `"start"`) {
				cmd = "npm run dev -- --host 127.0.0.1 --port {{PORT}}"
			}
		}
		return Detection{
			Type: "nodejs", BuildCommand: "npm install --no-audit --no-fund",
			StartCommand: cmd, Reason: "检测到 package.json",
		}
	}
	if exists(dir, "requirements.txt") || exists(dir, "pyproject.toml") || exists(dir, "Pipfile") ||
		exists(dir, "app.py") || exists(dir, "main.py") || exists(dir, "manage.py") || exists(dir, "server.py") {
		start := ""
		build := ""
		if data, err := os.ReadFile(filepath.Join(dir, "requirements.txt")); err == nil {
			text := strings.ToLower(string(data))
			switch {
			case strings.Contains(text, "fastapi"), strings.Contains(text, "uvicorn"):
				start = "uvicorn main:app --host 127.0.0.1 --port {{PORT}}"
			case strings.Contains(text, "flask"):
				start = "flask run --host 127.0.0.1 --port {{PORT}}"
			case strings.Contains(text, "django"):
				start = "python manage.py runserver 127.0.0.1:{{PORT}}"
			}
		}
		if start == "" && exists(dir, "app.py") {
			start = "python app.py"
		}
		if start == "" {
			start = "python main.py"
		}
		if exists(dir, "requirements.txt") {
			build = "python -m pip install -r requirements.txt"
		}
		return Detection{Type: "python", BuildCommand: build, StartCommand: start, Reason: "检测到 Python 项目文件"}
	}
	if exists(dir, "CMakeLists.txt") || exists(dir, "Makefile") || findExt(dir, ".cpp") != "" ||
		findExt(dir, ".cc") != "" || findExt(dir, ".cxx") != "" {
		build := ""
		start := ""
		switch {
		case exists(dir, "CMakeLists.txt"):
			build = "cmake -B build -DCMAKE_BUILD_TYPE=Release && cmake --build build -j2"
			start = "./build/app"
		case exists(dir, "Makefile"):
			build = "make -j2"
			start = "./app"
		default:
			build = "g++ -O2 -std=c++17 -o app *.cpp"
			start = "./app"
		}
		return Detection{Type: "cpp", BuildCommand: build, StartCommand: start, Reason: "检测到 C/C++ 源码或构建文件"}
	}
	if exists(dir, "index.html") || findExt(dir, ".html") != "" {
		return Detection{Type: "static", Reason: "检测到 HTML 静态文件"}
	}
	return Detection{Type: "static", Reason: "未识别到运行时，按静态站点处理"}
}
