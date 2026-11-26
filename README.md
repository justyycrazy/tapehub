# tapehub

TapeHub 是使用 Go 编写的统一行情数据网关：对外提供 REST/SSE API，通过适配器接入行情数据源。当前内置 **THS（同花顺）、Futu（富途，Provider 名 `futunn`）、Tiingo、AlphaFeed、TickFlow、Tushare 和 Twelve Data** 七家直连 Provider，并通过 sibling 项目 `tapehub-adapter` 接入 **AkShare、Baostock、TqSdk** 三家 Python Provider。

当前版本实现历史 K 线、实时快照、Tiingo/Twelve Data/TqSdk 实时快照流、能力目录与本地标的解析；不建设数据库、行情落盘、定时任务或多进程分布式系统。

```text
统一请求 → 参数校验 → 能力与 auto 路由 → Provider 请求映射
→ 直连上游 REST / WebSocket 或 Python adapter → 统一模型 → 排序分页 / SSE → 响应
```

## 文档

- [docs/api.md](docs/api.md)：端点、参数、时间/分页约定、SSE 与错误码。
- [docs/operations.md](docs/operations.md)：Go/Docker 运行、环境变量和安全边界。
- [docs/providers/](docs/providers/)：十家上游的能力、代码映射和行为定案（含 akshare/baostock/tqsdk）。
- [AGENTS.md](AGENTS.md)：开发边界与测试命令。

## Docker 快速开始

要求 Docker 与 Docker Compose。复制配置模板，按需填写凭据；七家直连 Provider 的凭据都可以留空，服务仍会启动，对应 Provider 在能力目录中显示 `enabled=false`。三家 Python Provider 由 adapter 注册和心跳租约动态启用，不再需要 TapeHub 配置 adapter 地址。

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

完整部署时 Compose 从 sibling 目录 `../tapehub-adapter` 构建三个适配器镜像。adapter 启动后主动向 TapeHub 注册，可随时独立上下线；TapeHub 会在租约到期后停止选源，并在 adapter 恢复注册后自动启用，无需修改配置或重启。adapter 不发布宿主机端口；TqSdk 账户只注入 `tapehub-tqsdk-adapter`，配置项见该项目的 `.env.example`。

Compose 默认只发布到 `127.0.0.1:8000`，容器内服务监听 `:8000`。`./secrets` 以只读方式挂载到 `/run/secrets`，私钥不会进入镜像。停止服务：

```bash
docker compose down
```

## 本机 Go 开发

要求 Go 1.27 工具链。程序只读取环境变量，不自动加载 `.env`；Git Bash 可这样启动：

```bash
cp .env.example .env
set -a
source .env
set +a
go run ./cmd/tapehub
```

无凭据的最小启动无需 `.env`：

```bash
go run ./cmd/tapehub
```

质量门禁：

```bash
go fmt ./...
go vet ./...
go test ./...
go test -race ./...   # 需要 CGO 与 C 编译器；CI 在 Ubuntu 执行
go build ./cmd/tapehub
```

测试使用本地模拟 REST/WebSocket 上游，零外网、零真实凭据，不读取 `.env`。

## API 示例

```bash
# 能力目录
curl 'http://127.0.0.1:8000/v1/capabilities'

# THS A 股前复权日线（缺省 adjust=qfq）
curl --get 'http://127.0.0.1:8000/v1/market/bars' \
  --data-urlencode 'provider=ths' \
  --data-urlencode 'asset_type=stock' \
  --data-urlencode 'instrument=CN-SSE-600000' \
  --data-urlencode 'interval=P1D' \
  --data-urlencode 'start=2026-01-01T00:00:00+08:00' \
  --data-urlencode 'end=2026-01-31T00:00:00+08:00'

# Futu 美股快照
curl --get 'http://127.0.0.1:8000/v1/market/quotes' \
  --data-urlencode 'provider=futunn' \
  --data-urlencode 'asset_type=stock' \
  --data-urlencode 'instrument=US-NASDAQ-AAPL'

# Twelve Data 外汇实时流（GLOBAL forex/crypto auto 路由默认命中 Twelve Data）
curl -N --get 'http://127.0.0.1:8000/v1/market/quotes/stream' \
  --data-urlencode 'provider=twelvedata' \
  --data-urlencode 'asset_type=forex' \
  --data-urlencode 'instrument=GLOBAL-OTC-EURUSD'

# Tiingo 外汇实时流（显式指定）
curl -N --get 'http://127.0.0.1:8000/v1/market/quotes/stream' \
  --data-urlencode 'provider=tiingo' \
  --data-urlencode 'asset_type=forex' \
  --data-urlencode 'instrument=GLOBAL-OTC-EURUSD'

# TqSdk CN 期货实时流（auto 路由同样默认命中 TqSdk）
curl -N --get 'http://127.0.0.1:8000/v1/market/quotes/stream' \
  --data-urlencode 'provider=tqsdk' \
  --data-urlencode 'asset_type=contract' \
  --data-urlencode 'instrument=CN-SHFE-CU2701'

# AlphaFeed 港股快照（缺省路由即 alphafeed）
curl --get 'http://127.0.0.1:8000/v1/market/quotes' \
  --data-urlencode 'provider=alphafeed' \
  --data-urlencode 'asset_type=stock' \
  --data-urlencode 'instrument=HK-HKEX-00700'

# Tushare A 股日线（复权经 adj_factor 在网关侧换算；ETF/期货需显式 adjust=none）
curl --get 'http://127.0.0.1:8000/v1/market/bars' \
  --data-urlencode 'provider=tushare' \
  --data-urlencode 'asset_type=stock' \
  --data-urlencode 'instrument=CN-SSE-600000' \
  --data-urlencode 'interval=P1D' \
  --data-urlencode 'adjust=qfq' \
  --data-urlencode 'start=2026-01-01T00:00:00+08:00' \
  --data-urlencode 'end=2026-01-31T00:00:00+08:00'
```

配置 `TAPEHUB_API_KEYS` 后，公共业务端点需添加 `X-Api-Key`；`/health` 仍豁免，adapter 注册端点则使用独立的 `X-Adapter-Token`。

## 设计要点

- `configs/providers/*.yaml` 同时驱动能力目录和内部 operation 路由；catalog v1 可按市场用 `exchanges` 收窄交易所，auto 与显式请求共用该约束，缺失、重复或不完整配置启动即失败。
- `configs/routing.yaml` 显式声明每个 `(data_type, market, asset_type)` 的回退链；auto 只在路由选择阶段回退，上游执行失败不换源。
- 直连 Provider 凭据缺失时能力仍可见、auto 跳过；远程三家仅在 adapter 注册且心跳租约有效时启用。override=false 始终禁用，override=true 不能绕过动态租约。
- AkShare/Baostock/TqSdk 各运行一个独立 Python 容器；Python 负责 SDK 方言转换，Go 保留公共路由、闭区间复核、排序分页和响应。TqSdk shared 模式通过内部 SSE 提供 CN 九类资产的公共实时流。
- 全市场行情时间统一输出北京时间（`+08:00`）；缺失数值为 `null`，不以 0 冒充。
- Tiingo 快照和 SSE 共用每资产类型一个 WS Runtime，Twelve Data 快照和 SSE 共用单一 WS Runtime；TqSdk 快照与流共用 adapter 内 Runtime，经内部 SSE 接入公共流。三者均支持引用计数、首包处理、延迟退订/休眠、断连重订和慢客户端 quote 丢旧保新；TqSdk 代际回收额外输出 `recycling` 状态。
- AlphaFeed/TickFlow/Tushare 均为直连 REST 适配器；Twelve Data bars 走 REST、快照与流走 WS，全部按官方文档核实（不依赖任何上游 SDK）；逐家行为定案记录在 `docs/providers/<name>.md`。
