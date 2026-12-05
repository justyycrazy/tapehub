# 构建上下文为仓库根目录。只复制编译所需的 Go 源码、配置与依赖清单，
# adapters/、probes/ 与文档不进入网关镜像，它们的变更也不影响构建缓存。
FROM golang:1.27-alpine AS build

WORKDIR /src
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=$GOPROXY
COPY gateway/go.mod gateway/go.sum ./
RUN go mod download
# 多源 COPY 会把各目录的内容平铺进目标目录，必须逐个写入对应子目录。
COPY gateway/configs ./configs
COPY gateway/internal ./internal
COPY gateway/cmd ./cmd
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/tapehub ./cmd/tapehub

# 运行阶段只保留静态二进制、CA 证书与时区数据，以非 root 用户运行。
FROM alpine:3.23

RUN apk add --no-cache ca-certificates tzdata wget \
    && addgroup -S tapehub \
    && adduser -S -G tapehub tapehub
COPY --from=build /out/tapehub /usr/local/bin/tapehub

USER tapehub
EXPOSE 8000
ENV TAPEHUB_HTTP_ADDR=:8000
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8000/health || exit 1
ENTRYPOINT ["/usr/local/bin/tapehub"]
