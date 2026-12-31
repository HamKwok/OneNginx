package deploy

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// 默认持久化目录名（任意层级命中即保留旧数据，合并时新版本文件优先）。
var defaultKeepDirs = map[string]bool{
	"data": true, "uploads": true, "storage": true, "db": true, "database": true,
	"media": true, "files": true, ".data": true, "runtime": true,
	"backups": true, "logs": true, "persistent": true, "content": true,
}

// 默认持久化文件后缀（任意层级命中即保留，如 SQLite 数据库及 WAL 文件）。
var defaultKeepSuffixes = []string{
	".db", ".db-wal", ".db-shm", ".db-journal",
	".sqlite", ".sqlite-wal", ".sqlite-shm", ".sqlite-journal", ".sqlite3",
}

// keepRules 描述一次部署更新中需要保留的旧文件/目录。
type keepRules struct {
	dirNames   map[string]bool
	dirPaths   map[string]bool
	filePaths  map[string]bool
	fileSuffix []string
}

func newKeepRules(stagingDir, extra string, manifestKeep []string) *keepRules {
	k := &keepRules{
		dirNames:  map[string]bool{},
		dirPaths:  map[string]bool{},
		filePaths: map[string]bool{},
	}
	for d := range defaultKeepDirs {
		k.dirNames[d] = true
	}
	k.fileSuffix = append(k.fileSuffix, defaultKeepSuffixes...)

	add := func(line string, isDir bool) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			return
		}
		line = strings.TrimPrefix(line, "/")
		line = strings.TrimSuffix(line, "/")
		if line == "" || strings.Contains(line, "..") {
			return
		}
		line = filepath.ToSlash(line)
		if strings.HasPrefix(line, "*.") {
			k.fileSuffix = append(k.fileSuffix, strings.ToLower(line[1:]))
			return
		}
		if isDir {
			k.dirPaths[line] = true
		} else {
			k.filePaths[line] = true
		}
	}

	// 部署清单 keep 列表
	for _, item := range manifestKeep {
		add(item, strings.HasSuffix(strings.TrimSpace(item), "/"))
	}
	// 环境变量追加（逗号分隔）
	for _, item := range strings.Split(extra, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		add(item, strings.HasSuffix(item, "/") || !strings.Contains(filepath.Base(item), "."))
	}
	// 项目根目录 .deploykeep：每行一个路径，目录以 / 结尾
	if f, err := os.Open(filepath.Join(stagingDir, ".deploykeep")); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			add(line, strings.HasSuffix(line, "/"))
		}
		_ = f.Close()
	}
	return k
}

func (k *keepRules) isPreserveDir(rel string) bool {
	rel = strings.Trim(rel, "/")
	if k.dirPaths[rel] {
		return true
	}
	base := pathBase(rel)
	return k.dirNames[base]
}

func (k *keepRules) isPreserveFile(rel string) bool {
	rel = strings.Trim(rel, "/")
	if k.filePaths[rel] || k.dirPaths[rel] {
		return true
	}
	lower := strings.ToLower(rel)
	for _, suf := range k.fileSuffix {
		if strings.HasSuffix(lower, strings.ToLower(suf)) {
			return true
		}
	}
	return false
}

// mergePreserved 把旧版本中的持久化文件合并到新版本目录，
// 只补齐新版本缺失的文件，绝不覆盖新版本已提供的源码与资源。
func mergePreserved(src, dst, rel string, k *keepRules) {
	entries, err := os.ReadDir(src)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		p := name
		if rel != "" {
			p = rel + "/" + name
		}
		if isPreserveDepDir(name) {
			continue
		}
		srcPath := filepath.Join(src, name)
		dstPath := filepath.Join(dst, name)
		if e.IsDir() {
			if k.isPreserveDir(p) {
				copyMissing(srcPath, dstPath)
			} else {
				mergePreserved(srcPath, dstPath, p, k)
			}
		} else if k.isPreserveFile(p) {
			if _, err := os.Stat(dstPath); os.IsNotExist(err) {
				if data, err := os.ReadFile(srcPath); err == nil {
					_ = os.MkdirAll(filepath.Dir(dstPath), 0o755)
					_ = os.WriteFile(dstPath, data, 0o644)
				}
			}
		}
	}
}

func isPreserveDepDir(name string) bool {
	for _, d := range preserveDirs {
		if name == d {
			return true
		}
	}
	return false
}

func copyMissing(src, dst string) {
	_ = filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if _, err := os.Stat(target); err == nil {
			return nil // 新版本已有同名文件，保留新版本
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		_ = os.MkdirAll(filepath.Dir(target), 0o755)
		return os.WriteFile(target, data, 0o644)
	})
}
