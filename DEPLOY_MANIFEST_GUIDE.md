# 部署清单 `deploy.json` 编写指南（给 AI Agent）

本文件供 AI Agent 阅读，用于**为任意项目生成部署清单 `deploy.json`**，配合 OneNginx 根目录的 `deploy.py` 一键部署/更新服务。

> 给 Agent 的推荐提示词：
> `请阅读当前仓库中的 DEPLOY_MANIFEST_GUIDE.md 和 deploy.py 的解析规则，扫描当前项目，生成 deploy.json（含 ignore / keep / start_command 等），并用 python deploy.py --dry-run 验证文件清单。`

---

## 1. 部署清单是什么

项目根目录的 `deploy.json` 统一管理一次部署所需的全部配置：

| 区域 | 字段 | 作用 |
|---|---|---|
| 上传过滤 | `ignore` | 相当于原来的 `.deployignore`，决定哪些文件**不上传** |
| 数据保护 | `keep` | 相当于原来的 `.deploykeep`，决定服务端更新时**保留哪些旧数据** |
| 自动配置 | `start_command` / `build_command` / `runtime` / `port` / `env` | 上传后服务端自动写入站点配置并启动，无需在控制台手填 |

兼容旧文件：`.deployignore` 与 `.deploykeep` 仍然生效，与清单中的 `ignore` / `keep` **取并集**；命令行参数（如 `--start-command`、`--name`、`--port`）优先级高于清单。

## 2. 完整示例

```jsonc
{
  // 服务目录名，默认取当前文件夹名；服务端按此文件夹名匹配已有服务
  "name": "moya",
  "runtime": "nodejs",                 // nodejs | python | auto（不填则按清单文件推断）
  "start_command": "npm start",        // 上传后自动保存并启动
  "build_command": "npm run build",    // 可选：依赖安装后执行构建，失败则回滚
  "port": 20000,                       // 可选：指定对外端口（20000-20999，需空闲）
  "env": { "NODE_ENV": "production" }, // 可选：注入环境变量（勿写明文密钥）

  // 上传时排除（gitignore 常用语法）
  "ignore": [
    "*.log",
    "data/",
    "uploads/",
    "public/assets/uploads/",
    "dist/",
    ".env.*"
  ],

  // 服务端更新时保留的旧数据（合并补齐，新版本文件优先）
  "keep": [
    "data/",
    "public/assets/uploads/",
    "custom/state.json",
    "*.db"
  ]
}
```

JSON 允许 `#` 与 `//` 开头的注释行（解析前会剔除）；字段均可省略。

## 3. `ignore` 语法（用于上传）

| 写法 | 含义 | 示例 |
|---|---|---|
| `*.log` | 任意层级匹配文件名 | `*.log` 匹配 `logs/app.log` |
| `logs/` | 仅匹配目录，整棵目录树跳过 | `dist/`、`data/` |
| `/build` | 锚定到项目根目录 | `/tmp` |
| `**/cache` | 任意层级下的 `cache` | `**/__snapshots__` |
| `?` | 匹配单个非 `/` 字符 | `app?.py` |
| `!pattern` | 取反重新包含，后写规则优先 | `!src/assets/keep.txt` |

**不支持**：`[abc]` 字符组、`\` 转义、行尾空格语义。

**强制忽略（不可被 `!` 覆盖）**：目录 `.git`、`node_modules`、`.venv`、`venv`、`__pycache__`、`.pytest_cache`、`.mypy_cache`、`.idea`、`.vscode`、`.workbuddy`；文件 `deploy.py`、`.deployignore`、`.deploykeep`、`.env`、`.DS_Store`；后缀 `.pyc`、`.pyo`、`.pem`、`.key`、`.p12`、`.pfx`。`deploy.json` 本身会随包上传，不会被忽略。

> 平台地址与访问凭据通过环境变量 `ONENGINX_URL`、`ONENGINX_TOKEN` 传入，例如：
> `ONENGINX_URL=http://192.168.1.10:81 ONENGINX_TOKEN=管理员密码 python deploy.py --dry-run`。
> 不要把真实 Token 写入 `deploy.json` 或提交到代码仓库。

## 4. `keep` 规则（服务端保留数据）

更新时服务端先把旧目录整体备份，再按「**补齐缺失、新版本文件优先**」把旧数据合并进新版本，因此：

- `ignore` 与 `keep` 通常**配套**：`ignore` 里排除的本地运行数据目录，应写进 `keep`，避免更新时被新包覆盖或清空。
- 服务端默认已保留（无需重复写）：目录 `data`、`uploads`、`storage`、`db`、`database`、`media`、`files`、`.data`、`runtime`、`backups`、`logs`、`persistent`、`content`（任意层级）；文件 `*.db`、`*.db-wal`、`*.db-shm`、`*.db-journal`、`*.sqlite*`。
- `keep` 支持目录（`data/`、`public/assets/uploads/`）、具体文件（`config/state.json`）与后缀（`*.jsonl`）。
- 平台级追加：`DEPLOY_KEEP_PATHS`（逗号分隔）。

每次成功更新前，旧版本（含数据）自动归档到 `data/backups/deploy/<服务名>/<时间戳>/`，每服务保留最近 3 份。可用 `GET /api/deploy/backups?name=<服务名>` 查看，`POST /api/deploy/restore` 传 `{"name":"...","stamp":"..."}` 恢复。

## 5. 自动配置字段

| 字段 | 说明 |
|---|---|
| `name` | 服务目录名，默认当前文件夹名；服务端按 `sites/<name>` 文件夹匹配，控制台改名不影响部署 |
| `runtime` | `python` / `nodejs` / `auto`；不填则按 `package.json`、`requirements.txt`、`pyproject.toml` 推断 |
| `start_command` | 启动命令；上传后自动保存并启动服务。留空时若平台已有命令则沿用，首次部署则注册为「待配置」 |
| `build_command` | 依赖安装后执行的构建命令（如 `npm run build`）；失败不启动并回滚 |
| `port` | 指定站点对外端口（默认 `SITE_PORT_START-END`，通常 20000-20999），需空闲；不填自动分配 |
| `env` | 键值对环境变量，注入服务进程；更新时与平台已有变量合并（同名覆盖） |

**安全**：不要把明文密码、私钥写进 `deploy.json`（该文件随源码上传并可能进 Git）。敏感配置在平台「设置 → 环境变量」或宿主机环境变量中注入。

## 6. 依赖清单：绝对不要忽略

`deploy.py` 用以下文件名计算 `dep_hash` 并决定是否需要重装依赖，服务端据此执行 `npm ci/install` 或 `venv + pip install`：

- Node：`package.json`、`package-lock.json`、`pnpm-lock.yaml`、`yarn.lock`
- Python：`requirements.txt`、`pyproject.toml`、`poetry.lock`、`pipfile`、`pipfile.lock`

忽略这些文件会导致依赖不安装、运行时识别失败、启动报错。

## 7. Agent 生成部署清单的工作流程

1. **扫描项目结构与源码**：识别运行时、依赖清单、启动入口（如 `server.js`、`app.py`、`main.py`、`package.json` 的 `scripts.start`）、构建脚本。
2. **识别运行写入路径**：搜索 `writeFile`、`open(...,'w')`、`sqlite`、`DatabaseSync`、`upload`、`mkdirSync` 等，找出项目目录内实际写入的数据/上传目录与数据库文件。
3. **生成 `ignore`**：排除日志、缓存、构建产物、本地数据目录、`.env.*`、IDE 文件；**不要**排除源码、依赖清单、静态资产。
4. **生成 `keep`**：把第 2 步找到的数据路径写进 `keep`（与 `ignore` 对应）；若已在默认保留名单中也可省略，但显式写出更利于审阅。
5. **填写自动配置**：`start_command`、`build_command`、`runtime`、`port`、`env`（仅非敏感项）。
6. **验证**：运行 `python deploy.py --dry-run`，核对文件数量、大小、启动命令、保留清单是否符合预期；必要时用 `collect_files` 打印完整上传文件列表。
7. **输出交付说明**：识别出的运行时、启动/构建命令、数据保留路径、dry-run 结果与关键文件确认。

## 8. 按项目类型的模板

### Node.js（Express / NestJS / 含本地数据库或上传）

```jsonc
{
  "runtime": "nodejs",
  "start_command": "npm start",
  "build_command": "npm run build",
  "ignore": ["*.log", "data/", "public/assets/uploads/", "dist/", ".env.*"],
  "keep": ["data/", "public/assets/uploads/"]
}
```
服务已构建好、无需服务端构建时删除 `build_command`。

### Python（FastAPI / Flask / Django）

```jsonc
{
  "runtime": "python",
  "start_command": "uvicorn app:app --host 0.0.0.0 --port ${PORT}",
  "ignore": ["*.log", "data/", "uploads/", "*.sqlite3", "media/", ".env.*"],
  "keep": ["data/", "uploads/", "media/", "*.sqlite3"]
}
```
若需保留 Django 自带 SQLite 初始库，不要忽略 `*.sqlite3`。

### 前端源码（服务端构建后由静态站点托管）

```jsonc
{
  "runtime": "nodejs",
  "build_command": "npm run build",
  "ignore": ["node_modules/", "dist/", "*.log", ".env.local"],
  "keep": []
}
```

### 纯静态站点

```jsonc
{
  "ignore": ["*.log", ".DS_Store", "Thumbs.db", "_drafts/"],
  "keep": []
}
```

## 9. 常见错误与排查

| 现象 | 原因 | 处理 |
|---|---|---|
| 更新后数据丢失 | 数据目录未 `ignore` 导致被覆盖，或不在 `keep` 中 | 将数据目录同时写入 `ignore` 与 `keep`；从 `data/backups/deploy/<服务名>/` 恢复 |
| 依赖未安装 / 运行时为空 | 忽略了 `package.json` / `requirements.txt` | 移除对应 `ignore` 规则 |
| 启动报缺少配置 | 忽略了 `.env` | `.env` 强制忽略，敏感配置走平台环境变量 |
| 上传体积大 / 报超限 | 未忽略构建产物、数据、日志 | 单文件 > 100 MB、总量 > 500 MB、文件数 > 5000、压缩包 > 200 MB 会失败 |
| 规则不生效 | 被后面的 `!` 覆盖，或命中强制忽略 | 调整顺序；强制忽略不可覆盖 |
| `deploy.json` 解析失败 | JSON 语法错误（注释行须以 `#` 或 `//` 开头） | 用 `python -m json.tool` 校验（先移除注释） |

## 10. 交付格式

生成/修改 `deploy.json` 后，向用户简要说明：运行时与依赖清单、启动/构建命令、忽略与保留规则归纳、`--dry-run` 验证结果（文件数与大小）。不要修改 `deploy.py` 或平台代码。
