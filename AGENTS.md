# AGENTS.md — TapeHub Go 开发指南

## 项目定位

Go 编写的统一行情数据网关，目标运行环境为 Docker。当前实现 `ths`、`futunn`、`tiingo`、`alphafeed`、`tickflow`、`tushare`、`twelvedata` 七家直连 Provider，并通过 sibling 项目 `tapehub-adapter` 接入 `akshare`、`baostock`、`tqsdk` 三家 Python Provider，业务为历史 K 线、实时快照和 Tiingo/Twelve Data/TqSdk SSE 快照流；不做数据库、行情落盘、定时任务、多进程分布式部署或前端。

对外契约见 `docs/api.md`；运行与配置见 `docs/operations.md`；上游事实见 `docs/providers/<name>.md`。修改敏感行为前先读对应文档，并同步更新文档。

## 常用命令

```bash
go fmt ./...
go vet ./...
go test ./...
go test -race ./...   # 需要 CGO/C 编译器，CI 在 Ubuntu 执行
go build ./cmd/tapehub

# 更新并检查 adapter_v1 生成契约（需同时更新 Adapter 副本）
go run ./tools/contractgen -out contracts/adapter_v1 -go-out internal/providers/remote/zz_generated_models.go -python-out ../tapehub-adapter/common/src/tapehub_adapter_common/zz_generated_models.py
go run ./tools/contractgen -out ../tapehub-adapter/contracts/adapter_v1
go run ./tools/contractgen -out contracts/adapter_v1 -go-out internal/providers/remote/zz_generated_models.go -python-out ../tapehub-adapter/common/src/tapehub_adapter_common/zz_generated_models.py -check

docker compose up --build -d
docker compose ps
docker compose down
```

测试必须零外网、零真实凭据、零 `.env` 依赖。上游使用 `httptest.Server` 与本地 WebSocket 模拟；不得为了测试调用付费真实接口。race 环境不可用时如实报告，不得声称已执行。跨仓库模型、标的语义、远程 operation 和协议契约测试使用 `uv run --no-sync`，可用 `TAPEHUB_ADAPTER_REPO` 指定 sibling 路径；sibling 或离线 Python 环境不可用时本地可明确跳过，执行后必须如实报告通过或跳过。跨仓库 CI 必须设置 `TAPEHUB_REQUIRE_SIBLING_CONTRACT=1`，使缺失环境直接失败。部署默认值与凭据注入由 `internal/config/deployment_test.go` 对照 Compose、`.env.example` 和运维文档复核。

## 架构边界

```text
cmd → httpapi → application → domain
                    ↓
               providers（实现 domain 查询能力）
```

- `internal/domain/`：统一模型、三段式标准码词法与格式化、资产/数据/复权类型唯一注册表、周期和错误；禁止依赖 HTTP、配置或 Provider，不维护市场、交易所或品种白名单。
- 资产、数据、复权类型分别只在 Domain 的 `assetTypes`、`dataTypes`、`adjustments` 注册表声明；程序内固定引用使用对应 `Must...`，HTTP 参数、manifest、routing 等外部输入使用对应 `Parse...` 或 `ValidateInterval`，不得另建合法值清单。
- `internal/application/`：路由、查询、流生命周期、标的解析及 YAML 规则校验；源码不得出现具体 Provider 名称，不允许 Provider 特判。
- `internal/httpapi/`：参数解析、鉴权、限流、JSON/SSE；生产代码不得 import 具体适配器，variant 合法性从 Registry 的 manifest 派生集合查询。`routeDefinitions` 同时驱动路由注册、405 方法检查和内部 adapter 路由识别，不得另建路径清单。
- `internal/providers/`：Port、manifest、注册表和共享组件；`<name>/` 内封装该上游所有特殊行为；`remote/` 是三家 Python Provider 共用的内部 REST/SSE 客户端。Adapter 必须实现 `ValidateOperation`，启动时逐条核对 manifest operation。delivery 只允许 `rest/sse`，SSE 必须有 `QuoteStreamer`；capability `fields` 仅声明标准输出字段，Provider 扩展字段仍由各自响应白名单维护。
- `internal/config/`：Provider 凭据只在 `credentialDefinitions` 描述环境变量、Settings 字段和脱敏标记，加载、缺失检查与 `CredentialValues` 不得另建清单。
- `cmd/tapehub/`：唯一服务依赖组装入口，负责 embed 配置、通过 `providerRegistrations` 的单一名称/构造器表构造十家适配器和优雅停机，不得用位置索引关联 manifest。
- `internal/contract/` 与 `tools/contractgen/`：定义并生成 `adapter_v1` 规范化 manifest、JSON Schema、golden 和纯 DTO；生成副本必须经 `-check` 校验，注册时 `manifest_digest` 必填，不得手改生成文件或提供未验证服务通道。
- `tapehub-adapter/`（sibling 仓库）：`common/` 定义内部 DTO 和注册生命周期，`akshare/`、`baostock/`、`tqsdk/` 各自封装 SDK 调用、字段/单位/时间映射和运行态；Python 侧不维护公共路由、分页或 manifest。

## 能力与路由

- `configs/providers/<name>.yaml` 是能力与 operation 的事实来源，经 `go:embed` 进入二进制。
- `configs/instrument_rules.yaml` 是统一标的编码规则的唯一事实来源；市场、交易所、品种、格式和类型推导不得在 Domain 或 Provider 重复硬编码，Provider 仅保留自身能力和上游映射白名单。
- capability 用于目录和公共路由；catalog v1 可用 `exchanges: {MARKET: [...]}` 收窄交易所，未声明时继承公共命名空间。operation match 必须显式包含 data_type/market/asset_type/interval/adjust/variant，无意义维度用 null；选源与 adapter 的 operation 解析同时应用交易所约束。
- `configs/routing.yaml` 按三维声明完整回退链；auto 仅在选源阶段回退，执行失败不换源。
- 加载及注册时校验非法域值、delivery、标准 fields、capability/operation 双向覆盖、适配器 operation 与 SSE 实现、公共命名空间及交易所约束、重复、未知 Provider 引用和无路由能力，错误必须启动失败。远程 adapter 启动时只校验内部 DTO；Python 端实际实现由 sibling 离线契约逐条核对 manifest operation，跨仓库 CI 不得以跳过冒充通过。
- 直连 Provider 缺凭据时目录仍可见但 disabled；远程三家由 adapter 主动注册及心跳租约动态启用，TapeHub 不配置静态 adapter URL。override=false 始终禁用，override=true 不能绕过远程租约。TqSdk 凭据只注入 tqsdk adapter，adapter 缺凭据时数据请求返回 `PROVIDER_DISABLED`，执行阶段不换源。

## Provider 改动规则

1. 更新 manifest 能力及所有 operation 组合，并同步 `configs/routing.yaml`；operation 注册表必须同时驱动启动校验与运行时分派，不得另写一套名称分支。
2. 请求 mapper 显式传递所有相关上游参数，不依赖上游默认值。
3. 响应 mapper 缺失/NaN/Inf → null；缺时间戳等身份字段必须 loud 失败；扩展字段只经白名单。
4. 时间边界按上游口径转换，返回前统一北京时间并做闭区间复核；统一升序后分页。
5. 上游错误统一映射，限流单独处理；不得记录凭据、签名、私钥、完整订阅帧或完整行情响应。
6. 同步更新 `docs/providers/<name>.md` 和离线单元/端到端测试。

## 并发与流

- 所有上游调用接受 `context.Context`；HTTP 客户端设置自身超时，Application 保留整体超时；长 SSE 使用建连上限与读看门狗，不套用 REST 总超时。
- Tiingo forex/crypto 各只创建一个共享 Runtime；订阅、快照、等待者、监听器和配额必须同步保护。
- 断连、停机必须显式通知；客户端断开释放引用；直连 Runtime 引用归零后 linger 退订，TqSdk linger 只在 adapter 侧管理。
- SSE quote 缓冲丢旧保新，status 不丢；响应头发出前的错误使用统一 JSON。远程内部 SSE heartbeat 只刷新读看门狗，不透传到 Application，公共心跳和空闲退订仍由 StreamService 负责；adapter 注册心跳只管理远程 Provider 租约，与 SSE 保活无关。

## Docker 与文档

- 镜像多阶段构建、非 root 运行，不复制 `.env`、私钥或测试产物。
- Compose 默认绑定回环地址；私钥只经 `./secrets:/run/secrets:ro` 注入。
- 代码注释、docstring、文档和 commit message 使用中文；注释简练，可引用文档，不复述文档内容。
- 文档是唯一事实源，只描述当前实现：不记录过程变化、日期、编号或提交哈希，不出现本机信息与预设路径。
- 修改本文描述的命令、结构或规则时，同步更新本文。
