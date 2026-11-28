# 多阶段构建：Go 静态二进制 + distroless。
#
# 前端（M1 起）在 web/ 下用 Vite 构建，产物直接输出到 internal/webui/static，
# 随 go:embed 打进二进制 —— 生产环境不需要任何 JS 运行时。
#
# 镜像里没有 shell / curl / tzdata：
#   - HEALTHCHECK 用二进制自带的 -healthcheck
#   - 日志时间统一 UTC，展示时由浏览器转本地时区

ARG GO_VERSION=1.25

FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src

# 依赖层单独缓存
COPY go.mod go.sum* ./
RUN go mod download

COPY . .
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
