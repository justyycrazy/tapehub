# AGENTS.md — TapeHub 开发指南

## 项目定位与仓库结构

Go 编写的统一行情数据网关，目标运行环境为 Docker。单仓库包含三个相互独立的组件：

```text
gateway/   Go 网关：公共 API、路由与 Provider 接入
adapters/  Python 远程 adapter（akshare、baostock、tqsdk），经内部 REST/SSE 接入网关
probes/    独立的 Provider 数据探针工具，不属于服务运行时
```

- `gateway/` 实现 `ths`、`futunn`、`tiingo`、`alphafeed`、`tickflow`、`tushare`、`twelvedata` 七家直连 Provider，并通过 `adapters/` 接入 `akshare`、`baostock`、`tqsdk` 三家 Python Provider；业务为历史 K 线、实时快照和 Tiingo/Twelve Data/TqSdk SSE 快照流；不做数据库、行情落盘、定时任务、多进程分布式部署或前端。
- 三个组件的工具链彼此隔离：gateway 不依赖 Python 环境；`adapters/` 与 `probes/` 是互不相干的 uv workspace，不共享虚拟环境、依赖锁或配置。
- 组件之间只经内部协议和文件契约衔接：`gateway/contracts/adapter_v1/`、`gateway/contracts/public_v1/`、`gateway/configs/`。任何组件不得 import 另一组件的源码，也不得以另一个组件的 Markdown 文档作为测试数据源。

对外契约见 `gateway/docs/api.md`；运行与配置见 `gateway/docs/operations.md`；内部协议见 `adapters/docs/protocol.md`；上游事实见 `gateway/docs/providers/<name>.md`。修改敏感行为前先读对应文档，并同步更新文档。

## 常用命令

在对应组件目录下执行。

```bash
# gateway/
go fmt ./...
go vet ./...
go test ./...
go test -race ./...   # 需要 CGO/C 编译器，CI 在 Ubuntu 执行
go build ./cmd/tapehub

# 更新并检查 adapter_v1 生成契约（Python 生成模型写入 adapters/）
go run ./tools/contractgen -out contracts/adapter_v1 -go-out internal/providers/remote/zz_generated_models.go -python-out ../adapters/common/src/tapehub_adapter_common/zz_generated_models.py
go run ./tools/contractgen -out contracts/adapter_v1 -go-out internal/providers/remote/zz_generated_models.go -python-out ../adapters/common/src/tapehub_adapter_common/zz_generated_models.py -check

# 更新并检查 public_v1 机器制品（JSON Schema、词表与标的命名空间）
go run ./tools/publicgen -out contracts/public_v1
go run ./tools/publicgen -out contracts/public_v1 -check

# 重新生成公共 API 真实响应样本夹具（contracts/public_v1/golden）
UPDATE_GOLDEN=1 go test ./internal/httpapi -run TestPublicResponseSamplesGolden

# 更新并检查 api.md 与 operations.md 的生成区块
go run ./tools/docgen
go run ./tools/docgen -check

# adapters/ 与 probes/ 各自执行
uv sync --locked
uv run ruff check .
uv run ruff format --check .
uv run pytest

# adapters/ 更新并检查三家 Provider 文档的配置表区块
uv run python tools/docgen.py
uv run python tools/docgen.py --check

# probes/ 更新并检查完整示例文档区块
uv run python tools/docgen.py
uv run python tools/docgen.py --check
```

仓库根目录：

```bash
docker compose up --build -d
docker compose ps
docker compose down
```

`gateway/` 的 `go test ./...` 同时校验 `api.md` 与 `operations.md` 的生成区块未过期；修改机器源或生成逻辑后，必须先运行 `go run ./tools/docgen` 更新受管区块，再运行测试，测试不会自动回写文档。

测试必须零外网、零真实凭据、零 `.env` 依赖。上游使用 `httptest.Server` 与本地 WebSocket 模拟；不得为了测试调用付费真实接口。race 环境不可用时如实报告，不得声称已执行。

Go 与 Python 的跨语言契约以 `gateway/contracts/adapter_v1/golden/` 下的共享夹具为准，两侧测试各自对照同一份文件、互不启动对方进程，`go test` 不依赖 Python 环境。`vocabulary`、`instrument_rules`、`operations`、`registration_session` 由 Go 测试写入，`protocol_result` 由 adapters 测试写入，`window` 是人工维护的真值表，`protocol.json` 由 contractgen 生成。确认契约变更无误后，在负责的组件目录设置 `UPDATE_GOLDEN=1` 重新生成，随后另一侧必须对同一夹具通过；不得手改夹具去迁就不一致。更新模式在 `CI` 环境下直接失败，避免环境变量残留把比较变成回写。公共 API 的请求示例在 `gateway/contracts/public_v1/api.json` 显式维护；响应样本夹具 `gateway/contracts/public_v1/golden/` 由 httpapi 测试按 `api.json` 发请求写出，写入前先过同目录的 schema，再生成方式相同。

部署默认值与凭据注入由 `gateway/internal/config/deployment_test.go` 对照根 `compose.yaml` 和 `.env.example` 复核；该文件还记录加载器实际读取的变量，要求全部在根 `compose.yaml` 的 `tapehub.environment` 中显式声明并进入网关容器。加载器读取的变量集合与运维文档环境变量表由 `internal/docgen` 的闭环测试保证一致；运维文档的对应区块由 `tools/docgen` 生成。adapters 的环境变量在各 adapter 的 `environment.py` 声明，`tools/docgen.py` 据此生成三家 Provider 文档的配置表并经 `--check` 校验，`test_deployment.py` 以声明的默认值复核同一组文件，经 YAML 结构化解析拒绝 compose 注入未声明的变量。

## 架构边界

```text
gateway: cmd → httpapi → application → domain
                      ↓
                 providers（实现 domain 查询能力）
                      ↓ 内部 REST/SSE（adapter_v1）
adapters: common（DTO、错误、注册生命周期）+ <name>/（SDK 调用与映射）
```

- `gateway/internal/domain/`：统一模型、三段式标准码词法与格式化、资产/数据/复权类型唯一注册表、周期和错误；禁止依赖 HTTP、配置或 Provider，不维护市场、交易所或品种白名单。错误码到 HTTP 状态只在 `errorHTTPStatus` 一张表里声明，`NewError`/`WrapError` 据此取状态，调用点不得另传状态。
- 资产、数据、复权类型分别只在 Domain 的 `assetTypes`、`dataTypes`、`adjustments` 注册表声明；程序内固定引用使用对应 `Must...`，HTTP 参数、manifest、routing 等外部输入使用对应 `Parse...` 或 `ValidateInterval`，不得另建合法值清单。
- `gateway/internal/application/`：路由、查询、流生命周期、标的解析及 YAML 规则校验；源码不得出现具体 Provider 名称，不允许 Provider 特判。
- `gateway/internal/httpapi/`：参数解析、鉴权、限流、JSON/SSE；生产代码不得 import 具体适配器，variant 合法性从 Registry 的 manifest 派生集合查询。`routeDefinitions` 同时驱动路由注册、405 方法检查和内部 adapter 路由识别，不得另建路径清单。
- `gateway/internal/providers/`：Port、manifest、注册表和共享组件；`<name>/` 内封装该上游所有特殊行为；`remote/` 是三家 Python Provider 共用的内部 REST/SSE 客户端。Adapter 必须实现 `ValidateOperation`，启动时逐条核对 manifest operation。delivery 只允许 `rest/sse`，SSE 必须有 `QuoteStreamer`；capability `fields` 仅声明标准输出字段，Provider 扩展字段仍由各自响应白名单维护。
- `gateway/internal/config/`：Provider 凭据只在 `credentialDefinitions` 描述环境变量、Settings 字段和脱敏标记，加载、缺失检查与 `CredentialValues` 不得另建清单。
- `gateway/cmd/tapehub/`：唯一服务依赖组装入口，负责 embed 配置、通过 `providerRegistrations` 的单一名称/构造器表构造十家适配器和优雅停机，不得用位置索引关联 manifest。
- `gateway/internal/contract/` 与 `gateway/tools/contractgen/`：定义并生成 `adapter_v1` 规范化 manifest、JSON Schema、协议样本与纯 DTO，与 `tools/publicgen` 共用 `internal/artifact` 的写出与逐字节校验。生成制品只有 `gateway/contracts/adapter_v1/` 一份（Python 生成模型在 `adapters/common/`），必须经 `-check` 校验，注册时 `manifest_digest` 必填，不得手改生成文件或提供未验证服务通道。
- `gateway/contracts/public_v1/`、`gateway/internal/publiccontract/` 与 `gateway/internal/docgen/`：`api.json` 只声明公共请求示例，由严格加载器校验；响应与 SSE 帧的形状、必填与可空只在 `internal/publiccontract` 的 schema 定义中声明，带 JSON tag 的领域类型按反射生成，缺文案即生成失败，枚举取自 Domain 注册表，不得在 schema 之外另写响应字段清单。`tools/publicgen` 从实现导出 schema、词表与标的命名空间，必须经 `-check` 校验；校验库只被 `internal/schematest` 这类测试专用包引用，不得进入服务二进制；httpapi 测试按 `api.json` 发请求产出真实响应样本，归一易变字段并在写入夹具前过 schema。`tools/docgen` 只渲染这些机器制品、`routing.yaml` 与配置元数据，生成 `api.md`、`operations.md` 的受管区块，必须经 `-check` 校验；不得从 Markdown 反向提取契约。
- `adapters/`：`common/` 定义内部 DTO 和注册生命周期，`akshare/`、`baostock/`、`tqsdk/` 各自封装 SDK 调用、字段/单位/时间映射和运行态；环境变量在各 adapter 的 `environment.py` 用 `IntSetting`/`FloatSetting`/`TextSetting` 声明，默认值与说明只声明一次，`app.py` 只经声明读取；Python 侧不维护公共路由、分页或 manifest。
- `probes/`：只经公共 REST/SSE API 观察网关（黑盒），在本进程内按用例文件反射调用上游 SDK；只读取自身显式配置（进程环境 / `--env-file`），不读取任何 `.env` 或 `TAPEHUB_*` 部署凭据，不修改 gateway 与 adapters 的文件。其测试只经文件契约读取 `gateway/configs/instrument_rules.yaml` 与 `gateway/contracts/public_v1`，严格模型逐对象对照其中的响应 schema，假 TapeHub 的响应形状对照其中的真实响应样本，离线样例快照由其中的 `capabilities.json` 样本在测试时派生。完整示例唯一事实源为 `examples/demo.yaml`，`tools/docgen.py` 生成 `docs/probes.md` 的受管区块并经 `--check` 校验；示例测试直接加载源 YAML，loader 行为测试使用独立输入，不从 Markdown 反向提取契约。

## 能力与路由

- `gateway/configs/providers/<name>.yaml` 是能力与 operation 的事实来源，经 `go:embed` 进入二进制。
- `gateway/configs/instrument_rules.yaml` 是统一标的编码规则的唯一事实来源；市场、交易所、品种、格式和类型推导不得在 Domain 或 Provider 重复硬编码，Provider 仅保留自身能力和上游映射白名单。
- capability 用于目录和公共路由；catalog v1 可用 `exchanges: {MARKET: [...]}` 收窄交易所，未声明时继承公共命名空间。operation match 必须显式包含 data_type/market/asset_type/interval/adjust/variant，无意义维度用 null；选源与 adapter 的 operation 解析同时应用交易所约束。
- `gateway/configs/routing.yaml` 按三维声明完整回退链；auto 仅在选源阶段回退，执行失败不换源。
- 加载及注册时校验非法域值、delivery、标准 fields、capability/operation 双向覆盖、适配器 operation 与 SSE 实现、公共命名空间及交易所约束、重复、未知 Provider 引用和无路由能力，错误必须启动失败。远程 adapter 启动时只校验内部 DTO；Python 端实际实现由 adapter 的离线契约测试逐条核对 manifest operation，不得以跳过冒充通过。
- 直连 Provider 缺凭据时目录仍可见但 disabled；远程三家由 adapter 主动注册及心跳租约动态启用，TapeHub 不配置静态 adapter URL。override=false 始终禁用，override=true 不能绕过远程租约。TqSdk 凭据只注入 tqsdk adapter，adapter 缺凭据时数据请求返回 `PROVIDER_DISABLED`，执行阶段不换源。

## Provider 改动规则

1. 更新 manifest 能力及所有 operation 组合，并同步 `gateway/configs/routing.yaml`；operation 注册表必须同时驱动启动校验与运行时分派，不得另写一套名称分支。
2. 请求 mapper 显式传递所有相关上游参数，不依赖上游默认值。
3. 响应 mapper 缺失/NaN/Inf → null；缺时间戳等身份字段必须 loud 失败；扩展字段只经白名单。
4. 时间边界按上游口径转换，返回前统一北京时间并做闭区间复核；统一升序后分页。
5. 上游错误统一映射，限流单独处理；不得记录凭据、签名、私钥、完整订阅帧或完整行情响应。
6. 同步更新 `gateway/docs/providers/<name>.md`、对应 adapter 文档（如涉及）和离线单元/端到端测试。

## 并发与流

- 所有上游调用接受 `context.Context`；HTTP 客户端设置自身超时，Application 保留整体超时；长 SSE 使用建连上限与读看门狗，不套用 REST 总超时。
- Tiingo forex/crypto 各只创建一个共享 Runtime；订阅、快照、等待者、监听器和配额必须同步保护。
- 断连、停机必须显式通知；客户端断开释放引用；直连 Runtime 引用归零后 linger 退订，TqSdk linger 只在 adapter 侧管理。
- SSE quote 缓冲丢旧保新，status 不丢；响应头发出前的错误使用统一 JSON。远程内部 SSE heartbeat 只刷新读看门狗，不透传到 Application，公共心跳和空闲退订仍由 StreamService 负责；adapter 注册心跳只管理远程 Provider 租约，与 SSE 保活无关。

## Docker 与文档

- 所有镜像以仓库根目录为构建上下文，由 `gateway/Dockerfile` 与 `adapters/<name>/Dockerfile` 显式 COPY 所需目录；adapter 镜像随包携带 `gateway/contracts/adapter_v1`。镜像多阶段构建、非 root 运行，不复制 `.env`、私钥或测试产物。
- Compose 默认绑定回环地址；私钥只经 `./secrets:/run/secrets:ro` 注入。
- 代码注释、docstring、文档和 commit message 使用中文；注释简练，可引用文档，不复述文档内容。
- 每类事实只有一个明确的机器源，文档是可读发布形式；手写架构原则与说明仍以文档为准。文档只描述当前实现，不记录过程变化、日期、编号或提交哈希，不出现本机信息与预设路径。
- `api.md` 的契约枚举与取值范围只以表格列出；响应与 SSE 帧的字段表由 schema 渲染，不在散文中另列字段。`BEGIN/END GENERATED` 锚点内是生成内容，不得手改；锚点外的标题、散文和链接可自由维护，测试与文档生成不得解析它们来提取契约。
- 修改本文描述的命令、结构或规则时，同步更新本文。
