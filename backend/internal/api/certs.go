package api

import (
	"io"
	"net/http"
	"os"
	"path/filepath"

	"onenginx/internal/cert"
)

func (s *Server) listCerts(w http.ResponseWriter, r *http.Request) {
	certs, err := s.store.ListCerts()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, certs)
}

func (s *Server) scanSystemCerts(w http.ResponseWriter, r *http.Request) {
	cands, err := cert.ScanSystem(s.cfg.SystemCertsDir())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"dir": s.cfg.SystemCertsDir(), "certs": cands})
}

func (s *Server) uploadCert(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		writeErr(w, 400, "上传失败")
		return
	}
	readField := func(name string) ([]byte, error) {
		f, _, err := r.FormFile(name)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return io.ReadAll(io.LimitReader(f, 2<<20))
	}
	certPEM, err := readField("cert")
	if err != nil {
		writeErr(w, 400, "请上传证书文件（PEM 格式）")
		return
	}
	keyPEM, err := readField("key")
	if err != nil {
		writeErr(w, 400, "请上传私钥文件（PEM 格式）")
		return
	}
	name := r.FormValue("name")
	if name == "" {
		name = "上传证书"
	}
	c, err := s.certs.SaveUpload(name, certPEM, keyPEM)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, c)
}

func (s *Server) adoptCert(w http.ResponseWriter, r *http.Request) {
	var req cert.Candidate
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	if _, err := s.safePath(req.CertPath); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if _, err := s.safePath(req.KeyPath); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	c, err := s.certs.AdoptSystem(req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, c)
}

func (s *Server) selfSignedCert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Domain string `json:"domain"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	c, err := s.certs.EnsureSelfSigned(req.Domain)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.addActivity("success", "cert", "生成自签证书「"+c.Name+"」")
	s.publishEvent("certs", map[string]any{"id": c.ID})
	writeJSON(w, c)
}

func (s *Server) issueLECert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Domain string `json:"domain"`
		Email  string `json:"email"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	c, err := s.certs.IssueLE(req.Domain, req.Email)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.addActivity("success", "cert", "Let's Encrypt 证书签发成功："+req.Domain)
	s.claw.Notify("cert", "证书签发成功", "域名 "+req.Domain+" 的 Let's Encrypt 证书已签发")
	s.publishEvent("certs", map[string]any{"id": c.ID})
	s.publishEvent("sites", map[string]any{"reason": "cert"})
	writeJSON(w, c)
}

func (s *Server) renewCert(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	c, err := s.store.GetCert(id)
	if err != nil {
		writeErr(w, 404, "证书不存在")
		return
	}
	if c.Source != "letsencrypt" {
		writeErr(w, 400, "仅 Let's Encrypt 证书支持在线续期，请重新上传或重新签发")
		return
	}
	if len(c.Domains) == 0 {
		writeErr(w, 400, "证书没有可用域名")
		return
	}
	renewed, err := s.certs.IssueLE(c.Domains[0], s.cfg.LeEmail)
	if err != nil {
		s.addActivity("error", "cert", "证书续期失败："+err.Error())
		writeErr(w, 500, err.Error())
		return
	}
	if err := s.syncNginx(); err != nil {
		writeErr(w, 500, "证书已续期，但 Nginx 重载失败: "+err.Error())
		return
	}
	s.addActivity("success", "cert", "证书「"+renewed.Name+"」已续期")
	s.publishEvent("certs", map[string]any{"id": id})
	writeJSON(w, renewed)
}

func (s *Server) setDefaultCert(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	certs, err := s.store.ListCerts()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	found := false
	for i := range certs {
		certs[i].IsDefault = certs[i].ID == id
		if certs[i].IsDefault {
			found = true
		}
		if err := s.store.SaveCert(&certs[i]); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if !found {
		writeErr(w, 404, "证书不存在")
		return
	}
	s.addActivity("info", "cert", "已切换默认证书")
	s.publishEvent("certs", map[string]any{"id": id})
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) deleteCert(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	c, err := s.store.GetCert(id)
	if err != nil {
		writeErr(w, 404, "证书不存在")
		return
	}
	if err := s.store.DeleteCert(id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if c.Source == "upload" || c.Source == "letsencrypt" || c.Source == "selfsigned" {
		certsRoot, _ := filepath.Abs(s.cfg.CertsDir())
		for _, p := range []string{c.CertPath, c.KeyPath} {
			abs, err := filepath.Abs(p)
			if err == nil && abs != certsRoot && filepath.Dir(abs) == certsRoot {
				_ = os.Remove(abs)
			}
		}
	}
	s.addActivity("info", "cert", "删除证书「"+c.Name+"」")
	s.publishEvent("certs", map[string]any{"id": id})
	writeJSON(w, map[string]any{"ok": true})
}
