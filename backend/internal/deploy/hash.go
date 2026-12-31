package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// IgnoredDirs 与客户端强制忽略清单保持一致，保证两端 hash 计算一致。
var IgnoredDirs = map[string]bool{
	".git": true, "node_modules": true, ".venv": true, "venv": true,
	"__pycache__": true, ".pytest_cache": true, ".mypy_cache": true,
}

var depNames = map[string]bool{
	"package.json": true, "package-lock.json": true, "pnpm-lock.yaml": true,
	"yarn.lock": true, "requirements.txt": true, "pyproject.toml": true,
	"poetry.lock": true, "Pipfile": true, "Pipfile.lock": true,
}

func IsDepManifest(rel string) bool {
	return depNames[strings.ToLower(filepath.Base(rel))]
}

// hashEntries 按「相对路径\0文件内容SHA256\n」排序拼接后取 SHA256。
func hashEntries(entries map[string][]byte) string {
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, filepath.ToSlash(k))
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		sum := sha256.Sum256(entries[k])
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(hex.EncodeToString(sum[:])))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// HashesFromMap 从内存文件集合计算依赖 hash 与文件树 hash。
func HashesFromMap(files map[string][]byte) (depHash, treeHash string, count int) {
	deps := map[string][]byte{}
	for k, v := range files {
		if IsDepManifest(k) {
			deps[k] = v
		}
	}
	return hashEntries(deps), hashEntries(files), len(files)
}

// HashesFromDir 从落盘目录计算与客户端一致的 hash。
func HashesFromDir(dir string) (depHash, treeHash string, count int, err error) {
	files := map[string][]byte{}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if rel != "." && IgnoredDirs[strings.ToLower(d.Name())] {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".deploy-") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		files[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		return "", "", 0, err
	}
	depHash, treeHash, count = HashesFromMap(files)
	return
}
