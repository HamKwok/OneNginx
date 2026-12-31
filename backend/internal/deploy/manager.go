package deploy

import (
	"archive/zip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"onenginx/internal/config"
	"onenginx/internal/nginx"
	"sort"
	"onenginx/internal/platform"
	"onenginx/internal/store"
	"onenginx/internal/supervisor"
	"onenginx/internal/upload"
)

var nameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

var preserveDirs = []string{".venv", "venv", "node_modules"}

func ValidateName(name string) error {
	name = strings.TrimSpace(name)
	if !nameRe.MatchString(name) || strings.Contains(name, "..") {
		return fmt.Errorf("服务名非法：仅允许字母数字开头，可含 . _ -，最长 64 字符，禁止 .. 和路径分隔符")
	}
	return nil
}

func CombinedHash(dep, tree string) string {
	sum := sha256.Sum256([]byte(dep + ":" + tree))
	return hex.EncodeToString(sum[:])
}

type HashInfo struct {
	Exists       bool   `json:"exists"`
	SiteID       string `json:"site_id"`
	Name         string `json:"name"`       // 服务文件夹名（部署匹配键）
	SiteName     string `json:"site_name"`  // 平台中显示的站点名，可与文件夹名不同
	SiteDir      string `json:"site_dir"`
	Runtime      string `json:"runtime"`
	DepHash      string `json:"dep_hash"`
	TreeHash     string `json:"tree_hash"`
	Hash         string `json:"hash"`
	StartCommand string `json:"start_command"`
	Status       string `json:"status"`
	Enabled      bool   `json:"enabled"`
}

type DeployRequest struct {
	Name         string
	Runtime      string
	DepHash      string
	TreeHash     string
	StartCommand string
	BuildCommand string
	EnvJSON      string
	Port         int
	ManifestJSON string
	ZipPath      string
	Force        bool
	NoRestart    bool
	Stage        func(string) // 异步任务进度回调，可为 nil
}

type DeployResult struct {
	Action        string `json:"action"` // created | updated | unchanged
	SiteID        string `json:"site_id"`
	Name          string `json:"name"`
	Runtime       string `json:"runtime"`
	Files         int    `json:"files"`
	StoppedOld    bool   `json:"stopped_old"`
	DepsInstalled bool   `json:"deps_installed"`
	DepsDetail    string `json:"deps_detail"`
	Started       bool   `json:"started"`
	DepHash       string `json:"dep_hash"`
	TreeHash      string `json:"tree_hash"`
	Hash          string `json:"hash"`
	Status        string `json:"status"`
	Message       string `json:"message"`
	BackupStamp   string `json:"backup_stamp,omitempty"`
}

type Manager struct {
	cfg   *config.Config
	drv   platform.Driver
	store *store.Store
	sup   *supervisor.Manager
	rel   *nginx.Reloader
	mu    sync.Mutex
}

func New(cfg *config.Config, drv platform.Driver, st *store.Store,
	sup *supervisor.Manager, rel *nginx.Reloader) *Manager {
	return &Manager{cfg: cfg, drv: drv, store: st, sup: sup, rel: rel}
}

// findSite 以「服务文件夹名」匹配站点：优先匹配 sites/<name>，
// 其次兼容旧版本按站点显示名匹配（仅匹配曾经由部署接口创建、带 hash 的站点）。
// 这样在控制台修改站点显示名称后，部署仍按目录名准确命中同一服务。
func (m *Manager) findSite(name string) (*store.Site, error) {
	sites, err := m.store.ListSites()
	if err != nil {
		return nil, err
	}
	want := strings.ToLower(name)
	for i := range sites {
		s := &sites[i]
		if !store.IsSiteType(s.Type) {
			continue
		}
		dir := strings.Trim(strings.ReplaceAll(s.SiteDir, "\\", "/"), "/")
		if strings.EqualFold(pathBase(dir), want) {
			return s, nil
		}
	}
	for i := range sites {
		s := &sites[i]
		if !store.IsSiteType(s.Type) {
			continue
		}
		if strings.EqualFold(s.Name, name) && (s.DepHash != "" || s.TreeHash != "") {
			return s, nil
		}
	}
	return nil, nil
}

func pathBase(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

func (m *Manager) GetHash(name string) (*HashInfo, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	site, err := m.findSite(name)
	if err != nil {
		return nil, err
	}
	if site == nil {
		return &HashInfo{Exists: false, Name: name, SiteDir: "sites/" + name}, nil
	}
	return &HashInfo{
		Exists: true, SiteID: site.ID, Name: name, SiteName: site.Name, SiteDir: site.SiteDir,
		Runtime: site.Type,
		DepHash: site.DepHash, TreeHash: site.TreeHash,
		Hash: CombinedHash(site.DepHash, site.TreeHash),
		StartCommand: site.StartCommand, Status: site.Status, Enabled: site.Enabled,
	}, nil
}

func (m *Manager) syncNginx() error {
	sites, err := m.store.ListSites()
	if err != nil {
		return err
	}
	certs, err := m.store.ListCerts()
	if err != nil {
		return err
	}
	certMap := map[string]store.Certificate{}
	for _, c := range certs {
		certMap[c.ID] = c
	}
	return m.rel.Sync(sites, certMap)
}

func (m *Manager) allocatePort() (int, error) {
	sites, err := m.store.ListSites()
	if err != nil {
		return 0, err
	}
	used := map[int]bool{}
	for _, s := range sites {
		if s.Port > 0 {
			used[s.Port] = true
		}
	}
	for p := m.cfg.SitePortStart; p <= m.cfg.SitePortEnd; p++ {
		if used[p] {
			continue
		}
		ln, err := net.Listen("tcp", ":"+strconv.Itoa(p))
		if err == nil {
			_ = ln.Close()
			return p, nil
		}
	}
	return 0, fmt.Errorf("没有可用的站点端口（%d-%d）", m.cfg.SitePortStart, m.cfg.SitePortEnd)
}

func extractZipTo(zipPath, dest string) (map[string][]byte, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("打开压缩包失败: %w", err)
	}
	defer r.Close()
	files := map[string][]byte{}
	var total int64
	for _, f := range r.File {
		if f.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("压缩包包含符号链接，拒绝: %s", f.Name)
		}
		name := strings.ReplaceAll(f.Name, "\\", "/")
		name = strings.TrimSuffix(name, "/")
		if name == "" {
			continue
		}
		target, err := upload.SafeJoin(dest, name)
		if err != nil {
			return nil, err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return nil, err
			}
			continue
		}
		total += int64(f.UncompressedSize64)
		if total > upload.MaxTotalSize || f.UncompressedSize64 > upload.MaxFileSize || len(files) > upload.MaxFileCount {
			return nil, fmt.Errorf("压缩包超出大小或文件数限制")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, upload.MaxFileSize+1))
		_ = rc.Close()
		if err != nil || len(data) > upload.MaxFileSize {
			return nil, fmt.Errorf("读取文件失败: %s", name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return nil, err
		}
		files[filepath.ToSlash(name)] = data
	}
	return files, nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		return os.WriteFile(target, data, 0o644)
	})
}

func (m *Manager) waitStopped(siteID string, internalPort int) error {
	for i := 0; i < 50; i++ {
		running, _, _, _ := m.sup.Status(siteID)
		if !running {
			if internalPort <= 0 {
				return nil
			}
			ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(internalPort))
			if err == nil {
				_ = ln.Close()
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("旧进程未退出或端口未释放，已保留旧版本")
}

func (m *Manager) rollback(id, bakDir, targetDir string, oldSite *store.Site) {
	m.sup.Stop(id)
	_ = os.RemoveAll(targetDir)
	if bakDir != "" {
		_ = os.Rename(bakDir, targetDir)
	}
	if oldSite != nil {
		_ = m.store.SaveSite(oldSite)
		if oldSite.Enabled && oldSite.StartCommand != "" {
			_ = m.sup.Start(oldSite)
		}
	}
	_ = m.syncNginx()
}

func (m *Manager) Deploy(req DeployRequest) (*DeployResult, error) {
	stage := func(s string) {
		if req.Stage != nil {
			req.Stage(s)
		}
	}
	if err := ValidateName(req.Name); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	stage("解压校验")
	tmpDir := filepath.Join(m.cfg.DataDir, "tmp")
	_ = os.MkdirAll(tmpDir, 0o755)
	staging := filepath.Join(tmpDir, fmt.Sprintf("deploy-%s-%d", req.Name, time.Now().UnixNano()))
	defer os.RemoveAll(staging)
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return nil, err
	}
	files, err := extractZipTo(req.ZipPath, staging)
	if err != nil {
		return nil, err
	}
	depHash, treeHash, fileCount := HashesFromMap(files)
	// 合并部署清单：压缩包内 deploy.json 为基线，请求显式字段覆盖
	manifest, _ := LoadManifest(staging)
	if req.ManifestJSON != "" {
		if parsed, err := ParseManifest(req.ManifestJSON); err == nil {
			if parsed.Runtime != "" {
				manifest.Runtime = parsed.Runtime
			}
			if parsed.StartCommand != "" {
				manifest.StartCommand = parsed.StartCommand
			}
			if parsed.BuildCommand != "" {
				manifest.BuildCommand = parsed.BuildCommand
			}
			if len(parsed.Env) > 0 {
				manifest.Env = parsed.Env
			}
			if parsed.Port > 0 {
				manifest.Port = parsed.Port
			}
			manifest.Keep = append(manifest.Keep, parsed.Keep...)
		}
	}
	runtime := strings.ToLower(strings.TrimSpace(req.Runtime))
	if runtime == "" || runtime == "auto" {
		runtime = strings.ToLower(strings.TrimSpace(manifest.Runtime))
	}
	if runtime == "" || runtime == "auto" {
		runtime = DetectRuntime(files)
	}
	if runtime != "" && runtime != "python" && runtime != "nodejs" {
		return nil, fmt.Errorf("不支持的运行时: %s", runtime)
	}
	if req.DepHash != "" && req.DepHash != depHash {
		return nil, fmt.Errorf("依赖清单 hash 不一致（客户端 %s / 服务端 %s）", req.DepHash, depHash)
	}
	if req.TreeHash != "" && req.TreeHash != treeHash {
		return nil, fmt.Errorf("文件树 hash 不一致（客户端 %s / 服务端 %s）", req.TreeHash, treeHash)
	}

	env := map[string]string{}
	if len(manifest.Env) > 0 {
		for k, v := range manifest.Env {
			env[k] = v
		}
	}
	if strings.TrimSpace(req.EnvJSON) != "" {
		var fromReq map[string]string
		if json.Unmarshal([]byte(req.EnvJSON), &fromReq) == nil {
			for k, v := range fromReq {
				env[k] = v
			}
		}
	}
	buildCmd := strings.TrimSpace(req.BuildCommand)
	if buildCmd == "" {
		buildCmd = strings.TrimSpace(manifest.BuildCommand)
	}
	portOverride := req.Port
	if portOverride <= 0 {
		portOverride = manifest.Port
	}

	existing, err := m.findSite(req.Name)
	if err != nil {
		return nil, err
	}
	startCmd := strings.TrimSpace(req.StartCommand)
	if startCmd == "" {
		startCmd = strings.TrimSpace(manifest.StartCommand)
	}
	res := &DeployResult{
		Name: req.Name, Runtime: runtime, Files: fileCount,
		DepHash: depHash, TreeHash: treeHash, Hash: CombinedHash(depHash, treeHash),
	}
	if existing != nil && !req.Force &&
		existing.DepHash == depHash && existing.TreeHash == treeHash &&
		(startCmd == "" || startCmd == existing.StartCommand) {
		res.Action = "unchanged"
		res.SiteID = existing.ID
		res.Status = existing.Status
		res.Message = "hash 无变化，跳过上传"
		return res, nil
	}

	if existing == nil {
		port := portOverride
		if port > 0 && (port < m.cfg.SitePortStart || port > m.cfg.SitePortEnd || !portFree(port)) {
			return nil, fmt.Errorf("清单指定的端口 %d 不在可用范围（%d-%d）或已被占用", port, m.cfg.SitePortStart, m.cfg.SitePortEnd)
		}
		if port == 0 {
			var err error
			port, err = m.allocatePort()
			if err != nil {
				return nil, err
			}
		}
		id := shortID()
		siteDir := filepath.ToSlash(filepath.Join("sites", req.Name))
		targetDir := m.cfg.ResolveDataPath(siteDir)
		if _, err := os.Stat(targetDir); err == nil {
			return nil, fmt.Errorf("目录 %s 已存在但未注册为服务，请先在控制台处理，避免覆盖已有文件", siteDir)
		}
		site := &store.Site{
			ID: id, Name: req.Name, Type: runtime, Enabled: startCmd != "",
			SiteDir: siteDir, DocRoot: ".",
			StartCommand: startCmd, BuildCommand: buildCmd, EnvVars: env,
			DepHash: depHash, TreeHash: treeHash,
			Status: "stopped",
		}
		if startCmd == "" {
			site.Description = "待配置启动命令"
		}
		site.Normalize()
		site.Port = port
		if err := os.Rename(staging, targetDir); err != nil {
			return nil, err
		}
		_ = os.MkdirAll(filepath.Join(m.cfg.LogsDir(), id), 0o755)
		logFile, err := os.OpenFile(filepath.Join(m.cfg.LogsDir(), id, "build.log"),
			os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			_ = os.RemoveAll(targetDir)
			return nil, err
		}
		stage("安装依赖")
		detail, depErr := InstallDeps(targetDir, runtime, m.cfg.IsWindows, logFile, m.cfg)
		_ = logFile.Close()
		if depErr != nil {
			_ = os.RemoveAll(targetDir)
			return nil, depErr
		}
		res.DepsInstalled = true
		res.DepsDetail = detail
		if buildCmd != "" {
			stage("执行构建")
			_ = os.MkdirAll(filepath.Join(m.cfg.LogsDir(), id), 0o755)
			buildLog, err := os.OpenFile(filepath.Join(m.cfg.LogsDir(), id, "build.log"),
				os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
			if err == nil {
				_, _ = fmt.Fprintf(buildLog, "> %s\n", buildCmd)
				err = RunBuild(targetDir, buildCmd, m.cfg.IsWindows, buildLog, m.cfg)
				_ = buildLog.Close()
			}
			if err != nil {
				_ = os.RemoveAll(targetDir)
				return nil, err
			}
		}
		if err := m.store.SaveSite(site); err != nil {
			_ = os.RemoveAll(targetDir)
			return nil, err
		}
		if startCmd != "" && !req.NoRestart {
			stage("启动服务")
			if err := m.sup.Start(site); err != nil {
				_ = m.store.DeleteSite(id)
				_ = os.RemoveAll(targetDir)
				return nil, fmt.Errorf("启动服务失败: %w", err)
			}
			site.Status = "running"
			_ = m.store.SaveSite(site)
			if err := m.syncNginx(); err != nil {
				return nil, fmt.Errorf("同步网关配置失败: %w", err)
			}
			res.Started = true
		}
		res.Action = "created"
		res.SiteID = id
		res.Status = site.Status
		stage("完成")
		return res, nil
	}

	// 已存在：停止旧进程并确认退出
	oldSite := *existing
	stage("停止旧进程")
	m.sup.Stop(oldSite.ID)
	if err := m.waitStopped(oldSite.ID, oldSite.InternalPort); err != nil {
		return nil, err
	}
	res.StoppedOld = true

	stage("同步文件")
	targetDir := m.cfg.ResolveDataPath(oldSite.SiteDir)
	bakDir := filepath.Join(m.cfg.SitesDir(), pathBase(oldSite.SiteDir)+".bak-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	if err := os.Rename(targetDir, bakDir); err != nil {
		return nil, fmt.Errorf("备份旧版本失败: %w", err)
	}
	if err := os.Rename(staging, targetDir); err != nil {
		_ = os.Rename(bakDir, targetDir)
		return nil, err
	}
	// 保留依赖目录
	for _, d := range preserveDirs {
		src := filepath.Join(bakDir, d)
		if info, err := os.Stat(src); err == nil && info.IsDir() {
			_ = copyDir(src, filepath.Join(targetDir, d))
		}
	}
	// 合并保留持久化数据（数据库、上传文件、部署清单 keep 等），新版本文件优先
	mergePreserved(bakDir, targetDir, "", newKeepRules(targetDir, os.Getenv("DEPLOY_KEEP_PATHS"), manifest.Keep))
	needDeps := req.Force || oldSite.DepHash != depHash || oldSite.DepHash == ""
	if needDeps {
		stage("安装依赖")
		_ = os.MkdirAll(filepath.Join(m.cfg.LogsDir(), oldSite.ID), 0o755)
		logFile, err := os.OpenFile(filepath.Join(m.cfg.LogsDir(), oldSite.ID, "build.log"),
			os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			m.rollback(oldSite.ID, bakDir, targetDir, &oldSite)
			return nil, err
		}
		detail, depErr := InstallDeps(targetDir, runtime, m.cfg.IsWindows, logFile, m.cfg)
		_ = logFile.Close()
		if depErr != nil {
			m.rollback(oldSite.ID, bakDir, targetDir, &oldSite)
			return nil, depErr
		}
		res.DepsInstalled = true
		res.DepsDetail = detail
	}
	if buildCmd != "" {
		stage("执行构建")
		_ = os.MkdirAll(filepath.Join(m.cfg.LogsDir(), oldSite.ID), 0o755)
		buildLog, err := os.OpenFile(filepath.Join(m.cfg.LogsDir(), oldSite.ID, "build.log"),
			os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = fmt.Fprintf(buildLog, "> %s\n", buildCmd)
			err = RunBuild(targetDir, buildCmd, m.cfg.IsWindows, buildLog, m.cfg)
			_ = buildLog.Close()
		}
		if err != nil {
			m.rollback(oldSite.ID, bakDir, targetDir, &oldSite)
			return nil, err
		}
	}

	updated := oldSite
	updated.Type = runtime
	updated.DepHash = depHash
	updated.TreeHash = treeHash
	updated.BuildCommand = buildCmd
	if updated.EnvVars == nil {
		updated.EnvVars = map[string]string{}
	}
	for k, v := range env {
		updated.EnvVars[k] = v
	}
	if portOverride > 0 && portOverride != updated.Port {
		if portOverride < m.cfg.SitePortStart || portOverride > m.cfg.SitePortEnd || !portFree(portOverride) {
			m.rollback(oldSite.ID, bakDir, targetDir, &oldSite)
			return nil, fmt.Errorf("清单指定的端口 %d 不可用", portOverride)
		}
		updated.Port = portOverride
	}
	if startCmd != "" {
		updated.StartCommand = startCmd
	}
	if updated.StartCommand == "" {
		updated.Enabled = false
		updated.Status = "stopped"
		updated.Description = "待配置启动命令"
	} else {
		updated.Enabled = true
		updated.Description = ""
	}
	if err := m.store.SaveSite(&updated); err != nil {
		m.rollback(oldSite.ID, bakDir, targetDir, &oldSite)
		return nil, err
	}
	if updated.Enabled && !req.NoRestart {
		stage("启动服务")
		if err := m.sup.Start(&updated); err != nil {
			m.rollback(oldSite.ID, bakDir, targetDir, &oldSite)
			return nil, fmt.Errorf("启动新版本失败: %w", err)
		}
		updated.Status = "running"
		_ = m.store.SaveSite(&updated)
		if err := m.syncNginx(); err != nil {
			m.rollback(oldSite.ID, bakDir, targetDir, &oldSite)
			return nil, fmt.Errorf("同步网关配置失败: %w", err)
		}
		res.Started = true
	}
	res.BackupStamp = m.archiveBackup(oldSite.Name, bakDir, &oldSite)
	res.Action = "updated"
	res.SiteID = updated.ID
	res.Status = updated.Status
	stage("完成")
	return res, nil
}

var backupStampRe = regexp.MustCompile(`^\d{8}-\d{6}\.\d{3}$`)

type BackupInfo struct {
	Stamp     string `json:"stamp"`
	CreatedAt string `json:"created_at"`
}

func (m *Manager) backupsDir(name string) string {
	return filepath.Join(m.cfg.DataDir, "backups", "deploy", name)
}

// archiveBackup 归档旧版本（含运行数据），最多保留最近 3 份，供误更新后恢复。
func (m *Manager) archiveBackup(name, bakDir string, oldSite *store.Site) string {
	dir := m.backupsDir(name)
	_ = os.MkdirAll(dir, 0o755)
	stamp := time.Now().Format("20060102-150405.000")
	dest := filepath.Join(dir, stamp)
	if oldSite != nil {
		if meta, err := json.Marshal(oldSite); err == nil {
			_ = os.WriteFile(filepath.Join(bakDir, ".deploy-meta.json"), meta, 0o644)
		}
	}
	if err := os.Rename(bakDir, dest); err != nil {
		_ = os.RemoveAll(bakDir)
		return ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return stamp
	}
	var stamps []string
	for _, e := range entries {
		if e.IsDir() && backupStampRe.MatchString(e.Name()) {
			stamps = append(stamps, e.Name())
		}
	}
	sort.Strings(stamps)
	for i := 0; i < len(stamps)-3; i++ {
		_ = os.RemoveAll(filepath.Join(dir, stamps[i]))
	}
	return stamp
}

func (m *Manager) ListBackups(name string) ([]BackupInfo, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(m.backupsDir(name))
	if os.IsNotExist(err) {
		return []BackupInfo{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := []BackupInfo{}
	for _, e := range entries {
		if !e.IsDir() || !backupStampRe.MatchString(e.Name()) {
			continue
		}
		t, err := time.ParseInLocation("20060102-150405.000", e.Name(), time.Local)
		created := ""
		if err == nil {
			created = t.Format(time.RFC3339)
		}
		result = append(result, BackupInfo{Stamp: e.Name(), CreatedAt: created})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Stamp > result[j].Stamp })
	return result, nil
}

// RestoreBackup 将指定归档版本恢复为当前服务目录（保留服务 ID、端口与对外配置）。
func (m *Manager) RestoreBackup(name, stamp string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if !backupStampRe.MatchString(stamp) {
		return fmt.Errorf("备份标识非法")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	site, err := m.findSite(name)
	if err != nil {
		return err
	}
	if site == nil {
		return fmt.Errorf("服务不存在: %s", name)
	}
	backup := filepath.Join(m.backupsDir(name), stamp)
	if _, err := os.Stat(backup); err != nil {
		return fmt.Errorf("备份不存在: %s", stamp)
	}
	oldSite := *site
	m.sup.Stop(oldSite.ID)
	if err := m.waitStopped(oldSite.ID, oldSite.InternalPort); err != nil {
		return err
	}
	targetDir := m.cfg.ResolveDataPath(oldSite.SiteDir)
	restoreDir := filepath.Join(m.cfg.DataDir, "tmp", "restore-"+shortID())
	_ = os.RemoveAll(restoreDir)
	if err := copyDir(backup, restoreDir); err != nil {
		return err
	}
	_ = os.RemoveAll(filepath.Join(restoreDir, ".deploy-meta.json"))
	tmpOld := targetDir + ".restore-old-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := os.Rename(targetDir, tmpOld); err != nil {
		_ = os.RemoveAll(restoreDir)
		return err
	}
	if err := os.Rename(restoreDir, targetDir); err != nil {
		_ = os.Rename(tmpOld, targetDir)
		_ = os.RemoveAll(restoreDir)
		return err
	}
	_ = os.RemoveAll(tmpOld)

	if meta, err := os.ReadFile(filepath.Join(backup, ".deploy-meta.json")); err == nil {
		var old store.Site
		if json.Unmarshal(meta, &old) == nil {
			oldSite.DepHash = old.DepHash
			oldSite.TreeHash = old.TreeHash
			oldSite.StartCommand = old.StartCommand
			oldSite.Type = old.Type
		}
	}
	if err := m.store.SaveSite(&oldSite); err != nil {
		return err
	}
	if oldSite.Enabled && oldSite.StartCommand != "" {
		if err := m.sup.Start(&oldSite); err != nil {
			return fmt.Errorf("恢复后启动失败: %w", err)
		}
		oldSite.Status = "running"
		_ = m.store.SaveSite(&oldSite)
	}
	return m.syncNginx()
}

func portFree(p int) bool {
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(p))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func shortID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}
