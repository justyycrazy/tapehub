# TapeHub

TapeHub 是使用 Go 编写的统一行情数据网关：对外提供 REST/SSE API，通过适配器接入行情数据源。内置 **THS（同花顺）、Futu（富途，Provider 名 `futunn`）、Tiingo、AlphaFeed、TickFlow、Tushare 和 Twelve Data** 七家直连 Provider，并通过 `adapters/` 接入 **AkShare、Baostock、TqSdk** 三家 Python Provider。

TapeHub 实现历史 K 线、实时快照、Tiingo/Twelve Data/TqSdk 实时快照流、能力目录与本地标的解析；不建设数据库、行情落盘、定时任务或多进程分布式系统。

```text
统一请求 → 参数校验 → 能力与 auto 路由 → Provider 请求映射
→ 直连上游 REST / WebSocket 或 Python adapter → 统一模型 → 排序分页 / SSE → 响应
```

## 仓库结构

| 目录 | 内容 | 工具链 |
| --- | --- | --- |
| `gateway/` | Go 网关：公共 API、路由、七家直连 Provider、远程 adapter 接入 | Go 1.27 |
| `adapters/` | AkShare、Baostock、TqSdk 的 Python 远程 adapter | Python 3.12、uv |
| `probes/` | 独立的 Provider 数据探针工具，不属于服务运行时 | Python 3.12、uv |

三个组件各自构建与测试：gateway 不依赖 Python 环境；`adapters/` 与 `probes/` 是两个互不相干的 uv workspace，虚拟环境、依赖锁与测试彼此隔离。组件之间只经内部 REST/SSE 协议和文件契约（`gateway/contracts/adapter_v1/`、`gateway/contracts/public_v1/`、`gateway/configs/`）衔接，不 import 彼此的源码，也不从其他组件的 Markdown 文档提取测试契约。

## 文档

- [gateway/docs/api.md](gateway/docs/api.md)：端点、参数、时间/分页约定、SSE 与错误码。
- [gateway/docs/operations.md](gateway/docs/operations.md)：Docker 与本机运行、环境变量和安全边界。
- [gateway/docs/providers/](gateway/docs/providers/)：十家上游的能力、代码映射与上游行为。
- [adapters/docs/protocol.md](adapters/docs/protocol.md)：网关与 Python adapter 的内部协议。
- [probes/docs/probes.md](probes/docs/probes.md)：探针文件格式、判定语义与真实运行手册。
- [AGENTS.md](AGENTS.md)：开发边界与测试命令。

## Docker 快速开始

要求 Docker 与 Docker Compose，在仓库根目录执行。复制配置模板，按需填写凭据；七家直连 Provider 的凭据都可以留空，服务仍会启动，对应 Provider 在能力目录中显示 `enabled=false`。三家 Python Provider 由 adapter 注册和心跳租约动态启用，TapeHub 不配置 adapter 地址。

```bash
cp .env.example .env
# 使用 Futu 时，把未加密 Ed25519/RSA 私钥放到：
# secrets/futunn_private_key.pem

docker compose up --build -d
docker compose ps
curl http://127.0.0.1:8000/health

# 可选：启用 AkShare（.env 中同时设置 profile 和注册令牌）
# COMPOSE_PROFILES=akshare
# TAPEHUB_ADAPTER_REGISTRATION_TOKEN=请替换为随机共享令牌
```

所有镜像都以仓库根目录为构建上下文。adapter 启动后主动向 TapeHub 注册，可随时独立上下线；TapeHub 会在租约到期后停止选源，并在 adapter 恢复注册后自动启用，无需修改配置或重启。adapter 不发布宿主机端口；TqSdk 账户只注入 `tapehub-tqsdk-adapter`，配置项见 `.env.example`。

Compose 默认只发布到 `127.0.0.1:8000`，容器内服务监听 `:8000`。`./secrets` 以只读方式挂载到 `/run/secrets`，私钥不会进入镜像。停止服务：

```bash
docker compose down
```

## 开发与测试

在对应组件目录下执行各自的质量门禁：

| 目录 | 命令 |
| --- | --- |
| `gateway/` | `go fmt ./...`、`go vet ./...`、`go test ./...`、`go build ./cmd/tapehub` |
| `adapters/` | `uv sync --locked`、`uv run ruff check .`、`uv run ruff format --check .`、`uv run pytest` |
| `probes/` | `uv sync --locked`、`uv run ruff check .`、`uv run ruff format --check .`、`uv run pytest` |

所有测试零外网、零真实凭据，不读取 `.env`。各组件的详细说明见 [gateway/README.md](gateway/README.md)、[adapters/README.md](adapters/README.md) 与 [probes/README.md](probes/README.md)。
