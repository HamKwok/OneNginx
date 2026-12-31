package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"onenginx/internal/cert"
	"onenginx/internal/clawhub"
	"onenginx/internal/config"
	"onenginx/internal/deploy"
	"onenginx/internal/icon"
	"onenginx/internal/monitor"
	"onenginx/internal/nginx"
	"onenginx/internal/platform"
	"onenginx/internal/store"
	"onenginx/internal/supervisor"
)

type Server struct {
	cfg    *config.Config
	drv    platform.Driver
	store  *store.Store
	sup    *supervisor.Manager
	rel    *nginx.Reloader
	certs  *cert.Manager
	icons  *icon.Manager
	deploy *deploy.Manager
	secret []byte
	mu     sync.Mutex
	tasks  map[string]*deployTask
	taskMu sync.Mutex

	sampler  *monitor.Sampler
	access   *monitor.AccessCache
	usage    *monitor.UsageCache
	prober   *monitor.Prober
	hub      *eventHub
	activity *activityLog
	claw     *clawhub.Service

	alertMu    sync.Mutex
	alertState map[string]int
	certAlert  map[string]string
}

func New(cfg *config.Config, drv platform.Driver, st *store.Store,
	sup *supervisor.Manager, rel *nginx.Reloader, cm *cert.Manager) (*Server, error) {
	secretPath := filepath.Join(cfg.DataDir, "db", "secret.key")
	var secret []byte
	if data, err := os.ReadFile(secretPath); err == nil && len(data) >= 32 {
		secret = data
	} else {
		secret = make([]byte, 48)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
		if err := os.WriteFile(secretPath, secret, 0o600); err != nil {
			return nil, err
		}
	}
	s := &Server{
		cfg: cfg, drv: drv, store: st, sup: sup, rel: rel, certs: cm,
		icons:   icon.New(cfg, st),
		deploy:  deploy.New(cfg, drv, st, sup, rel),
		secret:  secret,
		tasks:   map[string]*deployTask{},
		sampler: monitor.NewSampler(drv, cfg.DataDir, 2*time.Second),
		access:  monitor.NewAccessCache(cfg.LogsDir()),
		usage:   monitor.NewUsageCache(30 * time.Second),
		prober:  monitor.NewProber(),
		hub:     newEventHub(),
		activity: newActivityLog(),
		claw:     clawhub.NewService(st),
		alertState: map[string]int{},
		certAlert:  map[string]string{},
	}
	s.icons.SetOnChange(func(siteID string) {
		s.publishEvent("sites", map[string]any{"site_id": siteID, "reason": "icon"})
	})
	s.claw.SetHandler(s.handleClawhubCommand)
	s.sup.OnProcessExit = func(siteID string, restarts int, reason string) {
		name := siteID
		if site, err := s.store.GetSite(siteID); err == nil {
			name = site.Name
		}
		msg := fmt.Sprintf("站点「%s」进程异常退出（%s），已自动重启第 %d 次", name, reason, restarts)
		s.addActivity("error", "site", msg)
		s.claw.Notify("site", "站点进程异常退出", msg)
		s.publishEvent("sites", map[string]any{"site_id": siteID, "reason": "crash"})
	}
	if err := s.ensureAdmin(); err != nil {
		return nil, err
	}
	return s, nil
}

// StartBackground 启动监控采样、健康探测、告警与 ClawHub 消息通道。
func (s *Server) StartBackground(ctx context.Context) {
	s.sampler.Start(ctx)
	go s.claw.Run(ctx)
	go s.probeLoop(ctx)
	go s.alertLoop(ctx)
	go s.iconAutoLoop(ctx)
}

func (s *Server) ensureAdmin() error {
	u, err := s.store.GetUser(s.cfg.AdminUser)
	if err == nil && u != nil {
		return nil
	}
	pass := s.cfg.AdminPassword
	if pass == "" {
		pass = randomPassword(12)
		initial := filepath.Join(s.cfg.DataDir, "db", "initial-password.txt")
		_ = os.WriteFile(initial, []byte("用户名: "+s.cfg.AdminUser+"\n初始密码: "+pass+"\n"), 0o600)
		fmt.Printf("\n  OneNginx 初始管理员账号: %s\n  初始密码: %s\n  密码文件: %s\n\n",
			s.cfg.AdminUser, pass, initial)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return s.store.SaveUser(&store.User{ID: "admin", Username: s.cfg.AdminUser, PasswordHash: string(hash)})
}

func randomPassword(n int) string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

func (s *Server) signToken(username string) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(username)) + "." +
		strconv.FormatInt(time.Now().Add(7*24*time.Hour).Unix(), 10)
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Server) verifyToken(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	payload := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(payload))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(parts[2])) {
		return false
	}
	var exp int64
	if _, err := fmt.Sscanf(parts[1], "%d", &exp); err != nil {
		return false
	}
	return time.Now().Unix() < exp
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" {
			token = r.URL.Query().Get("token")
		}
		if token == "" {
			if c, err := r.Cookie("onenginx_token"); err == nil {
				token = c.Value
			}
		}
		if !s.verifyToken(token) {
			writeErr(w, http.StatusUnauthorized, "登录已过期，请重新登录")
			return
		}
		next(w, r)
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("GET /api/me", s.auth(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, map[string]any{"ok": true}) }))
	mux.HandleFunc("GET /api/overview", s.auth(s.overview))
	mux.HandleFunc("GET /api/stats", s.auth(s.stats))
	mux.HandleFunc("GET /api/events", s.auth(s.events))
	mux.HandleFunc("GET /api/activity", s.auth(s.listActivity))
	mux.HandleFunc("GET /api/deploy/hash", s.auth(s.deployHash))
	mux.HandleFunc("POST /api/deploy", s.auth(s.deployUpload))
	mux.HandleFunc("GET /api/deploy/status", s.auth(s.deployStatus))
	mux.HandleFunc("GET /api/deploy/backups", s.auth(s.deployBackups))
	mux.HandleFunc("POST /api/deploy/restore", s.auth(s.deployRestore))
	mux.HandleFunc("GET /api/system/info", s.auth(s.systemInfo))
	mux.HandleFunc("GET /api/system/nginx-logs", s.auth(s.nginxLogs))

	mux.HandleFunc("GET /api/sites", s.auth(s.listSites))
	mux.HandleFunc("POST /api/sites", s.auth(s.createSite))
	mux.HandleFunc("GET /api/sites/{id}", s.auth(s.getSite))
	mux.HandleFunc("PUT /api/sites/{id}", s.auth(s.updateSite))
	mux.HandleFunc("DELETE /api/sites/{id}", s.auth(s.deleteSite))
	mux.HandleFunc("POST /api/sites/{id}/action", s.auth(s.siteAction))
	mux.HandleFunc("GET /api/sites/{id}/logs", s.auth(s.siteLogs))
	mux.HandleFunc("GET /api/sites/{id}/config", s.auth(s.siteConfig))
	mux.HandleFunc("POST /api/sites/{id}/health", s.auth(s.siteHealth))
	mux.HandleFunc("POST /api/sites/{id}/icon/refresh", s.auth(s.refreshIcon))
	mux.HandleFunc("POST /api/sites/{id}/icon", s.auth(s.uploadIcon))
	mux.HandleFunc("DELETE /api/sites/{id}/icon", s.auth(s.deleteIcon))
	mux.HandleFunc("POST /api/icons/refresh", s.auth(s.refreshAllIcons))
	mux.HandleFunc("GET /api/icons/{id}", s.getIcon)

	mux.HandleFunc("POST /api/upload/archive", s.auth(s.uploadArchive))
	mux.HandleFunc("POST /api/upload/files", s.auth(s.uploadFiles))

	mux.HandleFunc("GET /api/files", s.auth(s.listFiles))
	mux.HandleFunc("GET /api/files/read", s.auth(s.readFile))
	mux.HandleFunc("PUT /api/files/write", s.auth(s.writeFile))
	mux.HandleFunc("POST /api/files/mkdir", s.auth(s.mkdir))
	mux.HandleFunc("POST /api/files/rename", s.auth(s.rename))
	mux.HandleFunc("DELETE /api/files", s.auth(s.deleteFile))

	mux.HandleFunc("GET /api/certs", s.auth(s.listCerts))
	mux.HandleFunc("GET /api/certs/system", s.auth(s.scanSystemCerts))
	mux.HandleFunc("POST /api/certs/upload", s.auth(s.uploadCert))
	mux.HandleFunc("POST /api/certs/adopt", s.auth(s.adoptCert))
	mux.HandleFunc("POST /api/certs/selfsigned", s.auth(s.selfSignedCert))
	mux.HandleFunc("POST /api/certs/le", s.auth(s.issueLECert))
	mux.HandleFunc("POST /api/certs/{id}/default", s.auth(s.setDefaultCert))
	mux.HandleFunc("POST /api/certs/{id}/renew", s.auth(s.renewCert))
	mux.HandleFunc("DELETE /api/certs/{id}", s.auth(s.deleteCert))

	mux.HandleFunc("GET /api/clawhub/config", s.auth(s.getClawhubConfig))
	mux.HandleFunc("PUT /api/clawhub/config", s.auth(s.updateClawhubConfig))
	mux.HandleFunc("POST /api/clawhub/test", s.auth(s.testClawhub))
	mux.HandleFunc("GET /api/clawhub/status", s.auth(s.clawhubStatus))
	mux.HandleFunc("POST /api/clawhub/reset-cursor", s.auth(s.resetClawhubCursor))
	mux.HandleFunc("POST /api/clawhub/clear-logs", s.auth(s.clearClawhubLogs))

	mux.HandleFunc("GET /api/settings", s.auth(s.getSettings))
	mux.HandleFunc("PUT /api/settings", s.auth(s.updateSettings))
	mux.HandleFunc("POST /api/settings/reload-nginx", s.auth(s.reloadNginx))
	mux.HandleFunc("POST /api/settings/backup", s.auth(s.backup))
	mux.HandleFunc("GET /api/settings/backups", s.auth(s.listBackups))

	mux.HandleFunc("/", s.static)
	return mux
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if req.Username == "" || req.Username != s.cfg.AdminUser {
		writeErr(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	u, err := s.store.GetUser(req.Username)
	if err != nil || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.Password)) != nil {
		writeErr(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	token := s.signToken(req.Username)
	http.SetCookie(w, &http.Cookie{
		Name: "onenginx_token", Value: token, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 7 * 24 * 3600,
	})
	writeJSON(w, map[string]any{"token": token, "username": req.Username})
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}
	dir := s.webDir()
	clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
	if clean != "." && !strings.HasPrefix(clean, "..") {
		p := filepath.Join(dir, filepath.FromSlash(clean))
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			// 静态产物带 hash 的资源可长期缓存；index.html 不缓存以便前端及时更新
			if strings.HasPrefix(clean, "assets"+string(os.PathSeparator)) {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.ServeFile(w, r, p)
			return
		}
	}
	index := filepath.Join(dir, "index.html")
	if _, err := os.Stat(index); err == nil {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, index)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, "<h1>OneNginx</h1><p>前端尚未构建，请先构建 frontend 后再访问。</p>")
}

func (s *Server) webDir() string {
	for _, candidate := range []string{
		filepath.Join(s.cfg.DataDir, "web"),
		filepath.Join(filepath.Dir(s.cfg.DataDir), "frontend", "dist"),
		"frontend/dist",
		"/app/web",
	} {
		if info, err := os.Stat(filepath.Join(candidate, "index.html")); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return "frontend/dist"
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": msg})
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	return dec.Decode(dst)
}

func shortID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)[:12]
}
