package api

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"onenginx/internal/deploy"
)

type deployTask struct {
	ID      string               `json:"task_id"`
	Status  string               `json:"status"` // queued | running | done | error
	Stage   string               `json:"stage"`
	Name    string               `json:"name"`
	Started time.Time            `json:"started_at"`
	Updated time.Time            `json:"updated_at"`
	Result  *deploy.DeployResult `json:"result,omitempty"`
	Error   string               `json:"error,omitempty"`
	Log     string               `json:"log,omitempty"`
}

func (s *Server) setTask(task *deployTask, stage, status, errMsg string, res *deploy.DeployResult) {
	s.taskMu.Lock()
	defer s.taskMu.Unlock()
	task.Stage = stage
	if status != "" {
		task.Status = status
	}
	task.Error = errMsg
	if res != nil {
		task.Result = res
	}
	task.Updated = time.Now()
}

func (s *Server) deployHash(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	info, err := s.deploy.GetHash(name)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, info)
}

func (s *Server) deployStatus(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("task"))
	if id == "" {
		writeErr(w, 400, "缺少 task 参数")
		return
	}
	s.taskMu.Lock()
	task, ok := s.tasks[id]
	var snapshot deployTask
	if ok {
		snapshot = *task
	}
	s.taskMu.Unlock()
	if !ok {
		writeErr(w, 404, "部署任务不存在或已过期")
		return
	}
	// 附带依赖安装日志尾部，便于长时间安装时观察进度
	if site, err := s.deploy.GetHash(snapshot.Name); err == nil && site.SiteID != "" {
		logPath := filepath.Join(s.cfg.LogsDir(), site.SiteID, "build.log")
		if data, err := os.ReadFile(logPath); err == nil {
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) > 8 {
				lines = lines[len(lines)-8:]
			}
			snapshot.Log = strings.Join(lines, "\n")
		}
	}
	writeJSON(w, snapshot)
}

func (s *Server) deployBackups(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	list, err := s.deploy.ListBackups(name)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, list)
}

func (s *Server) deployRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string `json:"name"`
		Stamp string `json:"stamp"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	if err := s.deploy.RestoreBackup(strings.TrimSpace(req.Name), strings.TrimSpace(req.Stamp)); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) readDeployUpload(r *http.Request) (deploy.DeployRequest, string, error) {
	if err := r.ParseMultipartForm(200 << 20); err != nil {
		return deploy.DeployRequest{}, "", err
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if err := deploy.ValidateName(name); err != nil {
		return deploy.DeployRequest{}, "", err
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		return deploy.DeployRequest{}, "", err
	}
	defer file.Close()
	tmp := filepath.Join(s.cfg.DataDir, "tmp")
	_ = os.MkdirAll(tmp, 0o755)
	zipPath := filepath.Join(tmp, "upload-"+shortID()+".zip")
	out, err := os.Create(zipPath)
	if err != nil {
		return deploy.DeployRequest{}, "", err
	}
	if _, err := io.Copy(out, io.LimitReader(file, 200<<20)); err != nil {
		_ = out.Close()
		_ = os.Remove(zipPath)
		return deploy.DeployRequest{}, "", err
	}
	_ = out.Close()

	port := 0
	if v := strings.TrimSpace(r.FormValue("port")); v != "" {
		_, _ = fmt.Sscanf(v, "%d", &port)
	}
	req := deploy.DeployRequest{
		Name: name,
		Runtime: strings.TrimSpace(r.FormValue("runtime")),
		DepHash: strings.TrimSpace(r.FormValue("dep_hash")),
		TreeHash: strings.TrimSpace(r.FormValue("tree_hash")),
		StartCommand: strings.TrimSpace(r.FormValue("start_command")),
		BuildCommand: strings.TrimSpace(r.FormValue("build_command")),
		EnvJSON: strings.TrimSpace(r.FormValue("env")),
		ManifestJSON: strings.TrimSpace(r.FormValue("manifest")),
		Port: port,
		ZipPath: zipPath,
		Force: r.FormValue("force") == "1" || strings.EqualFold(r.FormValue("force"), "true"),
		NoRestart: r.FormValue("no_restart") == "1" || strings.EqualFold(r.FormValue("no_restart"), "true"),
	}
	return req, zipPath, nil
}

func (s *Server) deployUpload(w http.ResponseWriter, r *http.Request) {
	req, zipPath, err := s.readDeployUpload(r)
	if err != nil {
		msg := "上传失败或文件过大"
		if _, ok := err.(interface{ Error() string }); ok && !strings.Contains(err.Error(), "multipart") {
			msg = err.Error()
		}
		writeErr(w, 400, msg)
		return
	}
	async := r.FormValue("async") == "1" || strings.EqualFold(r.FormValue("async"), "true")
	if async {
		taskID := shortID()
		task := &deployTask{
			ID: taskID, Status: "queued", Stage: "已上传", Name: req.Name,
			Started: time.Now(), Updated: time.Now(),
		}
		s.taskMu.Lock()
		for id, t := range s.tasks {
			if time.Since(t.Updated) > 2*time.Hour {
				delete(s.tasks, id)
			}
		}
		s.tasks[taskID] = task
		s.taskMu.Unlock()

		req.Stage = func(stage string) {
			s.setTask(task, stage, "running", "", nil)
		}
		go func() {
			defer os.Remove(zipPath)
			s.setTask(task, "解压校验", "running", "", nil)
			res, err := s.deploy.Deploy(req)
			if err != nil {
				s.setTask(task, "失败", "error", err.Error(), nil)
				s.addActivity("error", "deploy", "部署「"+req.Name+"」失败："+err.Error())
				s.claw.Notify("deploy", "部署失败", "服务 "+req.Name+" 部署失败："+err.Error())
				s.publishEvent("sites", map[string]any{"reason": "deploy"})
				return
			}
			s.setTask(task, "完成", "done", "", res)
			s.afterDeploy(res)
		}()
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]any{"task_id": taskID, "status": "queued", "name": req.Name})
		return
	}
	defer os.Remove(zipPath)
	res, err := s.deploy.Deploy(req)
	if err != nil {
		s.addActivity("error", "deploy", "部署「"+req.Name+"」失败："+err.Error())
		s.claw.Notify("deploy", "部署失败", "服务 "+req.Name+" 部署失败："+err.Error())
		writeErr(w, 500, err.Error())
		return
	}
	s.afterDeploy(res)
	writeJSON(w, res)
}

// afterDeploy 在部署完成后刷新图标并广播事件、推送通知。
func (s *Server) afterDeploy(res *deploy.DeployResult) {
	if res == nil {
		return
	}
	if site, err := s.store.GetSite(res.SiteID); err == nil {
		s.usage.Invalidate(s.siteDirPath(*site))
		s.autoRefreshIcon(*site)
	}
	msg := res.Message
	if msg == "" {
		msg = fmt.Sprintf("%s · %s", res.Name, res.Action)
	}
	s.addActivity("success", "deploy", "部署完成："+msg)
	s.claw.Notify("deploy", "部署完成", msg)
	s.publishEvent("sites", map[string]any{"site_id": res.SiteID, "reason": "deploy"})
}
