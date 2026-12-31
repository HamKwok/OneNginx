"""OneNginx 全功能集成测试（标准库实现，可复用于本机与 Docker 回归）。"""
import base64
import http.server
import io
import json
import os
import ssl
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
import zipfile

BASE = os.getenv("BASE_URL", "http://127.0.0.1:8081")
GW = os.getenv("GATEWAY_URL", "http://127.0.0.1:8080")
GW_HTTPS = os.getenv("GATEWAY_HTTPS", "https://127.0.0.1:8443")
HOST_IP = os.getenv("HOST_IP", "127.0.0.1")
USER = os.getenv("ADMIN_USER", "admin")
PASS = os.getenv("ADMIN_PASSWORD", "test123456")
TOKEN = ""
PASSED, FAILED = [], []


def check(name, cond, detail=""):
    if cond:
        PASSED.append(name)
        print(f"  [PASS] {name}")
    else:
        FAILED.append((name, detail))
        print(f"  [FAIL] {name} :: {detail}")


def request(method, url, body=None, headers=None, timeout=20):
    hdr = dict(headers or {})
    if TOKEN and url.startswith(BASE) and "Authorization" not in hdr:
        hdr["Authorization"] = "Bearer " + TOKEN
    if isinstance(body, (dict, list)):
        body = json.dumps(body).encode()
        hdr["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=body, headers=hdr, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, r.read(), dict(r.headers)
    except urllib.error.HTTPError as e:
        return e.code, e.read(), dict(e.headers)
    except Exception as e:
        return 0, str(e).encode(), {}


def api(method, path, body=None, headers=None):
    code, data, _ = request(method, BASE + "/api" + path, body, headers)
    try:
        parsed = json.loads(data.decode())
    except Exception:
        parsed = {"raw": data.decode(errors="replace")}
    return code, parsed


def multipart(fields, files):
    b = uuid.uuid4().hex
    body = b""
    items = fields.items() if isinstance(fields, dict) else fields
    for k, v in items:
        body += f'--{b}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'.encode()
    for item in files:
        key, filename, data = item
        body += (f'--{b}\r\nContent-Disposition: form-data; name="{key}"; '
                 f'filename="{filename}"\r\nContent-Type: application/octet-stream\r\n\r\n').encode()
        body += data + b"\r\n"
    body += f"--{b}--\r\n".encode()
    return body, {"Content-Type": f"multipart/form-data; boundary={b}"}


def make_zip(entries):
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as z:
        for name, content in entries.items():
            z.writestr(name, content)
    return buf.getvalue()


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def fetch(url, host=None):
    hdr = {"Host": host} if host else {}
    ctx = ssl._create_unverified_context() if url.startswith("https") else None
    handlers = [NoRedirect()]
    if ctx:
        handlers.append(urllib.request.HTTPSHandler(context=ctx))
    opener = urllib.request.build_opener(*handlers)
    req = urllib.request.Request(url, headers=hdr)
    try:
        with opener.open(req, timeout=12) as r:
            return r.status, r.read().decode(errors="replace"), r.headers
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode(errors="replace"), e.headers
    except Exception as e:
        return 0, str(e), {}


def wait_up(url, expect=200, tries=20, host=None):
    text = ""
    for _ in range(tries):
        code, text, _ = fetch(url, host)
        if code == expect:
            return True, text
        time.sleep(0.4)
    return False, text


def site_url(port):
    return f"http://{HOST_IP}:{port}"


def main():
    global TOKEN
    print("\n== OneNginx 集成测试 ==")
    print("控制台:", BASE, " 网关:", GW)

    # 1. 鉴权
    code, _, _ = request("GET", BASE + "/api/overview")
    check("受保护接口需鉴权", code == 401, str(code))
    code, _ = api("POST", "/login", {"username": USER, "password": "wrong-password"})
    check("错误密码被拒绝", code == 401, str(code))
    code, res = api("POST", "/login", {"username": USER, "password": PASS})
    TOKEN = res.get("token", "")
    check("管理员登录成功", code == 200 and bool(TOKEN), str(res))

    # 2. 资源检视
    code, sysinfo = api("GET", "/system/info")
    st = sysinfo.get("stats", {})
    check("资源检视含 CPU/内存/网络",
          code == 200 and st.get("cpu_cores", 0) > 0 and st.get("mem_total", 0) > 0
          and isinstance(st.get("net"), list) and bool(sysinfo.get("lan_ip")),
          str(sysinfo)[:300])

    # 3. 静态站点 zip 上传（单根目录自动剥离 + 自动分配端口）
    png1 = base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==")
    z = make_zip({
        "my-site/index.html": "<h1>Hello OneNginx Static</h1>",
        "my-site/assets/app.css": "body{color:green}",
        "my-site/favicon.ico": png1,
    })
    body, hdr = multipart({"name": "静态测试站"}, [("file", "site.zip", z)])
    code, res, _ = request("POST", BASE + "/api/upload/archive", body, hdr)
    data = json.loads(res.decode())
    site = data.get("site", {})
    sid = site.get("id", "")
    sport = site.get("port", 0)
    check("压缩包上传并分配端口", code == 200 and bool(sid) and sport >= 20000, str(data)[:300])
    check("站点不绑定域名", not site.get("domains"), str(site.get("domains")))
    check("站点返回可点击地址", site.get("url", "").endswith(":" + str(sport)), str(site.get("url")))
    ok, text = wait_up(site_url(sport) + "/", 200)
    check("静态站点通过 IP:端口访问", ok and "Hello OneNginx Static" in text, text[:200])
    if site.get("ipv6_url"):
        ok6, text6 = wait_up(f"http://[::1]:{sport}/", 200, tries=8)
        check("IPv6 访问站点", ok6 and "Hello OneNginx Static" in text6, text6[:160])
    code, text, _ = fetch(site_url(sport) + "/assets/app.css")
    check("静态资源可访问", code == 200 and "color:green" in text, text[:100])
    import time as _t
    for _ in range(10):
        ic, ib, ih = request("GET", BASE + "/api/icons/" + sid)
        if ic == 200:
            break
        _t.sleep(0.3)
    check("站点图标自动抓取并缓存", ic == 200 and len(ib) >= 32 and "image/" in ih.get("Content-Type", ""),
          f"{ic} {ih.get('Content-Type')} {len(ib)}")
    check("站点返回 icon_url", bool(site.get("icon_url")), str(site.get("icon_url")))

    # 3.1 新增：监控/图标/配置/通知接口
    code, ov = api("GET", "/overview")
    check("总览包含站点监控与历史采样", code == 200 and isinstance(ov.get("sites"), list)
          and isinstance(ov.get("history"), list) and bool(ov.get("activity") is not None), str(ov)[:200])
    code, icon_res = api("POST", "/sites/" + sid + "/icon/refresh")
    check("手动刷新站点图标并返回新版本地址", code == 200 and icon_res.get("ok")
          and str(icon_res.get("url", "")).startswith("/api/icons/" + sid), str(icon_res)[:200])
    code, cfg = api("GET", "/sites/" + sid + "/config")
    check("站点 Nginx 配置预览", code == 200 and "server {" in cfg.get("config", ""), str(cfg)[:180])
    code, hp = api("POST", "/sites/" + sid + "/health")
    check("站点健康检查探测", code == 200 and hp.get("ok") is True and hp.get("status_code") == 200, str(hp)[:180])
    code, stset = api("GET", "/settings")
    check("图标自动刷新设置可读取", code == 200 and "icon_auto_refresh" in stset, str(stset)[:160])
    code, ch = api("GET", "/clawhub/status")
    check("ClawHub 命令清单可读取", code == 200 and isinstance(ch.get("commands"), list)
          and len(ch.get("commands", [])) >= 10 and isinstance(ch.get("status"), dict), str(ch)[:160])

    # 4. 访问量统计（同一 IP 多次请求与静态资源去重）
    fetch(site_url(sport) + "/")
    fetch(site_url(sport) + "/assets/app.css")
    code, stats = api("GET", "/stats")
    st = stats.get("sites", {}).get(sid, {})
    check("访问量按会话去重（忽略平台自身探测）", code == 200 and st.get("total") == 1
          and st.get("requests", 0) >= 2 and st.get("today") == 1,
          str(st)[:250])

    # 5. 站点设置修改与配置回滚
    code, cur = api("GET", "/sites/" + sid)
    cur["custom_nginx"] = "this_is_invalid_directive 123;"
    code, upd = api("PUT", "/sites/" + sid, cur)
    check("非法 Nginx 片段触发校验保护", bool(upd.get("warning")) or "校验" in str(upd), str(upd)[:250])
    ok, text = wait_up(site_url(sport) + "/", 200, tries=4)
    check("校验失败后原配置仍可用", ok and "Hello OneNginx Static" in text, text[:150])
    cur["custom_nginx"] = "add_header X-OneNginx yes always;"
    code, upd = api("PUT", "/sites/" + sid, cur)
    check("合法自定义片段生效", code == 200 and not upd.get("warning"), str(upd)[:250])
    _, _, headers = fetch(site_url(sport) + "/")
    check("自定义响应头已下发", headers.get("X-OneNginx") == "yes", str(headers))

    # 6. Python 动态站点
    py_src = '''import os, http.server
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200); self.end_headers()
        extra = (" data_dir=" + os.environ.get("DATA_DIR","<none>")
                 + " admin_pw=" + os.environ.get("ADMIN_PASSWORD","<none>")
                 + " onenginx_data=" + os.environ.get("ONENGINX_DATA_DIR","<none>")
                 + " site_dir=" + os.environ.get("SITE_DIR","<none>"))
        self.wfile.write(("PY_OK port=" + os.environ.get("PORT","") + " key=" + os.environ.get("MY_KEY","") + extra).encode())
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", int(os.environ.get("PORT","18000"))), H).serve_forever()
'''
    z = make_zip({"pyapp/app.py": py_src})
    body, hdr = multipart({"name": "Python 测试站"}, [("file", "py.zip", z)])
    code, res, _ = request("POST", BASE + "/api/upload/archive", body, hdr)
    data = json.loads(res.decode())
    check("Python 站点自动识别", data.get("site", {}).get("type") == "python", str(data)[:300])
    pyid = data.get("site", {}).get("id", "")
    pyport = data.get("site", {}).get("port", 0)
    api("PUT", "/sites/" + pyid, {**data["site"], "env_vars": {"MY_KEY": "hello-env"}})
    ok, text = wait_up(site_url(pyport) + "/", 200, tries=20)
    check("Python 服务启动并可访问", ok and "PY_OK" in text, text[:200])
    check("环境变量与 PORT 注入", "key=hello-env" in text and "port=" in text, text[:200])
    check("站点进程隔离平台 DATA_DIR 与密钥环境变量",
          "data_dir=<none>" in text and "admin_pw=<none>" in text
          and "onenginx_data=<none>" not in text and "site_dir=<none>" not in text, text[:300])

    # 7. Node.js 动态站点
    node_src = 'const http=require("http");http.createServer((q,s)=>{s.writeHead(200);s.end("NODE_OK port="+process.env.PORT)}).listen(process.env.PORT,"127.0.0.1");'
    pkg = '{"name":"nodetest","version":"1.0.0","scripts":{"start":"node server.js"}}'
    z = make_zip({"nodeapp/package.json": pkg, "nodeapp/server.js": node_src})
    body, hdr = multipart({"name": "Node 测试站"}, [("file", "node.zip", z)])
    code, res, _ = request("POST", BASE + "/api/upload/archive", body, hdr)
    data = json.loads(res.decode())
    check("Node.js 站点自动识别", data.get("site", {}).get("type") == "nodejs", str(data)[:300])
    nodeport = data.get("site", {}).get("port", 0)
    ok, text = wait_up(site_url(nodeport) + "/", 200, tries=20)
    check("Node.js 服务启动并可访问", ok and "NODE_OK" in text, text[:200])

    # 8. C++ 类型识别与启动指令配置（本机无 g++ 时验证配置链路）
    z = make_zip({"cppapp/main.cpp": '#include <iostream>\nint main(){std::cout<<"CPP_OK";}'})
    body, hdr = multipart({"name": "CPP 测试站"}, [("file", "cpp.zip", z)])
    code, res, _ = request("POST", BASE + "/api/upload/archive", body, hdr)
    data = json.loads(res.decode())
    check("C++ 项目自动识别与构建指令", data.get("site", {}).get("type") == "cpp"
          and "g++" in data.get("site", {}).get("build_command", ""), str(data)[:300])
    cppid = data.get("site", {}).get("id", "")
    if cppid:
        api("DELETE", "/sites/" + cppid + "?remove_files=1")

    # 9. 自定义启动指令
    code, cmd_site = api("POST", "/sites", {
        "name": "自定义启动指令站", "type": "python", "enabled": True,
        "site_dir": "sites/custom-cmd",
        "start_command": "python -c \"import os,http.server;http.server.HTTPServer(('127.0.0.1',int(os.environ['PORT'])),type('H',(http.server.BaseHTTPRequestHandler,),{'do_GET':lambda s:(s.send_response(200),s.end_headers(),s.wfile.write(b'CUSTOM_CMD_OK')),'log_message':lambda *a:None})).serve_forever()\""
    })
    ok, text = wait_up(site_url(cmd_site.get("port", 0)) + "/", 200, tries=20)
    check("自定义启动指令生效", ok and "CUSTOM_CMD_OK" in text, text[:200])

    # 10. 一键反代：快捷关联已有站点 + 域名访问
    code, proxy = api("POST", "/sites", {
        "name": "一键反代测试", "type": "proxy", "enabled": True,
        "domains": ["proxy.test.local"], "target_site_id": sid,
        "proxy_headers": {"X-Proxy-Test": "yes"}
    })
    check("快捷关联站点自动填充上游", proxy.get("upstream") == f"http://127.0.0.1:{sport}"
          and proxy.get("upstream_host") == "127.0.0.1" and proxy.get("upstream_port") == sport,
          str(proxy.get("upstream")))
    check("代理地址返回域名链接", proxy.get("url") == f"http://proxy.test.local:{GW.split(':')[-1]}", str(proxy.get("url")))
    _, refreshed = api("GET", "/sites/" + sid)
    check("站点显示关联反代地址", any(p.get("url") == proxy.get("url") for p in refreshed.get("proxies", [])),
          str(refreshed.get("proxies"))[:250])
    ok, text = wait_up(GW + "/", 200, tries=10, host="proxy.test.local")
    check("域名反代到已有站点", ok and "Hello OneNginx Static" in text, text[:180])

    # 11. 手动上游反代 + 自定义头透传
    class Upstream(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200)
            self.send_header("X-Seen-Proxy", self.headers.get("X-Proxy-Test", ""))
            self.send_header("X-Seen-Custom", self.headers.get("X-Custom-Loc", ""))
            self.end_headers()
            self.wfile.write(b"UPSTREAM_OK")

        def log_message(self, *a):
            pass

    upstream = http.server.HTTPServer(("0.0.0.0", 19001), Upstream)
    threading.Thread(target=upstream.serve_forever, daemon=True).start()
    upstream_host = os.getenv("UPSTREAM_HOST", "127.0.0.1")
    code, proxy2 = api("POST", "/sites", {
        "name": "手动上游反代", "type": "proxy", "enabled": True,
        "domains": ["upstream.test.local"],
        "upstream_scheme": "http", "upstream_host": upstream_host, "upstream_port": 19001,
        "proxy_headers": {"X-Proxy-Test": "yes"}
    })
    check("协议+主机+端口拆分组装备选上游", proxy2.get("upstream") == f"http://{upstream_host}:19001",
          str(proxy2.get("upstream")))
    ok, text = wait_up(GW + "/", 200, tries=10, host="upstream.test.local")
    check("手动上游反代成功", ok and "UPSTREAM_OK" in text, text[:180])
    _, _, h = fetch(GW + "/", host="upstream.test.local")
    check("反代自定义请求头", h.get("X-Seen-Proxy") == "yes", str(h))
    code, cl = api("POST", "/sites", {
        "name": "自定义路径规则测试", "type": "proxy", "enabled": True,
        "domains": ["customloc.test.local"],
        "upstream_scheme": "http", "upstream_host": upstream_host, "upstream_port": 19001,
        "custom_location": "location / {\n    proxy_set_header Host $http_host;\n    proxy_set_header X-Custom-Loc yes;\n    proxy_pass {{UPSTREAM}}$request_uri;\n}"
    })
    ok, text = wait_up(GW + "/", 200, tries=10, host="customloc.test.local")
    _, _, h2 = fetch(GW + "/", host="customloc.test.local")
    check("自定义 location 块与 UPSTREAM 占位符", ok and "UPSTREAM_OK" in text
          and h2.get("X-Seen-Custom") == "yes", f"{text[:80]} {h2}")

    # 12. 重定向
    code, redir = api("POST", "/sites", {
        "name": "重定向测试", "type": "redirect", "enabled": True,
        "domains": ["redir.test.local"], "redirect_url": "https://example.org/", "redirect_code": 302
    })
    code, text, h = fetch(GW + "/", host="redir.test.local")
    check("重定向规则生效", code == 302 and h.get("Location") == "https://example.org/", f"{code} {h}")

    # 13. 未绑定域名不得回落到业务站点
    code, text, _ = fetch(GW + "/", host="unknown.test.local")
    check("未绑定域名 HTTP 返回 404", code == 404, f"{code} {text[:120]}")
    code, text, _ = fetch(GW_HTTPS + "/", host="unknown.test.local")
    check("未绑定域名 HTTPS 返回 404", code == 404, f"{code} {text[:120]}")
    import socket
    https_port = int(GW_HTTPS.rsplit(":", 1)[-1])
    sock = socket.create_connection(("127.0.0.1", https_port), timeout=5)
    sock.sendall(b"GET / HTTP/1.1\r\nHost: unknown.test.local\r\nConnection: close\r\n\r\n")
    raw = b""
    while True:
        chunk = sock.recv(4096)
        if not chunk:
            break
        raw += chunk
    sock.close()
    head = raw.decode(errors="replace")
    check("明文 HTTP 访问 HTTPS 端口自动跳转", " 301 " in head.splitlines()[0]
          and "https://unknown.test.local" in head, head[:220])

    # 13. 证书：自签 + 代理 HTTPS + 强制跳转
    code, c = api("POST", "/certs/selfsigned", {"domain": "secure.test.local"})
    check("生成自签证书", code == 200 and bool(c.get("id")), str(c)[:250])
    cert_id = c.get("id", "")
    code, hs = api("POST", "/sites", {
        "name": "HTTPS 代理", "type": "proxy", "enabled": True,
        "domains": ["secure.test.local"], "target_site_id": sid,
        "cert_id": cert_id, "force_https": True
    })
    ok, text = wait_up(GW_HTTPS + "/", 200, tries=12, host="secure.test.local")
    check("代理 HTTPS 可访问", ok and "Hello OneNginx Static" in text, text[:180])
    code, text, h = fetch(GW + "/", host="secure.test.local")
    check("强制 HTTPS 跳转", code == 301 and "https://" in h.get("Location", ""), f"{code} {h}")
    code, short_proxy = api("POST", "/sites", {
        "name": "短域名补全测试", "type": "proxy", "enabled": True,
        "domains": ["short"], "cert_id": cert_id,
        "upstream_scheme": "http", "upstream_host": "127.0.0.1", "upstream_port": sport
    })
    check("域名前缀按证书后缀自动补全", short_proxy.get("domains") == ["short.test.local"],
          str(short_proxy.get("domains")))
    code, wc = api("POST", "/certs/selfsigned", {"domain": "*.wild.test.local"})
    check("生成通配符证书", code == 200 and "*.wild.test.local" in wc.get("domains", []), str(wc)[:250])
    code, wc_proxy = api("POST", "/sites", {
        "name": "通配符补全测试", "type": "proxy", "enabled": True,
        "domains": ["app"], "cert_id": wc.get("id", ""),
        "upstream_scheme": "http", "upstream_host": "127.0.0.1", "upstream_port": sport
    })
    check("通配符证书按后缀自动补全", wc_proxy.get("domains") == ["app.wild.test.local"],
          str(wc_proxy.get("domains")))

    # 14. 系统证书扫描与采纳
    _, sysinfo = api("GET", "/system/info")
    certdir = sysinfo.get("system_cert", "")
    if certdir and os.path.isdir(certdir) and os.access(certdir, os.W_OK):
        try:
            with open(os.path.join(certdir, "local-test.crt"), "wb") as f:
                f.write(open(c["cert_path"], "rb").read())
            with open(os.path.join(certdir, "local-test.key"), "wb") as f:
                f.write(open(c["key_path"], "rb").read())
        except OSError:
            pass
    code, scanned = api("GET", "/certs/system")
    check("系统证书目录扫描", code == 200 and any(x.get("valid") for x in scanned.get("certs", [])), str(scanned)[:250])
    valid = [x for x in scanned.get("certs", []) if x.get("valid")]
    if valid:
        code, adopted = api("POST", "/certs/adopt", valid[0])
        check("采纳系统证书", code == 200 and adopted.get("source") == "system", str(adopted)[:200])

    # 15. 文件管理
    code, listing = api("GET", "/files?path=" + urllib.parse.quote("sites"))
    check("文件列表", code == 200 and isinstance(listing.get("items"), list), str(listing)[:180])
    api("POST", "/files/mkdir", {"path": "sites/_test_dir"})
    api("PUT", "/files/write", {"path": "sites/_test_dir/hello.txt", "content": "file-api-ok"})
    code, r = api("GET", "/files/read?path=" + urllib.parse.quote("sites/_test_dir/hello.txt"))
    check("文件写入与读取", r.get("content") == "file-api-ok", str(r)[:180])
    api("DELETE", "/files?path=" + urllib.parse.quote("sites/_test_dir"))
    folder_fields = [("site_id", sid), ("paths", "uploaded/a.txt"), ("paths", "uploaded/sub/b.txt")]
    folder_files = [("files", "a.txt", b"FOLDER_A"), ("files", "b.txt", b"FOLDER_B")]
    body, hdr = multipart(folder_fields, folder_files)
    code, res, _ = request("POST", BASE + "/api/upload/files", body, hdr)
    up_res = json.loads(res.decode())
    check("文件夹批量上传并保留路径", code == 200 and up_res.get("uploaded") == 2, str(up_res)[:200])
    _, r = api("GET", "/files/read?path=" + urllib.parse.quote("sites/" + sid + "/uploaded/sub/b.txt"))
    check("上传的子目录文件可读", r.get("content") == "FOLDER_B", str(r)[:160])

    # 16. 启停与备份
    code, st = api("POST", "/sites/" + pyid + "/action", {"action": "stop"})
    time.sleep(0.6)
    code, text, _ = fetch(site_url(pyport) + "/")
    check("停止动态服务", code != 200 or "PY_OK" not in text, f"{code} {text[:80]}")
    api("POST", "/sites/" + pyid + "/action", {"action": "start"})
    ok, text = wait_up(site_url(pyport) + "/", 200, tries=20)
    check("重新启动动态服务", ok and "PY_OK" in text, text[:120])
    code, b = api("POST", "/settings/backup")
    check("配置备份", code == 200 and b.get("ok"), str(b)[:180])

    print(f"\n结果: {len(PASSED)} 通过 / {len(FAILED)} 失败")
    if FAILED:
        print("失败项:")
        for n, d in FAILED:
            print(" -", n, "::", d[:250])
        sys.exit(1)


if __name__ == "__main__":
    main()
