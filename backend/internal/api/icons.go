package api

import (
	"io"
	"net/http"
	"strconv"
	"sync"

	"onenginx/internal/store"
)

func (s *Server) getIcon(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	site, err := s.store.GetSite(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	path, mime := s.icons.FilePath(id)
	if path == "" {
		path, mime = s.icons.Get(id, s.iconTargets(*site))
	}
	if path == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", mime)
	if r.URL.Query().Get("v") != "" && r.URL.Query().Get("v") != "0" {
		w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeFile(w, r, path)
}

func (s *Server) refreshIcon(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	site, err := s.store.GetSite(id)
	if err != nil {
		writeErr(w, 404, "站点不存在")
		return
	}
	if err := s.icons.Refresh(id, s.iconTargets(*site)); err != nil {
		writeErr(w, 400, "未获取到站点图标: "+err.Error())
		return
	}
	s.addActivity("success", "icon", "已刷新站点「"+site.Name+"」的图标")
	s.publishEvent("sites", map[string]any{"site_id": id, "reason": "icon"})
	writeJSON(w, map[string]any{"ok": true, "url": s.icons.URL(id), "info": s.icons.Info(id)})
}

func (s *Server) refreshAllIcons(w http.ResponseWriter, r *http.Request) {
	sites, err := s.store.ListSites()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	type result struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		OK    bool   `json:"ok"`
		Error string `json:"error,omitempty"`
	}
	results := make([]result, len(sites))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i, site := range sites {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, site store.Site) {
			defer wg.Done()
			defer func() { <-sem }()
			res := result{ID: site.ID, Name: site.Name}
			if err := s.icons.Refresh(site.ID, s.iconTargets(site)); err != nil {
				res.Error = err.Error()
			} else {
				res.OK = true
			}
			results[i] = res
		}(i, site)
	}
	wg.Wait()
	okCount := 0
	for _, res := range results {
		if res.OK {
			okCount++
		}
	}
	s.addActivity("info", "icon", "批量刷新站点图标，成功 "+itoa(okCount)+" / "+itoa(len(sites)))
	s.publishEvent("sites", map[string]any{"reason": "icons"})
	writeJSON(w, map[string]any{"ok": true, "total": len(sites), "refreshed": okCount, "results": results})
}

func (s *Server) uploadIcon(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	site, err := s.store.GetSite(id)
	if err != nil {
		writeErr(w, 404, "站点不存在")
		return
	}
	if err := r.ParseMultipartForm(2 << 20); err != nil {
		writeErr(w, 400, "上传文件过大或格式错误")
		return
	}
	f, header, err := r.FormFile("file")
	if err != nil {
		writeErr(w, 400, "请选择图标文件")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := s.icons.Upload(id, header.Filename, data); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.addActivity("success", "icon", "已上传站点「"+site.Name+"」的自定义图标")
	s.publishEvent("sites", map[string]any{"site_id": id, "reason": "icon"})
	writeJSON(w, map[string]any{"ok": true, "url": s.icons.URL(id), "info": s.icons.Info(id)})
}

func (s *Server) deleteIcon(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.store.GetSite(id); err != nil {
		writeErr(w, 404, "站点不存在")
		return
	}
	_ = s.icons.Clear(id)
	s.publishEvent("sites", map[string]any{"site_id": id, "reason": "icon"})
	writeJSON(w, map[string]any{"ok": true})
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
