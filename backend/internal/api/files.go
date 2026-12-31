package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type fileItem struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
}

func (s *Server) allowedRoots() []string {
	roots := []string{s.cfg.DataDir}
	if s.cfg.SystemCertDir != "" {
		roots = append(roots, s.cfg.SystemCertDir)
	}
	for _, extra := range strings.Split(os.Getenv("EXTRA_DIRS"), ",") {
		extra = strings.TrimSpace(extra)
		if extra != "" {
			roots = append(roots, extra)
		}
	}
	return roots
}

func (s *Server) safePath(input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return s.cfg.DataDir, nil
	}
	var candidate string
	if filepath.IsAbs(input) || (len(input) > 1 && input[1] == ':') {
		candidate = filepath.Clean(input)
	} else {
		candidate = filepath.Join(s.cfg.DataDir, filepath.FromSlash(input))
	}
	abs, err := filepath.Abs(candidate)
	if err != nil {
		return "", err
	}
	for _, root := range s.allowedRoots() {
		r, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		if abs == r || strings.HasPrefix(abs, r+string(os.PathSeparator)) {
			return abs, nil
		}
	}
	return "", fmt.Errorf("路径不在允许的数据目录内")
}

func (s *Server) relDisplay(p string) string {
	rel, err := filepath.Rel(s.cfg.DataDir, p)
	if err != nil {
		return filepath.ToSlash(p)
	}
	return filepath.ToSlash(rel)
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	p, err := s.safePath(r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		writeErr(w, 400, "读取目录失败: "+err.Error())
		return
	}
	items := []fileItem{}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, fileItem{
			Name: e.Name(), Path: s.relDisplay(filepath.Join(p, e.Name())),
			IsDir: e.IsDir(), Size: info.Size(), ModTime: info.ModTime(),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	writeJSON(w, map[string]any{"path": s.relDisplay(p), "items": items})
}

func (s *Server) readFile(w http.ResponseWriter, r *http.Request) {
	p, err := s.safePath(r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		writeErr(w, 400, "文件不存在")
		return
	}
	if info.Size() > 2<<20 {
		writeErr(w, 400, "文件超过 2MB，请通过文件管理器外的工具编辑")
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"path": s.relDisplay(p), "content": string(data)})
}

func (s *Server) writeFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	p, err := s.safePath(req.Path)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if len(req.Content) > 2<<20 {
		writeErr(w, 400, "内容过大")
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := os.WriteFile(p, []byte(req.Content), 0o644); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "path": s.relDisplay(p)})
}

func (s *Server) mkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	p, err := s.safePath(req.Path)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) rename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	from, err := s.safePath(req.From)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	to, err := s.safePath(req.To)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if _, err := os.Stat(from); err != nil {
		writeErr(w, 400, "源路径不存在")
		return
	}
	if err := os.Rename(from, to); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) deleteFile(w http.ResponseWriter, r *http.Request) {
	p, err := s.safePath(r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	protected := []string{s.cfg.DataDir, s.cfg.SitesDir(), s.cfg.CertsDir(), s.cfg.DBPath(), s.cfg.NginxDir()}
	for _, g := range protected {
		if p == g {
			writeErr(w, 400, "该目录受保护，不能删除")
			return
		}
	}
	if err := os.RemoveAll(p); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}
