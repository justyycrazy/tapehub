# 构建上下文为仓库根目录。只复制编译所需的 Go 源码、配置与依赖清单，
# adapters/、probes/ 与文档不进入网关镜像，它们的变更也不影响构建缓存。
FROM golang:1.27-alpine@sha256:cf2fc05a29c7c40e7e14c6528ed5ca016d2b82daa1104c8004d9679589c7ed4d AS build

WORKDIR /src
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=$GOPROXY
COPY gateway/go.mod gateway/go.sum ./
RUN go mod download \
    && go install github.com/google/go-licenses/v2@v2.0.1
# 多源 COPY 会把各目录的内容平铺进目标目录，必须逐个写入对应子目录。
COPY gateway/configs ./configs
COPY gateway/internal ./internal
COPY gateway/cmd ./cmd
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/tapehub ./cmd/tapehub \
    && /go/bin/go-licenses save --ignore github.com/justyycrazy/tapehub/gateway ./cmd/tapehub --save_path /licenses/go

# 运行阶段只保留静态二进制、CA 证书与时区数据，以非 root 用户运行。
FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2

ARG RELEASE_VERSION=dev
ARG RELEASE_REVISION=unknown
ARG RELEASE_SOURCE=https://github.com/justyycrazy/tapehub
LABEL org.opencontainers.image.version=$RELEASE_VERSION \
      org.opencontainers.image.revision=$RELEASE_REVISION \
      org.opencontainers.image.source=$RELEASE_SOURCE \
      org.opencontainers.image.licenses=MIT

RUN apk upgrade --no-cache \
    && apk add --no-cache ca-certificates tzdata wget \
    && addgroup -S tapehub \
    && adduser -S -G tapehub tapehub
COPY --from=build /out/tapehub /usr/local/bin/tapehub
COPY --from=build /licenses/go /licenses/go
COPY LICENSE /licenses/tapehub/LICENSE

USER tapehub
EXPOSE 8000
ENV TAPEHUB_HTTP_ADDR=:8000
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8000/health || exit 1
ENTRYPOINT ["/usr/local/bin/tapehub"]
