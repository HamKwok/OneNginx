#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

cp -n .env.example .env || true
set -a
# shellcheck disable=SC1091
source .env
set +a
HTTP_PORT="${HTTP_PORT:-80}"
HTTPS_PORT="${HTTPS_PORT:-443}"
ADMIN_PORT="${ADMIN_PORT:-81}"

echo "== 构建并启动 Docker Compose =="
docker compose up -d --build

echo "== 等待控制台就绪（端口 ${ADMIN_PORT}） =="
ready=0
for _ in $(seq 1 60); do
  if curl -fsS "http://127.0.0.1:${ADMIN_PORT}/" >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done
if [ "$ready" != "1" ]; then
  echo "[FAIL] 控制台未在预期时间内就绪，最近日志："
  docker compose logs --tail=40 onenginx || true
  exit 1
fi

# 首次启动且未显式设置 ADMIN_PASSWORD 时，从初始密码文件读取
if [ -z "${ADMIN_PASSWORD:-}" ]; then
  if [ -f data/db/initial-password.txt ]; then
    ADMIN_PASSWORD="$(sed -n 's/^初始密码: //p' data/db/initial-password.txt | head -n 1)"
  fi
fi
if [ -z "${ADMIN_PASSWORD:-}" ]; then
  echo "[FAIL] 无法获取管理员密码：请在 .env 中设置 ADMIN_PASSWORD 后重试"
  exit 1
fi

echo "== 执行集成回归测试 =="
BASE_URL="http://127.0.0.1:${ADMIN_PORT}" \
GATEWAY_URL="http://127.0.0.1:${HTTP_PORT}" \
GATEWAY_HTTPS="https://127.0.0.1:${HTTPS_PORT}" \
HOST_IP="${HOST_IP:-127.0.0.1}" \
ADMIN_USER="${ADMIN_USER:-admin}" \
ADMIN_PASSWORD="${ADMIN_PASSWORD}" \
UPSTREAM_HOST="${UPSTREAM_HOST:-127.0.0.1}" \
python3 scripts/test_integration.py

echo "== 重启恢复验证 =="
docker compose restart
for _ in $(seq 1 30); do
  if curl -fsS "http://127.0.0.1:${ADMIN_PORT}/" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done
TOKEN=$(curl -sf -X POST "http://127.0.0.1:${ADMIN_PORT}/api/login" \
  -H "Content-Type: application/json" \
  -d "{\"username\":\"${ADMIN_USER:-admin}\",\"password\":\"${ADMIN_PASSWORD}\"}" \
  | python3 -c "import sys,json;print(json.load(sys.stdin).get('token',''))")
if [ -z "$TOKEN" ]; then
  echo "[FAIL] 重启后登录失败"
  exit 1
fi
curl -sf "http://127.0.0.1:${ADMIN_PORT}/api/overview" -H "Authorization: Bearer ${TOKEN}" | python3 -m json.tool >/dev/null
SITE_PORT=$(curl -sf "http://127.0.0.1:${ADMIN_PORT}/api/sites" -H "Authorization: Bearer ${TOKEN}" \
  | python3 -c "import sys,json; s=[x for x in json.load(sys.stdin) if x['name']=='静态测试站']; print(s[0]['port'] if s else '')")
if [ -n "${SITE_PORT}" ] && curl -sf "http://127.0.0.1:${SITE_PORT}/" | grep -q "Hello OneNginx Static"; then
  echo "[PASS] 重启后站点与配置自动恢复（端口 ${SITE_PORT}）"
else
  echo "[FAIL] 重启后站点未恢复"
  exit 1
fi

echo "== 容器状态 =="
docker compose ps
echo "== 资源占用 =="
docker stats --no-stream onenginx
