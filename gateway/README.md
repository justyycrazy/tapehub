# gateway

TapeHub 的 Go 网关：对外提供 REST/SSE API，通过适配器接入行情数据源。项目定位与仓库结构见[仓库根目录 README](../README.md)。

## 文档

- [docs/api.md](docs/api.md)：端点、参数、时间/分页约定、SSE 与错误码。
- [docs/operations.md](docs/operations.md)：Go/Docker 运行、环境变量和安全边界。
- [docs/release.md](docs/release.md)：版本校验、镜像发布及整套升级回滚。
- [docs/providers/](docs/providers/)：十家上游的能力、代码映射与上游行为（含 akshare/baostock/tqsdk）。
- [../adapters/docs/protocol.md](../adapters/docs/protocol.md)：网关与 Python adapter 的内部协议。

正式镜像部署见[仓库根目录 README](../README.md#docker-快速开始)，发布流程见[发布文档](docs/release.md)。源码开发构建使用根目录的 `compose.yaml` 与 `compose.dev.yaml`；本目录的 `Dockerfile` 以仓库根目录为构建上下文。

## 本机 Go 开发

要求 Go 1.27 工具链，在本目录执行。质量检查还需安装 golangci-lint 官方发布二进制，版本以 [`.golangci-lint-version`](.golangci-lint-version) 为准。程序只读取环境变量，不自动加载 `.env`（配置模板在仓库根目录）；POSIX shell 可这样启动：

```bash
set -a
source ../.env
set +a
go run ./cmd/tapehub
```

无凭据的最小启动无需 `.env`：

```bash
go run ./cmd/tapehub
```

质量门禁在仓库根目录执行 `just gateway-check`（格式、golangci-lint、静态检查、覆盖率测试、构建与生成制品的陈旧检查）；只需代码质量检查时执行 `just gateway-code-check`，独立运行 lint 时执行 `just gateway-lint`，竞态检测用 `just gateway-test-race`（需要 CGO 与 C 编译器，CI 在 Ubuntu 执行）。覆盖率只用于发现盲区，不设数值门槛。

共享 adapter 夹具由 `contracts/adapter_v1/golden/` 保存。普通测试只比较；确认契约变更后用 `just gateway-golden-adapter` 更新 Go 侧，再由 adapter 侧复核同一夹具。更新模式在 CI 环境中直接拒绝，避免比较被意外改成写入。

公共响应示例位于 `contracts/public_v1/examples/`，普通测试只读且不接受 `UPDATE_GOLDEN`；确认契约变更后用 `just gateway-examples-public` 显式再生成，再运行 `just gateway-gen-docs`，独立生成工具在 CI 中拒绝写入。PR 经 `just gateway-public-compat <base-sha>` 检查响应 JSON Schema 的向后兼容性。兼容方向是旧消费者接收新响应：判定规则是当前 schema 可能产生的每个响应都必须仍被旧 schema 接受。因此扩展枚举、新增允许类型、放宽约束、新增 oneOf 分支属于不兼容；可证明的收窄属于兼容；旧 schema 声明 `additionalProperties:false` 时，新增任何可出现字段、删除字段、必填字段变为可选同样不兼容；无法证明兼容时按不兼容处理。说明文案不参与判定，未知结构按不兼容处理。其他契约文件变化只进入人工审查清单，不能据此认定业务语义正确。

测试使用本地模拟 REST/WebSocket 上游，零外网、零真实凭据，不读取 `.env`。

## 内部边界与契约维护

Gateway 的依赖方向为 `cmd → httpapi → application → domain`，Provider 实现 Domain 的查询能力，远程 Provider 经 `adapter_v1` 调用 Python adapter。Domain 注册表、配置声明、Registry 装配、manifest 与路由约束见[运维文档](docs/operations.md)。Domain 不依赖 HTTP、配置或具体 Provider，Application 不识别具体 Provider，httpapi 不 import 具体 adapter；HTTP variant 从 Registry 派生，Provider 的专属上游行为封装在各自包中。

公共响应与 SSE 帧的形状、必填和可空只在 `internal/publiccontract` 声明，由 `tools/publicgen` 导出。`internal/schemacheck` 只供测试和生成工具使用，不进入服务二进制；`internal/testenv` 提供共享离线环境，`internal/publicsample` 负责采集与校验。`tools/publicdiff` 只比较契约目录，不参与服务运行；`tools/docgen` 只从机器制品和声明生成文档受管区块，不反向解析 Markdown。

`adapter_v1` 由 `internal/contract` 与 `tools/contractgen` 定义并生成。共享制品位于 `contracts/adapter_v1/`，生成模型分别写入 `internal/providers/remote/zz_generated_models.go` 和 `adapters/common/src/tapehub_adapter_common/zz_generated_models.py`。Go 测试维护 `vocabulary`、`instrument_rules`、`operations`、`registration_session` 夹具，adapters 测试维护 `protocol_result`，`window` 是人工维护的真值表，`protocol.json` 由 contractgen 生成。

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

# AlphaFeed 港股快照（显式指定 provider；auto 的回退顺序见 gateway/docs/operations.md 的内置回退链）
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
