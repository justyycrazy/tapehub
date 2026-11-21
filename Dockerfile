FROM golang:1.27-alpine AS build

WORKDIR /src
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=$GOPROXY
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/tapehub ./cmd/tapehub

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
