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
# 目前只用标准库，没有 go.sum；用 go.* 通配，避免 BuildKit 在 go.sum 不存在时
# 把 COPY 的空匹配当成错误。以后加依赖时记得把 go.sum 一起提交。
COPY go.* ./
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
