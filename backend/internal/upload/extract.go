package upload

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	MaxFileSize  = 100 << 20 // 单个文件 100MB
	MaxTotalSize = 500 << 20 // 解压总大小 500MB
	MaxFileCount = 5000
)

// SafeJoin 校验相对路径不会逃出 root，返回 root 下的绝对路径。
func SafeJoin(root, rel string) (string, error) {
	rel = strings.ReplaceAll(rel, "\\", "/")
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" || strings.Contains(rel, "\x00") {
		return "", fmt.Errorf("非法路径: %q", rel)
	}
	if strings.HasPrefix(rel, "/") || (len(rel) > 1 && rel[1] == ':') {
		return "", fmt.Errorf("禁止绝对路径: %q", rel)
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("路径越界: %q", rel)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absRoot, clean)
	relCheck, err := filepath.Rel(absRoot, target)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("路径越界: %q", rel)
	}
	return target, nil
}

// ExtractArchive 将 zip / tar.gz / tgz / tar 安全解压到 dest，并自动剥离单层根目录。
func ExtractArchive(archivePath, dest string) ([]string, error) {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return nil, err
	}
	lower := strings.ToLower(archivePath)
	var entries []string
	var err error
	switch {
	case strings.HasSuffix(lower, ".zip"):
		entries, err = extractZip(archivePath, dest)
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"),
		strings.HasSuffix(lower, ".tar"):
		entries, err = extractTar(archivePath, dest)
	default:
		return nil, fmt.Errorf("不支持的压缩包格式，仅支持 zip / tar.gz / tgz / tar")
	}
	if err != nil {
		return nil, err
	}
	stripSingleRoot(dest, entries)
	final := []string{}
	_ = filepath.Walk(dest, func(p string, info os.FileInfo, err error) error {
		if err != nil || p == dest {
			return nil
		}
		rel, _ := filepath.Rel(dest, p)
		final = append(final, filepath.ToSlash(rel))
		return nil
	})
	return final, nil
}

func writeEntry(dest, rel string, src io.Reader, size int64, mode os.FileMode) error {
	if size > MaxFileSize {
		return fmt.Errorf("文件过大: %s", rel)
	}
	target, err := SafeJoin(dest, rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	info, err := os.Lstat(target)
	if err == nil && info.IsDir() {
		// 压缩包内存在同名目录与文件，避免目录阻断文件写入
		if err := os.Remove(target); err != nil {
			return err
		}
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode.Perm()|0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	n, err := io.Copy(out, io.LimitReader(src, MaxFileSize+1))
	if err != nil {
		return err
	}
	if n > MaxFileSize {
		return fmt.Errorf("文件过大: %s", rel)
	}
	return nil
}

func extractZip(path, dest string) ([]string, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	entries := []string{}
	var total int64
	for _, f := range r.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		name = strings.TrimSuffix(name, "/")
		if name == "" {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("压缩包包含符号链接，出于安全原因拒绝: %s", name)
		}
		if f.UncompressedSize64 > MaxFileSize {
			return nil, fmt.Errorf("文件过大: %s", name)
		}
		total += int64(f.UncompressedSize64)
		if total > MaxTotalSize || len(entries) > MaxFileCount {
			return nil, fmt.Errorf("压缩包超出大小或文件数限制")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		if f.FileInfo().IsDir() {
			target, err := SafeJoin(dest, name)
			if err != nil {
				_ = rc.Close()
				return nil, err
			}
			if err := os.MkdirAll(target, 0o755); err != nil {
				_ = rc.Close()
				return nil, err
			}
			_ = rc.Close()
		} else {
			err = writeEntry(dest, name, rc, int64(f.UncompressedSize64), f.Mode())
			_ = rc.Close()
			if err != nil {
				return nil, err
			}
		}
		entries = append(entries, name)
	}
	return entries, nil
}

func extractTar(path, dest string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var src io.Reader = f
	if strings.HasSuffix(strings.ToLower(path), ".gz") || strings.HasSuffix(strings.ToLower(path), ".tgz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		src = gz
	}
	tr := tar.NewReader(src)
	entries := []string{}
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		name := strings.ReplaceAll(hdr.Name, "\\", "/")
		name = strings.TrimSuffix(strings.TrimPrefix(name, "/"), "/")
		if name == "" {
			continue
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return nil, fmt.Errorf("压缩包包含链接，出于安全原因拒绝: %s", name)
		}
		if hdr.Size > MaxFileSize {
			return nil, fmt.Errorf("文件过大: %s", name)
		}
		total += hdr.Size
		if total > MaxTotalSize || len(entries) > MaxFileCount {
			return nil, fmt.Errorf("压缩包超出大小或文件数限制")
		}
		mode := os.FileMode(hdr.Mode)
		if hdr.Typeflag == tar.TypeDir {
			target, err := SafeJoin(dest, name)
			if err != nil {
				return nil, err
			}
			if err := os.MkdirAll(target, 0o755); err != nil {
				return nil, err
			}
		} else if hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeRegA {
			if err := writeEntry(dest, name, tr, hdr.Size, mode); err != nil {
				return nil, err
			}
		} else {
			continue
		}
		entries = append(entries, name)
	}
	return entries, nil
}

// stripSingleRoot 当所有条目都在同一个顶层目录内时，剥掉该层以方便直接部署。
func stripSingleRoot(dest string, entries []string) {
	if len(entries) == 0 {
		return
	}
	first := strings.Split(strings.TrimPrefix(entries[0], "/"), "/")[0]
	if first == "" || first == "." {
		return
	}
	for _, e := range entries {
		parts := strings.Split(strings.TrimPrefix(e, "/"), "/")
		if parts[0] != first {
			return
		}
	}
	root := filepath.Join(dest, first)
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return
	}
	children, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, child := range children {
		src := filepath.Join(root, child.Name())
		dst := filepath.Join(dest, child.Name())
		if err := os.Rename(src, dst); err != nil {
			return
		}
	}
	_ = os.Remove(root)
}
