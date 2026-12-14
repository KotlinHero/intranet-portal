# 多阶段构建：
#   1) node 阶段构建 React 导航页 → 输出到 internal/webui/static
#   2) go 阶段把前端产物 go:embed 进二进制
#   3) distroless 运行（~15MB，无 shell/curl）
#
# 镜像里没有 shell / curl / tzdata：
#   - HEALTHCHECK 用二进制自带的 -healthcheck
#   - 日志时间统一 UTC，展示时由浏览器转本地时区

ARG GO_VERSION=1.25
ARG NODE_VERSION=22

FROM node:${NODE_VERSION}-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json* ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build          # vite outDir -> ../internal/webui/static

FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
# 用 go.* 通配，避免 BuildKit 在文件不存在（例如还没有 go.sum）时把 COPY 的空匹配当成错误。
COPY go.* ./
# 一旦有了第三方依赖，`go mod download` 就会真的走网络。A 在国内，默认的
# proxy.golang.org 会 i/o timeout（2026-12-14 引入 brotli 那次部署就是这样失败并回滚的），
# 所以默认固定走国内镜像；需要别的源时 `--build-arg GOPROXY=...` 覆盖即可。
ARG GOPROXY=https://goproxy.cn,https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}
RUN go mod download

COPY . .
# vite outDir 是 /web/../internal/webui/static
COPY --from=web /internal/webui/static ./internal/webui/static

ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build \
      -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/portal ./cmd/portal

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/portal /portal

ENV LISTEN=127.0.0.1:9000 \
    DATA_DIR=/data \
    LOG_LEVEL=info

USER nonroot
ENTRYPOINT ["/portal"]
