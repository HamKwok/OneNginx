#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""OneNginx 一键上传/更新服务。放到任意项目根目录运行，仅依赖 Python 标准库。"""
import argparse
import hashlib
import http.client
import io
import json
import os
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import zipfile

# ===================== 只需修改这里一次 =====================
# 推荐通过环境变量提供（不要把真实地址和 Token 提交到代码仓库）：
#   ONENGINX_URL=http://192.168.1.10:81  ONENGINX_TOKEN=管理员密码或API Token  python deploy.py --dry-run
PLATFORM_URL = os.environ.get("ONENGINX_URL", "http://127.0.0.1:81")
TOKEN = os.environ.get("ONENGINX_TOKEN", "")
SERVICE_NAME = ""           # 留空则使用当前目录名（服务端按此文件夹名匹配服务）
START_COMMAND = ""          # 留空则沿用平台已有配置；首次部署留空将注册为“待配置”
# 获取 TOKEN：登录后台后浏览器控制台执行
#   fetch('/api/login',{method:'POST',headers:{'Content-Type':'application/json'},
#     body:JSON.stringify({username:'admin',password:'你的密码'})}).then(r=>r.json()).then(x=>console.log(x.token))
# 或直接把管理员密码填到 TOKEN（本脚本会自动用密码换 token）
# ===========================================================

IGNORE_FILE = ".deployignore"
MANIFEST_FILE = "deploy.json"
DEP_MANIFESTS = {
    "package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock",
    "requirements.txt", "pyproject.toml", "poetry.lock", "pipfile", "pipfile.lock",
}
FORCE_DIRS = {
    ".git", "node_modules", ".venv", "venv", "__pycache__",
    ".pytest_cache", ".mypy_cache", ".idea", ".vscode", ".workbuddy",
}
FORCE_FILES = {"deploy.py", ".deployignore", ".deploykeep", ".env", ".ds_store"}
FORCE_SUFFIXES = (".pyc", ".pyo", ".pem", ".key", ".p12", ".pfx")


def token_value():
    """TOKEN 既可以是 API token，也可以直接是管理员密码（自动换取 token）。"""
    base = PLATFORM_URL.strip().rstrip("/")
    token = TOKEN.strip()
    if not base:
        sys.exit("未配置平台地址：请设置环境变量 ONENGINX_URL 或编辑脚本顶部 PLATFORM_URL")
    if not token:
        sys.exit("未配置访问凭据：请设置环境变量 ONENGINX_TOKEN（管理员密码或 API Token）")
    if len(token) == 62 and token.count(".") == 2:
        return token
    body = json.dumps({"username": "admin", "password": token}).encode()
    req = urllib.request.Request(
        base + "/api/login", data=body,
        headers={"Content-Type": "application/json"}, method="POST")
    with urllib.request.urlopen(req, timeout=15) as r:
        return json.load(r)["token"]


def api(method, path, data=None, headers=None, token="", timeout=20):
    hdr = dict(headers or {})
    if token:
        hdr["Authorization"] = "Bearer " + token
    if isinstance(data, (dict, list)):
        data = json.dumps(data).encode()
        hdr["Content-Type"] = "application/json"
    req = urllib.request.Request(PLATFORM_URL.rstrip("/") + path,
                                 data=data, headers=hdr, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, json.loads(r.read().decode("utf-8") or "{}")
    except urllib.error.HTTPError as e:
        detail = e.read().decode("utf-8", errors="replace")
        try:
            detail = json.loads(detail).get("error", detail)
        except Exception:
            pass
        raise RuntimeError(f"HTTP {e.code}: {detail}")


def load_manifest(root):
    """读取项目根 deploy.json 部署清单，允许 # 与 // 注释行。"""
    path = os.path.join(root, MANIFEST_FILE)
    if not os.path.isfile(path):
        return {}
    with open(path, "r", encoding="utf-8", errors="replace") as f:
        lines = [ln for ln in f if not ln.strip().startswith(("#", "//"))]
    try:
        data = json.loads("".join(lines))
        return data if isinstance(data, dict) else {}
    except Exception as exc:
        sys.exit("部署清单 deploy.json 解析失败: " + str(exc))


def parse_rules(lines):
    rules = []
    for raw in lines:
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        negate = line.startswith("!")
        if negate:
            line = line[1:].strip()
        dir_only = line.endswith("/")
        line = line.rstrip("/")
        if not line:
            continue
        anchored = line.startswith("/")
        line = line.lstrip("/")
        pat = glob_to_regex(line, anchored, dir_only)
        rules.append((negate, pat, dir_only))
    return rules


def parse_ignore(path, extra_lines=None):
    lines = []
    if os.path.isfile(path):
        with open(path, "r", encoding="utf-8", errors="replace") as f:
            lines = f.readlines()
    if extra_lines:
        lines = list(lines) + list(extra_lines)
    return parse_rules(lines)


def glob_to_regex(pat, anchored, dir_only):
    i, n, out = 0, len(pat), []
    while i < n:
        c = pat[i]
        if pat[i:i + 3] == "**/":
            out.append("(?:.*/)?")
            i += 3
        elif pat[i:i + 2] == "**":
            out.append(".*")
            i += 2
        elif c == "*":
            out.append("[^/]*")
            i += 1
        elif c == "?":
            out.append("[^/]")
            i += 1
        else:
            out.append(re.escape(c))
            i += 1
        body = "".join(out)
    prefix = "^" if anchored else "(?:^|.*/)"
    suffix = "(?:/.*)?$" if dir_only else "$"
    return re.compile(prefix + body + suffix)


def is_force_ignored(rel, is_dir):
    parts = rel.split("/")
    name = parts[-1].lower()
    if any(p.lower() in FORCE_DIRS for p in parts):
        return True
    if is_dir:
        return False
    if name in FORCE_FILES or name.endswith(FORCE_SUFFIXES):
        return True
    return False


def is_ignored(rel, is_dir, rules):
    if is_force_ignored(rel, is_dir):
        return True
    ignored = False
    for negate, pat, dir_only in rules:
        if dir_only and not is_dir:
            continue
        if pat.search(rel):
            ignored = not negate
    return ignored


def collect_files(root, rules):
    files = {}
    for dirpath, dirnames, filenames in os.walk(root):
        rel_dir = os.path.relpath(dirpath, root).replace("\\", "/")
        if rel_dir == ".":
            rel_dir = ""
        kept_dirs = []
        for d in sorted(dirnames):
            rel = (rel_dir + "/" + d) if rel_dir else d
            if is_ignored(rel, True, rules):
                continue
            kept_dirs.append(d)
        dirnames[:] = kept_dirs
        for fn in sorted(filenames):
            rel = (rel_dir + "/" + fn) if rel_dir else fn
            if is_ignored(rel, False, rules):
                continue
            full = os.path.join(dirpath, fn)
            try:
                with open(full, "rb") as f:
                    files[rel] = f.read()
            except OSError:
                pass
    return files


def hash_entries(entries):
    h = hashlib.sha256()
    for rel in sorted(entries):
        h.update(rel.encode("utf-8"))
        h.update(b"\0")
        h.update(hashlib.sha256(entries[rel]).hexdigest().encode("ascii"))
        h.update(b"\n")
    return h.hexdigest()


def compute_hashes(files):
    deps = {k: v for k, v in files.items()
            if os.path.basename(k).lower() in DEP_MANIFESTS}
    return hash_entries(deps), hash_entries(files)


def detect_runtime(files):
    names = {os.path.basename(k).lower() for k in files}
    if "package.json" in names:
        return "nodejs"
    if names & {"requirements.txt", "pyproject.toml", "pipfile"}:
        return "python"
    return ""


def make_zip(files):
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w", zipfile.ZIP_DEFLATED) as z:
        for rel in sorted(files):
            z.writestr(rel, files[rel])
    return buf.getvalue()


def multipart(fields, zip_bytes, filename="project.zip"):
    boundary = "----OneNginxDeploy" + hashlib.sha256(zip_bytes).hexdigest()[:16]
    body = io.BytesIO()
    for k, v in fields.items():
        body.write(f"--{boundary}\r\nContent-Disposition: form-data; name=\"{k}\"\r\n\r\n{v}\r\n".encode())
    body.write((f"--{boundary}\r\nContent-Disposition: form-data; name=\"file\"; "
                f"filename=\"{filename}\"\r\nContent-Type: application/zip\r\n\r\n").encode())
    body.write(zip_bytes)
    body.write(f"\r\n--{boundary}--\r\n".encode())
    return body.getvalue(), f"multipart/form-data; boundary={boundary}"


def fmt_size(n):
    if n < 1024:
        return f"{n} B"
    if n < 1024 * 1024:
        return f"{n / 1024:.1f} KB"
    return f"{n / 1024 / 1024:.2f} MB"


def upload_with_progress(path, body, content_type, token, started):
    """分块写入 socket，实时显示上传进度，避免长时间静默导致误判超时。"""
    parsed = urllib.parse.urlparse(PLATFORM_URL)
    scheme = parsed.scheme.lower()
    host = parsed.hostname
    port = parsed.port or (443 if scheme == "https" else 80)
    base = parsed.path.rstrip("/")
    conn_cls = http.client.HTTPSConnection if scheme == "https" else http.client.HTTPConnection
    conn = conn_cls(host, port, timeout=60)
    total = len(body)
    last_print = 0.0
    try:
        conn.putrequest("POST", base + path)
        conn.putheader("Content-Type", content_type)
        conn.putheader("Content-Length", str(total))
        conn.putheader("Authorization", "Bearer " + token)
        conn.endheaders()
        sent = 0
        chunk = 64 * 1024
        while sent < total:
            conn.send(body[sent:sent + chunk])
            sent = min(sent + chunk, total)
            now = time.monotonic()
            if now - last_print >= 0.25 or sent == total:
                elapsed = max(time.monotonic() - started, 0.01)
                speed = sent / elapsed
                pct = sent * 100 / total
                line = f"\r上传进度: {fmt_size(sent)} / {fmt_size(total)} ({pct:5.1f}%) | {fmt_size(speed)}/s | {elapsed:.1f}s"
                if sys.stderr.isatty():
                    sys.stderr.write(line)
                    sys.stderr.flush()
                elif sent == total or now - last_print >= 2:
                    print(line.strip())
                last_print = now
        if sys.stderr.isatty():
            sys.stderr.write("\n")
            sys.stderr.flush()
        resp = conn.getresponse()
        raw = resp.read().decode("utf-8", errors="replace")
        try:
            payload = json.loads(raw or "{}")
        except Exception:
            payload = {"raw": raw}
        if resp.status >= 400:
            raise RuntimeError(f"HTTP {resp.status}: {payload.get('error', raw[:300])}")
        return resp.status, payload
    finally:
        conn.close()


def wait_task(task_id, timeout, started, token):
    """轮询服务端异步部署状态并输出阶段进度。"""
    deadline = time.monotonic() + timeout
    last_stage = ""
    last_log = ""
    while time.monotonic() < deadline:
        _, task = api("GET", "/api/deploy/status?task=" + urllib.parse.quote(task_id),
                      token=token, timeout=15)
        stage = task.get("stage", "")
        elapsed = time.monotonic() - started
        if stage != last_stage:
            print(f"  [{elapsed:5.1f}s] {stage}")
            last_stage = stage
        log = (task.get("log") or "").strip()
        if log and log != last_log and stage == "安装依赖":
            for line in log.splitlines()[-3:]:
                print(f"    | {line[:140]}")
            last_log = log
        status = task.get("status")
        if status == "done":
            return task.get("result") or {}
        if status == "error":
            raise RuntimeError("服务端部署失败: " + str(task.get("error", "未知错误")))
        time.sleep(1.5)
    raise RuntimeError(f"等待部署结果超时（{timeout}s），请到控制台查看服务日志")


def main():
    ap = argparse.ArgumentParser(description="OneNginx 一键上传/更新服务")
    ap.add_argument("--dry-run", action="store_true", help="仅显示将做什么，不上传")
    ap.add_argument("--yes", "-y", action="store_true", help="跳过上传前确认")
    ap.add_argument("--no-restart", action="store_true", help="同步文件但不启动服务")
    ap.add_argument("--force", action="store_true", help="忽略 hash 比对，强制重装依赖并部署")
    ap.add_argument("--name", default="", help="覆盖服务目录名（默认当前文件夹名）")
    ap.add_argument("--start-command", default=None, help="覆盖启动命令")
    ap.add_argument("--runtime", default="", help="覆盖运行时（python/nodejs）")
    ap.add_argument("--port", type=int, default=0, help="覆盖站点对外端口")
    ap.add_argument("--timeout", type=int, default=900, help="等待服务端部署完成的最长秒数（默认 900）")
    args = ap.parse_args()

    root = os.getcwd()
    manifest = load_manifest(root)
    name = args.name or SERVICE_NAME or str(manifest.get("name") or "").strip() or os.path.basename(root)
    if args.start_command is not None:
        start_cmd = args.start_command
    elif START_COMMAND:
        start_cmd = START_COMMAND
    else:
        start_cmd = str(manifest.get("start_command") or "")
    build_cmd = str(manifest.get("build_command") or "")
    env = manifest.get("env") if isinstance(manifest.get("env"), dict) else {}
    port = args.port or int(manifest.get("port") or 0)
    keep_lines = manifest.get("keep") if isinstance(manifest.get("keep"), list) else []
    ignore_lines = manifest.get("ignore") if isinstance(manifest.get("ignore"), list) else []
    if not re.match(r"^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$", name) or ".." in name:
        sys.exit("服务名非法：" + name)

    rules = parse_ignore(os.path.join(root, IGNORE_FILE), ignore_lines)
    files = collect_files(root, rules)
    dep_hash, tree_hash = compute_hashes(files)
    runtime = args.runtime or str(manifest.get("runtime") or "").strip() or detect_runtime(files)
    if runtime.lower() == "auto":
        runtime = detect_runtime(files)
    local_hash = hashlib.sha256((dep_hash + ":" + tree_hash).encode()).hexdigest()
    zip_bytes = make_zip(files) if not args.dry_run else b""

    token = token_value()
    _, remote = api("GET", "/api/deploy/hash?name=" + urllib.parse.quote(name), token=token)
    action = "新建" if not remote.get("exists") else "更新"
    deps_changed = not remote.get("exists") or remote.get("dep_hash") != dep_hash or args.force
    same = remote.get("exists") and remote.get("dep_hash") == dep_hash and remote.get("tree_hash") == tree_hash
    cmd_changed = bool(start_cmd) and start_cmd != remote.get("start_command", "")
    total_size = sum(len(v) for v in files.values())
    if remote.get("exists"):
        cmd_display = start_cmd or ("沿用平台配置: " + (remote.get("start_command") or "未设置"))
    else:
        cmd_display = start_cmd or "未设置（注册为待配置）"

    print("========== OneNginx 部署计划 ==========")
    print(f"  平台地址  : {PLATFORM_URL}")
    print(f"  服务目录  : {name}   (服务端按此文件夹名匹配)")
    if remote.get("exists") and remote.get("site_name") and remote.get("site_name") != name:
        print(f"  站点显示名: {remote['site_name']}  (ID: {remote.get('site_id')})")
    print(f"  操作类型  : {action}" + ("  [强制]" if args.force else ""))
    print(f"  运行时    : {runtime or '自动检测（无依赖清单）'}")
    print(f"  文件数量  : {len(files)} 个 | 原始大小 {fmt_size(total_size)} | 压缩包 {fmt_size(len(zip_bytes)) if zip_bytes else '-'}")
    print(f"  依赖 hash : {dep_hash[:16]}  {'→ 需重装依赖' if deps_changed else '→ 保持现有依赖'}")
    print(f"  文件树 hash: {tree_hash[:16]}")
    print(f"  启动命令  : {cmd_display}")
    if build_cmd:
        print(f"  构建命令  : {build_cmd}")
    if env:
        print(f"  环境变量  : {', '.join(env.keys())}")
    if port:
        print(f"  对外端口  : {port}")
    print(f"  重启服务  : {'否（--no-restart）' if args.no_restart else '是'}")
    print("  数据保护  : 自动保留 data/uploads/storage/*.db 等运行数据并归档旧版本备份")
    if manifest:
        print(f"  部署清单  : {MANIFEST_FILE}（忽略 {len(ignore_lines)} 条 / 保留 {len(keep_lines)} 条）")
    print("=======================================")

    if args.dry_run:
        print("[dry-run] 未上传，未修改服务器")
        return
    if same and not args.force and not cmd_changed:
        print("无变化，跳过上传（如需强制部署请加 --force）")
        return
    if not args.yes:
        if not sys.stdin.isatty():
            sys.exit("非交互环境请加 --yes 确认上传")
        try:
            answer = input("确认上传并部署？[y/N]: ").strip().lower()
        except (EOFError, KeyboardInterrupt):
            sys.exit("\n已取消")
        if answer not in ("y", "yes"):
            print("已取消")
            return

    fields = {
        "name": name, "runtime": runtime, "dep_hash": dep_hash, "tree_hash": tree_hash,
        "start_command": start_cmd, "build_command": build_cmd,
        "env": json.dumps(env, ensure_ascii=False), "port": str(port),
        "manifest": json.dumps(manifest, ensure_ascii=False),
        "async": "1",
        "force": "1" if args.force else "0",
        "no_restart": "1" if args.no_restart else "0",
    }
    body, ct = multipart(fields, zip_bytes)
    started = time.monotonic()
    print("正在上传...")
    code, res = upload_with_progress("/api/deploy", body, ct, token, started)
    if res.get("task_id"):
        res = wait_task(res["task_id"], args.timeout, started, token)
    else:
        print("  [兼容模式] 服务端同步执行部署，请稍候...")

    print("\n部署结果:")
    print(f"  操作: {res.get('action')} | 服务 ID: {res.get('site_id')} | 状态: {res.get('status')}")
    print(f"  停止旧进程: {'是' if res.get('stopped_old') else '否'}")
    print(f"  同步文件: {res.get('files')} 个")
    print(f"  重装依赖: {'是' if res.get('deps_installed') else '否'}"
          + (f" ({res.get('deps_detail')})" if res.get("deps_detail") else ""))
    print(f"  启动服务: {'成功' if res.get('started') else '未启动'}")
    if res.get("backup_stamp"):
        print(f"  旧版备份: {res['backup_stamp']}（可通过 /api/deploy/restore 恢复）")
    print(f"  本地 hash: {local_hash[:12]} | 服务端 hash: {res.get('hash', '')[:12]}")


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        sys.exit("部署失败: " + str(exc))
