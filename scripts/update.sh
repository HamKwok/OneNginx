#!/usr/bin/env bash
# 服务器拉取最新代码并重建容器：bash scripts/update.sh [分支名，默认当前分支]
set -euo pipefail
cd "$(dirname "$0")/.."

if [ ! -f .env ]; then
  cp .env.example .env
  echo "[提示] 已从 .env.example 生成 .env，请按需修改端口、密码和系统证书目录后重新执行"
fi
set -a
# shellcheck disable=SC1091
source .env
set +a
ADMIN_PORT="${ADMIN_PORT:-81}"

if [ -d .git ]; then
  BRANCH="${1:-$(git rev-parse --abbrev-ref HEAD)}"
  echo "== 拉取 origin/${BRANCH} =="
  git fetch origin
  git pull --ff-only origin "$BRANCH"
else
  echo "[提示] 当前目录不是 Git 仓库，跳过拉取，直接使用现有源码构建"
fi

echo "== 重新构建并启动 =="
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
  echo "[FAIL] 控制台未就绪，最近日志："
  docker compose logs --tail=50 onenginx || true
  exit 1
fi

docker compose ps
echo "== 更新完成，控制台：http://<服务器IP>:${ADMIN_PORT} =="
