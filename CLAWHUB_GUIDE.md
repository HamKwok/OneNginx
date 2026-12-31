# ClawHub 消息集成指南

OneNginx 可以把运行事件推送到 ClawHub 的「服务账号」会话，并从会话里接收命令、回复执行结果。
所有配置都在控制台「消息通知」页面完成，配置保存在本地 SQLite，无需修改环境变量。

## 1. 在 ClawHub 创建服务账号

1. 使用管理员进入 ClawHub「管理 → 服务」，新建一个服务（例如 ID 为 `onenginx`）。
2. 复制该服务的 **Bearer Token**，并记录平台部署域名（例如 `https://clawhub.example.com`）。
3. 在任意聊天右上角「会话设置 → 消息转发规则」中，配置规则把收到的消息转发到该服务会话 `service:onenginx`。建议开启 **显式附带引用内容**，引用消息的全文与结构化字段会通过 `quote` 字段带给 OneNginx。
4. 如希望把 OneNginx 推送投递到微信 ClawBot 或群聊，在服务会话中配置转发规则即可。

## 2. 在 OneNginx 中配置

进入控制台「消息通知」页：

| 配置项 | 说明 |
|---|---|
| API 地址 | ClawHub 平台域名，如 `https://clawhub.example.com` |
| 服务 ID | 第 1 步创建的服务 ID，如 `onenginx` |
| Bearer Token | 第 1 步生成的服务 Token |
| 启用事件推送 | 主动推送站点、部署、证书、资源告警、Nginx 异常等事件 |
| 启用远程命令 | 通过长轮询（`wait=15`）接收平台转发的消息并执行命令 |
| 推送事件类型 | 可分别开关站点 / 部署 / 证书 / 资源告警 / Nginx / 备份推送 |

保存后立即生效：

- 首次启用命令通道时会先排空历史消息并把游标定位到最新，老消息不会被执行；之后每条新消息都会回复并引用原消息。
- 修改 API 地址或服务 ID 会自动重置游标；也可以点击「重置命令游标」手动重置。
- 事件推送带有冷却时间（相同事件标题在冷却期内不重复发送），避免刷屏。

## 3. 支持的远程命令

命令不区分大小写，可带 `/` 或不带 `/` 的中文别名；回复会自动引用你的命令消息。站点名支持名称、ID、目录名模糊匹配，带空格的名称可直接输入。

| 命令 | 别名 | 参数 | 说明 |
|---|---|---|---|
| `/help` | `/帮助` | — | 查看全部命令 |
| `/status` | `/状态` `/overview` `/概览` | — | 主机 CPU / 内存 / 磁盘 / 网络、Nginx、站点与证书概况 |
| `/sites` | `/站点` | — | 列出全部站点与状态、资源占用、访问量 |
| `/site` | `/详情` | `<站点名或ID>` | 单个站点详情：进程 CPU/内存/线程/运行时长/重启次数、磁盘、访问、健康、关联代理 |
| `/start` | `/启动` | `<站点名>` | 启动站点 |
| `/stop` | `/停止` | `<站点名>` | 停止站点 |
| `/restart` | `/重启` | `<站点名>` | 重启站点（重建 Nginx 配置并重启进程） |
| `/logs` | `/日志` | `<站点名> [app\|build\|access\|error] [行数]` | 查看日志尾部，默认 20 行、最多 60 行 |
| `/health` | `/巡检` | — | 立即对全部启用站点执行 HTTP 健康探测 |
| `/certs` | `/证书` | — | 查看证书库与剩余有效期 |
| `/reload` | `/重载` | — | 校验并热重载 Nginx 配置 |
| `/backup` | `/备份` | — | 立即备份数据库与 Nginx 配置 |
| `/backups` | `/备份列表` | — | 查看最近配置备份 |
| `/icons` | `/图标` `/刷新图标` | `[all\|站点名]` | 刷新全部或指定站点的网站图标 |
| `/push` | `/alerts` `/推送` | `on\|off` | 开关主动事件推送 |
| `/ping` | — | — | 连通性测试，返回 pong |

示例：

```text
/status
/site 我的博客
/logs my-app app 30
/restart my-app
/icons all
/push on
```

## 4. 推送事件

| 事件类型 | 触发时机 |
|---|---|
| `site` | 站点创建、启停、远程操作、进程异常退出自动重启、健康检查连续失败 |
| `deploy` | `deploy.py` 一键部署完成或失败 |
| `cert` | 证书 14 天内到期 / 已过期（每天最多提醒一次）、Let's Encrypt 签发成功 |
| `resource` | CPU / 内存 / 磁盘连续 60 秒高于 90%（10 分钟冷却） |
| `nginx` | Nginx 配置校验或热重载失败 |
| `backup` | 配置备份完成（默认关闭） |

## 5. 接口与实现说明

- 客户端实现位于 `backend/internal/clawhub/`：
  - `POST /api/v1/services/{服务ID}/messages` 发送消息，回答时携带 `quote_msg_id`。
  - `GET /api/v1/services/{服务ID}/messages?since=&limit=50&wait=15&include_in=0` 长轮询接收消息。
  - 长消息会按 1800 字符自动分片发送，第一片引用原消息。
- 命令解析与执行位于 `backend/internal/api/clawhub.go`，直接复用平台内部能力（启动/停止、Nginx 同步、备份、健康探测、图标刷新、监控统计）。
- 状态查询接口：`GET /api/clawhub/status`（含最近 80 条收发/推送日志、命令清单）、`PUT /api/clawhub/config`、`POST /api/clawhub/test`、`POST /api/clawhub/reset-cursor`、`POST /api/clawhub/clear-logs`。
- 安全提示：命令具有站点启停与重载权限，请妥善保管 Bearer Token；不在需要远程控制的场景可关闭「启用远程命令」。
