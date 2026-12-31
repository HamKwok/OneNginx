# syntax=docker/dockerfile:1

ARG GO_PROXY=https://goproxy.cn,https://mirrors.aliyun.com/goproxy/,direct
ARG NPM_REGISTRY=https://registry.npmmirror.com
ARG ALPINE_MIRROR=https://mirrors.aliyun.com/alpine

FROM golang:1.23-alpine AS go-build
ARG GO_PROXY
ENV GOPROXY=${GO_PROXY}
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/onenginx ./cmd/onenginx

FROM node:22-alpine AS web-build
ARG NPM_REGISTRY
RUN npm config set registry ${NPM_REGISTRY}
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --no-audit --no-fund || (npm config set registry https://registry.npmjs.org && npm ci --no-audit --no-fund)
COPY frontend/ ./
RUN npm run build

FROM alpine:3.21
ARG ALPINE_MIRROR
ARG WITH_CPP_TOOLCHAIN=0
ARG VERSION=dev
LABEL org.opencontainers.image.title="OneNginx" \
      org.opencontainers.image.description="轻量 Nginx 可视化托管平台：站点、反向代理、证书、进程监控与 ClawHub 通知" \
      org.opencontainers.image.version="${VERSION}"
RUN PKGS="nginx python3 py3-pip nodejs npm ca-certificates openssl curl tar xz tzdata"; \
    sed -i "s|https://dl-cdn.alpinelinux.org/alpine|${ALPINE_MIRROR}|g" /etc/apk/repositories; \
    if ! apk add --no-cache $PKGS; then \
      echo "mirror ${ALPINE_MIRROR} unavailable, fallback to official"; \
      sed -i "s|${ALPINE_MIRROR}|https://dl-cdn.alpinelinux.org/alpine|g" /etc/apk/repositories; \
      apk add --no-cache $PKGS; \
    fi; \
    if [ "$WITH_CPP_TOOLCHAIN" = "1" ]; then apk add --no-cache g++ make cmake; fi; \
    mkdir -p /data /app/web && rm -rf /etc/nginx/conf.d/*

COPY --from=go-build /out/onenginx /usr/local/bin/onenginx
COPY --from=web-build /src/frontend/dist /app/web

ENV DATA_DIR=/data \
    HTTP_PORT=80 \
    HTTPS_PORT=443 \
    ADMIN_PORT=81 \
    NGINX_BIN=nginx \
    SYSTEM_CERT_DIR=/data/system-certs \
    TZ=Asia/Shanghai \
    VERSION=${VERSION}

EXPOSE 80 443 81
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD curl -fsS "http://127.0.0.1:${ADMIN_PORT}/" >/dev/null || exit 1
STOPSIGNAL SIGTERM
ENTRYPOINT ["/usr/local/bin/onenginx"]
