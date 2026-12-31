# OneNginx

轻量级 Nginx 可视化托管平台：在单个容器内管理静态站点、Python / Node.js / C++ 动态应用、域名反向代理与重定向、HTTPS 证书、站点文件，并提供主机与站点级实时监控、ClawHub 消息推送与远程命令。

## 功能概览

- **站点托管**：上传压缩包 / 文件夹或手动创建，自动识别类型并分配端口（`SITE_PORT_START`–`SITE_PORT_END`），动态站点由守护进程管理并支持崩溃自动重启、环境变量与构建命令。
- **反向代理与证书**：域名代理、WebSocket、自定义 location / 请求头、Basic Auth、强制 HTTPS；支持系统证书目录扫描、PEM 上传、自签证书、Let's Encrypt 自动签发与续期。
- **全新控制台**：浅色 / 深色主题、响应式布局、实时事件同步（SSE）、资源趋势图表、站点详情抽屉。
- **监控与告警**：主机 CPU / 内存 / 磁盘 / 网络采样历史，站点进程信息（PID、CPU、内存、线程、句柄、运行时长、重启次数）、目录占用、访问统计与平均延迟、HTTP 健康探测、资源 / 健康 / 证书告警。
- **网站图标**：自动抓取、手动刷新、批量刷新、自定义上传、自动定时刷新周期设置，刷新后浏览器缓存自动失效。
- **ClawHub 通知**：事件推送与远程命令（`/status`、`/sites`、`/logs`、`/restart` 等），详见 [CLAWHUB_GUIDE.md](CLAWHUB_GUIDE.md)。
- **一键部署业务项目**：`deploy.py` + `deploy.json` 部署清单，支持依赖 hash 增量安装、数据保留与旧版本备份，详见 [DEPLOY_MANIFEST_GUIDE.md](DEPLOY_MANIFEST_GUIDE.md)。

## 快速部署（Linux 服务器 / NAS）

要求：Docker 与 Docker Compose 插件，Linux 主机（推荐因使用 `network_mode: host`）。

```bash
git clone <你的仓库地址> OneNginx
cd OneNginx
cp .env.example .env
# 编辑 .env：至少按需设置 ADMIN_PASSWORD、SYSTEM_CERT_DIR、端口
docker compose up -d --build
```

启动后访问 `http://<服务器IP>:<ADMIN_PORT>`（默认 `81`）。首次启动若未设置 `ADMIN_PASSWORD`，随机初始密码会写入 `data/db/initial-password.txt`。

### 常用环境变量

完整说明见 `.env.example`：

| 变量 | 默认值 | 说明 |
|---|---|---|
| `HTTP_PORT` / `HTTPS_PORT` / `ADMIN_PORT` | `80` / `443` / `81` | 网关 HTTP/HTTPS 与管理控制台端口 |
| `ADMIN_USER` / `ADMIN_PASSWORD` | `admin` / 随机 | 管理员账号密码 |
| `SITE_PORT_START` / `SITE_PORT_END` | `20000` / `20999` | 站点对外端口池 |
| `SYSTEM_CERT_DIR` | `/etc/ssl` | 宿主机证书目录，只读挂载到 `/data/system-certs` |
| `ENABLE_IPV6` | `auto` | IPv6 双栈开关 |
| `WITH_CPP_TOOLCHAIN` | `0` | 镜像内置 g++ / make / cmake |
| `EXTRA_DIRS` | 空 | 文件管理器额外可访问的目录（逗号分隔） |
| `LE_EMAIL` | 空 | Let's Encrypt 默认邮箱 |

ClawHub 的 API 地址、服务 ID、Token 与事件开关在控制台「消息通知」页面配置并保存在数据库，无需写入 `.env`。

### 数据目录

`./data` 挂载到容器 `/data`，包含 SQLite 数据库、站点文件、证书、日志、Nginx 配置、图标缓存与备份。升级前建议备份整个 `data/` 目录。

### 服务器更新

```bash
cd OneNginx
bash scripts/update.sh          # 拉取当前分支最新代码并重新构建启动
# 或指定分支
bash scripts/update.sh main
```

`scripts/update.sh` 会执行 `git pull --ff-only`、`docker compose up -d --build` 并等待控制台就绪。仅更新代码也可手动执行：

```bash
git pull --ff-only
docker compose up -d --build
```

## 本地开发

- 后端：Go 1.23+（`go build ./...`、`go test ./...`）
- 前端：Node.js 22+（`cd frontend && npm ci && npm run build`，开发模式 `npm run dev` 代理到 `127.0.0.1:8081`）
- 本地运行后端示例：

```bash
cd backend
go build -o ../.tools/onenginx.exe ./cmd/onenginx
# 按本机环境设置 DATA_DIR、HTTP_PORT、HTTPS_PORT、ADMIN_PORT、NGINX_BIN 等环境变量后运行
```

## 测试

- 集成回归测试（57 项）：`python3 scripts/test_integration.py`，通过 `BASE_URL`、`ADMIN_USER`、`ADMIN_PASSWORD` 等环境变量指定目标平台。
- Docker 回归：`bash scripts/test-docker.sh`，会构建启动容器、执行集成测试、验证重启恢复。
- 当前测试覆盖：鉴权、静态/动态站点、打包上传、图标抓取与手动刷新、访问统计、Nginx 校验回滚、反代/重定向/HTTPS、证书、文件管理、启停恢复、备份、总览监控、站点配置预览、健康检查、ClawHub 状态接口等。

## 业务项目一键部署（deploy.py）

`deploy.py` 可复制到任意业务项目根目录使用，仅依赖 Python 标准库。平台地址与凭据通过环境变量传入，避免写入仓库：

```bash
# 在业务项目根目录
ONENGINX_URL=http://192.168.1.10:81 ONENGINX_TOKEN=管理员密码 python deploy.py --dry-run
ONENGINX_URL=http://192.168.1.10:81 ONENGINX_TOKEN=管理员密码 python deploy.py --yes
```

支持项目根目录 `deploy.json` 清单（`name` / `runtime` / `start_command` / `build_command` / `port` / `env` / `ignore` / `keep`），完整规范见 [DEPLOY_MANIFEST_GUIDE.md](DEPLOY_MANIFEST_GUIDE.md)。

## 目录结构

```text
backend/                 Go 控制面（API、Nginx 生成、进程守护、监控、证书、ClawHub）
frontend/                Vue 3 + Vite 控制台
scripts/                 test_integration.py、test-docker.sh、update.sh
Dockerfile               多阶段构建：Go 后端 + 前端静态产物 + Alpine 运行时
docker-compose.yml       host 网络、数据卷、证书只读挂载、日志轮转、健康检查
deploy.py                业务项目一键部署客户端
CLAWHUB_GUIDE.md         ClawHub 接入与远程命令说明
DEPLOY_MANIFEST_GUIDE.md deploy.json 部署清单编写指南
```

## 注意事项

- 容器使用 `network_mode: host`，`HTTP_PORT` / `HTTPS_PORT` / 管理员端口与站点端口直接监听宿主机，需避免与宿主机已有服务冲突。
- **站点进程环境变量隔离**：平台不会向站点进程传递自身的 `DATA_DIR`、`ADMIN_PASSWORD` 等私有变量，避免业务应用误用平台数据目录。站点进程会收到 `HOST`、`PORT`、`SITE_ID`、`SITE_DIR`、`ONENGINX_DATA_DIR`、`ONENGINX_SITE_ID`、`ONENGINX_SITE_DIR`；如应用需要自定义数据目录，可在站点环境变量中显式设置 `DATA_DIR`（相对路径基于站点工作目录）。
- 图标自动刷新、ClawHub 推送、告警等后台任务在控制面进程内运行；修改配置后无需重启容器。
- 若使用 ClawHub 远程命令，请妥善保管 Token；不需要远程控制时可在「消息通知」中关闭「启用远程命令」。
