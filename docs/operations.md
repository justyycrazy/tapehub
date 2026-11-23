# 运维与配置

本文是 Go 版 TapeHub 的运行配置唯一出处。API 语义见 [api.md](api.md)，Provider 细节见 [providers/](providers/)。

## 运行方式

### Docker Compose（推荐）

```bash
cp .env.example .env
docker compose up --build -d
docker compose ps
docker compose logs -f tapehub
docker compose down
```

镜像采用多阶段构建：Go Alpine 编译静态二进制，运行阶段使用 Alpine、CA certificates 和 tzdata，以非 root 用户运行。`/health` 同时用于 Dockerfile 与 Compose 健康检查。

Compose 默认发布 `${TAPEHUB_BIND_HOST:-127.0.0.1}:${TAPEHUB_PORT:-8000}`。对外暴露前必须配置入站 API Key 或置于可信网络。容器收到 SIGTERM 后先结束 SSE，再优雅停止 HTTP 与 Provider Runtime，`stop_grace_period` 为 15 秒。

### 本机 Go

```bash
go run ./cmd/tapehub
# 或
go build -o tapehub ./cmd/tapehub
./tapehub
```

程序只读取环境变量，不自动加载 `.env`。Git Bash 可执行 `set -a; source .env; set +a` 后启动。默认监听 `127.0.0.1:8000`，容器镜像默认 `:8000`。

## 凭据驱动注册

七家直连 Provider 的凭据全部非空（去除首尾空白）才启用：

| Provider | 必需变量 |
| --- | --- |
| ths | `TAPEHUB_THS_API_KEY` |
| futunn | `TAPEHUB_FUTUNN_APP_KEY`、`TAPEHUB_FUTUNN_PRIVATE_KEY_PATH` |
| tiingo | `TAPEHUB_TIINGO_API_KEY` |
| alphafeed | `TAPEHUB_ALPHAFEED_API_KEY` |
| tickflow | `TAPEHUB_TICKFLOW_API_KEY` |
| tushare | `TAPEHUB_TUSHARE_TOKEN` |
| twelvedata | `TAPEHUB_TWELVEDATA_API_KEY` |

凭据缺失不阻止启动：能力目录保留 `enabled=false`，auto 路由跳过，显式请求返回 `PROVIDER_DISABLED` 并列出缺失变量。

`TAPEHUB_PROVIDER_ENABLED_OVERRIDES` 是 JSON 对象，显式覆盖优先于配置推断，例如 `{"ths":false,"tiingo":true}`。`true` 不会伪造凭据或 adapter，实际请求仍可能返回 `PROVIDER_NOT_IMPLEMENTED`。

### Python 远程 Provider

AkShare、Baostock、TqSdk 分别由 `tapehub-akshare-adapter`、`tapehub-baostock-adapter`、`tapehub-tqsdk-adapter` 提供。TapeHub 只读取以下三个 URL；**URL 非空即启用对应 Provider**，留空则目录 disabled 且 auto 跳过：

| Provider | 变量 | Compose 内地址 |
| --- | --- | --- |
| akshare | `TAPEHUB_AKSHARE_ADAPTER_URL` | `http://tapehub-akshare-adapter:8000` |
| baostock | `TAPEHUB_BAOSTOCK_ADAPTER_URL` | `http://tapehub-baostock-adapter:8000` |
| tqsdk | `TAPEHUB_TQSDK_ADAPTER_URL` | `http://tapehub-tqsdk-adapter:8000` |

容器还需启用同名 profile，例如 `COMPOSE_PROFILES=akshare,baostock,tqsdk`。主 Compose 从 sibling 目录 `../tapehub-adapter` 构建镜像；adapter 不发布宿主机端口，TapeHub 不对可选 adapter 设置硬启动依赖。

`TAPEHUB_TQSDK_AUTH_USER`、`TAPEHUB_TQSDK_AUTH_PASSWORD` 及 TqSdk Runtime 参数只注入 `tapehub-tqsdk-adapter`，由该项目配置模板说明；TapeHub 不读取或保存这些凭据。URL 已配置但 adapter 缺凭据时，tqsdk 仍显示 enabled，数据请求由 adapter 返回 409 `PROVIDER_DISABLED`，执行失败不触发换源。adapter 间不增加内部 API Key 鉴权，边界为 Compose 网络和 TapeHub 现有公共入站鉴权。

TqSdk shared 模式额外提供 `POST /internal/v1/quotes/stream` 内部 SSE。内部协议、linger、队列和保活参数以 sibling 项目的 `docs/protocol.md`、`docs/providers/tqsdk.md` 与 `.env.example` 为准；部署时先升级 adapter 再升级 gateway。内部 SSE 不使用 REST 客户端总超时，首次建连/响应头仍受上游超时边界约束，运行期由 45 秒读看门狗和 2 秒退避重连保护。内部 heartbeat 只维持连接，不透传到公共流，也不重置公共空闲计时。

Futu 私钥必须是与 AppKey 公钥配对的未加密 PEM，支持 Ed25519、PKCS#1/PKCS#8 RSA。Docker 将宿主机 `secrets/futunn_private_key.pem` 映射为容器内 `/run/secrets/futunn_private_key.pem`，Compose 自动使用后者。禁止把私钥提交到仓库、写入镜像或日志。

## 环境变量

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `TAPEHUB_HTTP_ADDR` | `127.0.0.1:8000` | HTTP 监听地址；镜像内默认 `:8000` |
| `TAPEHUB_VERSION` | `0.2.0` | `/health` 服务版本 |
| `TAPEHUB_API_VERSION` | `v1` | `/health` API 版本 |
| `TAPEHUB_CATALOG_VERSION` | `1` | 能力目录版本 |
| `TAPEHUB_DEPLOYMENT_MODE` | `single` | 仅接受 `single` |
| `TAPEHUB_MAX_LIMIT` | `5000` | 统一分页最大 limit |
| `TAPEHUB_API_KEYS` | `[]` | JSON 字符串数组；非空启用 `X-Api-Key` |
| `TAPEHUB_CLIENT_RATE_LIMIT_PER_MINUTE` | `0` | 每身份固定 60 秒窗口上限，0 关闭 |
| `TAPEHUB_PROVIDER_ENABLED_OVERRIDES` | `{}` | Provider 启用覆盖 JSON 对象 |
| `TAPEHUB_UPSTREAM_CONCURRENCY_LIMIT` | `40` | 网关侧在飞上游调用全局上限，满时快速返回 429 `CONCURRENCY_LIMIT` 不排队 |
| `TAPEHUB_PROVIDER_CONCURRENCY_LIMITS` | `{}` | 按 Provider 分组上限 JSON 对象；非空时全局上限失效，未列出的 Provider 默认 4 |
| `TAPEHUB_ROUTING_CONFIG_PATH` | 空 | 外部路由 YAML 路径，整体替换内置路由 |
| `TAPEHUB_UPSTREAM_TIMEOUT_SECONDS` | `30` | bars/quotes 应用层及远程 REST 总超时、内部 SSE 首次建连/响应头上限；Baostock 宽分钟窗口可调到 120 |
| `TAPEHUB_AKSHARE_ADAPTER_URL` | 空 | 非空启用 AkShare 远程 Provider |
| `TAPEHUB_BAOSTOCK_ADAPTER_URL` | 空 | 非空启用 Baostock 远程 Provider |
| `TAPEHUB_TQSDK_ADAPTER_URL` | 空 | 非空启用 TqSdk 远程 Provider；凭据由 adapter 自管 |
| `TAPEHUB_TIINGO_SUBSCRIPTION_LIMIT` | `8` | forex/crypto 各自并发 symbol 软上限 |
| `TAPEHUB_TIINGO_FIRST_SNAPSHOT_TIMEOUT` | `5` | Tiingo 冷订阅首包秒数 |
| `TAPEHUB_TWELVEDATA_SUBSCRIPTION_LIMIT` | `8` | forex/crypto WS 活跃订阅 symbol 软上限 |
| `TAPEHUB_TWELVEDATA_FIRST_SNAPSHOT_TIMEOUT` | `5` | Twelve Data 冷订阅首包秒数 |
| `TAPEHUB_STREAM_MAX_CLIENTS` | `8` | SSE 并发客户端上限 |
| `TAPEHUB_STREAM_QUEUE_SIZE` | `64` | 每客户端 quote 缓冲长度 |
| `TAPEHUB_STREAM_HEARTBEAT_SECONDS` | `15` | SSE 心跳间隔 |
| `TAPEHUB_STREAM_IDLE_TIMEOUT_SECONDS` | `300` | 无行情事件后的本地退订时间 |

Compose 另识别 `TAPEHUB_BIND_HOST` 和 `TAPEHUB_PORT`，它们只控制宿主机发布地址。Go 镜像构建参数 `GOPROXY` 默认 `https://proxy.golang.org,direct`，网络环境需要时可覆盖，例如 `GOPROXY=https://goproxy.cn,direct docker compose build tapehub`。

## 自定义路由

内置 `configs/routing.yaml` 在编译时嵌入二进制。设置 `TAPEHUB_ROUTING_CONFIG_PATH` 可整体替换，不做合并。Docker 使用外部文件时需自行增加只读挂载并把变量指向容器路径。

每条路由显式声明三维 match 与完整 order。启动时校验未知 Provider、重复/空路由、Provider 未声明的组合和能力缺少路由，任何错误都启动失败。

## 安全纪律

- 凭据仅经环境变量和私钥文件注入；`.env`、`secrets/*`、`*.pem` 均不提交。
- 日志不记录 API Key、AppKey、签名、私钥、完整行情响应或 WS 订阅帧。
- 上游异常不穿透 API；错误 details 只保留状态码、业务码和截断消息。
- 默认无入站鉴权是可信网络/回环部署的边界，不应直接暴露公网。
- `/health` 无鉴权且不调用上游；其他端点在配置 API Keys 后全部鉴权。三个 adapter 的 `/health` 同样不登录 SDK、不访问上游。
- 三个 adapter 不配置宿主机 `ports`，不实现内部 API Key；TqSdk 账户仅存在于 tqsdk 容器环境，绝不进入内部 RPC。
- 限流计数是单进程内存状态，不跨实例共享。

## 测试

```bash
go fmt ./...
go vet ./...
go test ./...
go test -race ./...
go build ./cmd/tapehub
```

所有测试使用 `httptest` 和本地 WS 服务，不访问真实上游，不读取真实 `.env`。race 需要 CGO 和 C 编译器；GitHub Actions 在 Ubuntu 上执行完整 race 门禁。
