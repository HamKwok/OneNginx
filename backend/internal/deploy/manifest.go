package deploy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Manifest 是项目根目录 deploy.json 的部署清单。
// 忽略清单用于上传过滤，保留清单用于服务端更新时保留旧数据，其余项上传后自动配置。
type Manifest struct {
	Name         string            `json:"name"`
	Runtime      string            `json:"runtime"`
	StartCommand string            `json:"start_command"`
	BuildCommand string            `json:"build_command"`
	Env          map[string]string `json:"env"`
	Port         int               `json:"port"`
	Ignore       []string          `json:"ignore"`
	Keep         []string          `json:"keep"`
}

// LoadManifest 读取项目根目录 deploy.json（允许 # 与 // 注释行）。
func LoadManifest(dir string) (*Manifest, error) {
	path := filepath.Join(dir, "deploy.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &Manifest{}, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(data), "\n")
	clean := make([]string, 0, len(lines))
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, "//") {
			continue
		}
		clean = append(clean, line)
	}
	var m Manifest
	if err := json.Unmarshal([]byte(strings.Join(clean, "\n")), &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// ParseManifest 解析随上传提交的清单 JSON 字符串。
func ParseManifest(raw string) (*Manifest, error) {
	if strings.TrimSpace(raw) == "" {
		return &Manifest{}, nil
	}
	var m Manifest
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	return &m, nil
}
