# AGENTS.md — TapeHub Agent 开发约束

本文件面向 AI Agent，不属于开发者项目文档；实现语义与开发流程以仓库内的正式文档为准。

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

质量命令与再生成流程统一经仓库根目录的 `justfile` 执行（需先安装 just），`just --list` 列出全部配方；CI 与本文只引用配方名，不在别处重复命令清单。

```bash
just check      # 三个组件的全部质量门禁，不含 race 测试
just gen        # 按依赖顺序重新生成全部生成物
just gen-check  # 只校验生成物与文档受管区块是否陈旧
```

各组件有单独的 `gateway-check`、`adapters-check`、`probes-check` 全量门禁，以及不含生成物陈旧检查的 `gateway-code-check`、`adapters-code-check`、`probes-code-check`，每个配方只用各自工具链；组件的 `-check` 聚合对应 `-code-check` 与 `-gen-check`。Python 组件以 Pyright basic 检查生产包，解释器取 `uv run` 置于 PATH 首位的项目环境，Pyright 配置不得用 `venvPath`/`venv` 固定环境路径，项目环境因此可以不在 `.venv`；三个组件都输出覆盖率但不设数值门槛。CI 的组件任务执行 `-code-check`（`probes` 另执行 `probes-test-min-deps`，以 pyproject 声明的最低 PyYAML 版本重跑测试），独立 generated 任务执行 `gen-check` 与 `test-without-docs`，分别报告代码质量、生成物与文档独立性。`gateway-fmt` 格式化，`gateway-test-race` 竞态检测（需要 CGO/C 编译器，CI 在 Ubuntu 执行）；`gateway-gen-contract`、`gateway-gen-public`、`gateway-gen-docs`、`adapters-gen`、`probes-gen` 是单个生成器的更新入口，`gateway-gen-check`、`adapters-gen-check`、`probes-gen-check` 是对应的陈旧检查，汇总为 `gen-check`。镜像构建、`docker compose config`、完整栈离线冒烟与 Markdown 链接检查（`lychee.toml`，只查仓库内相对链接）依赖本机不一定具备的工具，只存在于 `ci.yml`。

仓库根目录：

```bash
docker compose up --build -d
docker compose ps
docker compose down
```

生成区块与生成制品是否过期只由 `gen-check` 校验，`go test` 与 `pytest` 不读取 Markdown；`test-without-docs` 把工作树导出到临时目录、删除全部 Markdown 后重跑三个组件的测试来复核这一点，由 Go 标准库工具完成复制与命令编排，不进入 `check`。修改机器源或生成逻辑后先运行 `just gen` 更新受管区块，校验不会回写文档。

`adapters/` 与 `probes/` 的 `uv.lock` 以官方 PyPI 为源，默认源由各自 `pyproject.toml` 的 `[[tool.uv.index]]` 固定并覆盖本机配置，任何环境下运行 uv 都不会把本机镜像写进锁文件。uv 的下载地址取自锁文件，配置镜像并不改变下载来源；网络需要时，虚拟环境以 `just sync-mirror <镜像地址>` 从镜像填充，adapter 镜像以构建参数 `UV_INDEX` 指定下载源，两者都按锁文件的版本与哈希安装，之后的配方直接认可该环境。

测试必须零外网、零真实凭据、零 `.env` 依赖。上游使用 `httptest.Server` 与本地 WebSocket 模拟；不得为了测试调用付费真实接口。Go 各测试包经 `internal/testguard` 把默认 HTTP 传输限制为回环地址，该包只由 `_test.go` 空导入，不得进入服务依赖；adapters 根 `conftest.py` 拒绝外部 socket/DNS 并放行本地模拟服务，probes 的独立守卫继续拒绝包括回环在内的全部真实连接。race 环境不可用时如实报告，不得声称已执行。

Go 与 Python 的跨语言契约以 `gateway/contracts/adapter_v1/golden/` 下的共享夹具为准，两侧的契约测试各自对照同一份文件、互不启动对方进程，`go test` 不依赖 Python 环境；CI 的完整栈冒烟另行启动真实 Compose 进程，不属于共享夹具契约测试。`vocabulary`、`instrument_rules`、`operations`、`registration_session` 由 Go 测试写入，`protocol_result` 由 adapters 测试写入，`window` 是人工维护的真值表，`protocol.json` 由 contractgen 生成。确认契约变更无误后，用对应的 golden 配方（`gateway-golden-adapter`、`adapters-golden-protocol`）重新生成，随后另一侧必须对同一夹具通过；不得手改夹具去迁就不一致。更新模式在 `CI` 环境下直接失败，避免环境变量残留把比较变成回写。

公共 API 的请求示例在 `gateway/contracts/public_v1/api.json` 显式维护；真实响应示例是 `gateway/contracts/public_v1/examples/` 下的正式契约制品，与测试专用 golden 分开。httpapi 默认测试只采集、校验并比较示例，没有写入开关且不受 `UPDATE_GOLDEN` 影响；确认变更后先更新 schema，再用 `gateway-examples-public` 调用独立 `tools/publicexamples` 生成，入口在 `CI` 环境拒绝写入，全部样本通过同目录 schema 后才进入写出阶段。`internal/testenv` 为 httpapi 测试和该工具共享离线环境，不得 import httpapi 或进入服务依赖；`internal/publicsample` 只负责采集与校验，不依赖测试断言。公共响应示例进入 `api.md`，更新后必须再运行 `just gateway-gen-docs`。

`gateway-public-compat <base-sha>` 比较 Git 基线与工作树的 `public_v1`：响应 JSON Schema 以旧消费者接收新响应为兼容方向，新增可选字段、扩展枚举或允许类型属于兼容变化，删除字段、新增必填字段、收窄约束或无法证明兼容的变化必须失败；纯说明文案不参与判定。PR CI 以目标分支基线执行该配方，其他契约文件变化只列入人工审查清单，该门禁不能证明业务语义正确。

部署默认值与凭据注入由 `gateway/internal/config/deployment_test.go` 对照根 `compose.yaml` 和 `.env.example` 复核：声明表里的每个变量都必须在 `tapehub.environment` 中显式声明并进入网关容器，compose 注入的每个变量都必须有声明，该文件同时核对 Compose 栈的形状；加载器只读取声明表里的变量，由同目录的测试保证。运维文档的环境变量表由 `tools/docgen` 从同一张声明表生成。adapters 的环境变量在各 adapter 的 `environment.py` 声明，构造函数与 Runtime 不另存默认值，未给出的参数回落到声明；`tools/docgen.py` 据此生成三家 Provider 文档的配置表与事实表（事实表直接读模块常量，模块级数值常量必须全部登记，未登记即生成失败），并生成 `protocol.md` 的错误码对照、帧表、协议参数表与样本，均经 `--check` 校验。`test_deployment.py` 以声明的默认值复核同一组文件，经 YAML 结构化解析拒绝 compose 注入未声明的变量。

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
- `gateway/internal/config/`：Provider 凭据只在 `credentialDefinitions` 描述环境变量、Settings 字段和脱敏标记，加载、缺失检查与 `CredentialValues` 不得另建清单。其余环境变量只在 `settingDefinitions` 声明名称、说明、读取与部署形态，加载、部署默认值与运维文档环境变量表都由它派生，不得另建清单。
- `gateway/cmd/tapehub/`：唯一服务依赖组装入口，负责 embed 配置、通过 `providerRegistrations` 的单一名称/构造器表构造十家适配器和优雅停机，不得用位置索引关联 manifest。
- `gateway/internal/contract/` 与 `gateway/tools/contractgen/`：定义并生成 `adapter_v1` 规范化 manifest、JSON Schema、词表 `vocabulary.json`、协议样本与纯 DTO，与 `tools/publicgen` 共用 `internal/artifact` 的写出与逐字节校验。adapter 可返回的受控错误码与内部 SSE 的事件、状态只在 `internal/contract` 的一张声明表里出现：`providers/remote` 的接受规则、`golden/protocol.json` 的 `errors` 样本、adapters 的契约测试和 `protocol.md` 的错误码对照与帧表都由它派生，HTTP 状态只查 Domain 的映射；`remote` 只为受控码准备转述消息，是否接受不以 `remote` 为准，两侧不得另建错误码清单。网关与 adapter 共同遵守的协议时限与上限同样只在 `internal/contract` 声明：`remote` 的实现常量直接引用，词表的 `parameters` 由声明表派生，两侧测试各自把本侧实现与它逐项比对，`protocol.md` 的参数表由词表渲染。共享契约制品只保存在 `gateway/contracts/adapter_v1/`，Go 生成模型位于 `gateway/internal/providers/remote/zz_generated_models.go`，Python 生成模型位于 `adapters/common/src/tapehub_adapter_common/zz_generated_models.py`；必须经 `-check` 校验，注册时 `manifest_digest` 必填，不得手改生成文件或提供未验证服务通道。
- `gateway/contracts/public_v1/`、`gateway/internal/publiccontract/` 与 `gateway/internal/docgen/`：`api.json` 只声明公共请求示例，由严格加载器校验；响应与 SSE 帧的形状、必填与可空只在 `internal/publiccontract` 的 schema 定义中声明，带 JSON tag 的领域类型按反射生成，缺文案即生成失败，枚举取自 Domain 注册表，不得在 schema 之外另写响应字段清单。`tools/publicgen` 从实现导出 schema、词表与标的命名空间，必须经 `-check` 校验；`internal/schemacheck` 提供离线错误返回式校验核心，只供 `internal/schematest`、公共示例采集与生成工具使用，校验库不得进入服务二进制；httpapi 测试按 `api.json` 发请求比较真实响应示例，只有独立生成工具才归一易变字段并写入 `examples/`，全部样本写入前必须过 schema。`tools/publicdiff` 只比较契约目录，不参与服务运行；响应 schema 兼容性判断对未知结构 fail closed。`tools/docgen` 只渲染这些机器制品、`routing.yaml`、各 Provider manifest 与配置元数据，生成 `api.md`、`operations.md` 的受管区块，以及每份 `docs/providers/<name>.md` 的能力声明与历史覆盖表（新增 manifest 必须同时补上文档锚点），必须经 `-check` 校验；不得从 Markdown 反向提取契约。直连 Provider 经 `<name>/documented.go` 的 `DocumentedFacts` 发布实现上限、映射与白名单，取值直接引用实现里的声明，由 `tools/docgen` 渲染成各 Provider 文档的事实表。
- `adapters/`：`common/` 定义内部 DTO 和注册生命周期，`akshare/`、`baostock/`、`tqsdk/` 各自封装 SDK 调用、字段/单位/时间映射和运行态；环境变量在各 adapter 的 `environment.py` 用 `IntSetting`/`FloatSetting`/`TextSetting` 声明，默认值与说明只声明一次，`app.py` 只经声明读取，构造函数与 Runtime 不另存默认值；发布到文档的上限、映射与白名单登记在 `tools/docgen.py` 的事实表，模块级数值常量必须全部登记；Python 侧不维护公共路由、分页或 manifest，受控错误、流帧与 adapter 一侧实现的协议参数同 `adapter_v1/vocabulary.json` 做双向穷尽比对。
- `probes/`：只经公共 REST/SSE API 观察网关（黑盒），在本进程内按用例文件反射调用上游 SDK；只读取自身显式配置（进程环境 / `--env-file`），不读取任何 `.env` 或 `TAPEHUB_*` 部署凭据，不修改 gateway 与 adapters 的文件。其测试只经文件契约读取 `gateway/configs/instrument_rules.yaml` 与 `gateway/contracts/public_v1`，严格模型逐对象对照其中的响应 schema，假 TapeHub 的响应形状对照其中的真实响应样本，离线样例快照由其中的 `examples/capabilities.json` 公开示例在测试时派生。完整示例唯一事实源为 `examples/demo.yaml`，探针文件格式的字段表唯一事实源为 `schema.py` 的模型（说明文字写在 `Field(description=...)`，缺文案即生成失败），运行期上限表直接读取实现常量，`tools/docgen.py` 据此生成 `docs/probes.md` 的受管区块并经 `--check` 校验；真实运行手册独立维护在 `docs/runbook.md`。示例测试直接加载源 YAML，loader 行为测试使用独立输入，不从 Markdown 反向提取契约。

## 能力与路由

- `gateway/configs/providers/<name>.yaml` 是能力与 operation 的事实来源，经 `go:embed` 进入二进制。
- `gateway/configs/instrument_rules.yaml` 是统一标的编码规则的唯一事实来源；市场、交易所、品种、格式和类型推导不得在 Domain 或 Provider 重复硬编码，Provider 仅保留自身能力和上游映射白名单。
- capability 用于目录和公共路由；catalog v1 可用 `exchanges: {MARKET: [...]}` 收窄交易所，未声明时继承公共命名空间。operation match 必须显式包含 data_type/market/asset_type/interval/adjust/variant，无意义维度用 null；选源与 adapter 的 operation 解析同时应用交易所约束。
- `gateway/configs/routing.yaml` 按三维声明完整回退链；auto 仅在选源阶段回退，执行失败不换源。
- 加载及注册时校验非法域值、delivery、标准 fields、capability/operation 双向覆盖、适配器 operation 与 SSE 实现、公共命名空间及交易所约束、重复、未知 Provider 引用和无路由能力，错误必须启动失败。远程 adapter 启动时只校验内部 DTO；Python 端实际实现由 adapter 的离线契约测试逐条核对 manifest operation，不得以跳过冒充通过。
- 直连 Provider 缺凭据时目录仍可见且默认 disabled，override=true 可显式启用但不能伪造运行前提；远程三家由 adapter 主动注册及心跳租约动态启用，TapeHub 不配置静态 adapter URL。override=false 始终禁用，override=true 不能绕过远程租约。TqSdk 凭据只注入 tqsdk adapter，adapter 缺凭据时数据请求返回 `PROVIDER_DISABLED`，执行阶段不换源。

## Provider 改动规则

1. 更新 manifest 能力及所有 operation 组合，并同步 `gateway/configs/routing.yaml`；operation 注册表必须同时驱动启动校验与运行时分派，不得另写一套名称分支。
2. 请求 mapper 显式传递所有相关上游参数，不依赖上游默认值。
3. 响应 mapper 缺失/NaN/Inf → null；缺时间戳等身份字段必须 loud 失败；扩展字段只经声明的白名单，网关或 adapter 计算后注入的字段同样以共享常量声明（如 `providers.SnapshotAgeExtension`）并随事实表发布，不在 mapper 里写字面量。
4. 时间边界按上游口径转换，返回前统一北京时间并做闭区间复核；统一升序后分页。
5. 上游错误统一映射，限流单独处理；不得记录凭据、签名、私钥、完整订阅帧或完整行情响应。
6. 同步更新 `gateway/docs/providers/<name>.md`、对应 adapter 文档（如涉及）和离线单元/端到端测试：能力声明与历史覆盖表由 `just gateway-gen-docs` 重新生成，新增或调整上限、映射、白名单时同步 `DocumentedFacts` 或 adapters 的事实表。

## 并发与流

- 所有上游调用接受 `context.Context`；HTTP 客户端设置自身超时，Application 保留整体超时；长 SSE 使用建连上限与读看门狗，不套用 REST 总超时。
- Tiingo forex/crypto 各只创建一个共享 Runtime；订阅、快照、等待者、监听器和配额必须同步保护。
- 断连、停机必须显式通知；客户端断开释放引用；直连 Runtime 引用归零后 linger 退订，TqSdk linger 只在 adapter 侧管理。
- SSE quote 缓冲丢旧保新，status 不丢；响应头发出前的错误使用统一 JSON。远程内部 SSE heartbeat 只刷新读看门狗，不透传到 Application，公共心跳和空闲退订仍由 StreamService 负责；adapter 注册心跳只管理远程 Provider 租约，与 SSE 保活无关。

## Docker 与文档

- 所有镜像以仓库根目录为构建上下文，由 `gateway/Dockerfile` 与 `adapters/<name>/Dockerfile` 显式 COPY 所需目录；adapter 镜像随包携带 `gateway/contracts/adapter_v1`。镜像多阶段构建、非 root 运行，不复制 `.env`、私钥或测试产物。
- 镜像的依赖下载源不在 Dockerfile 里写死：网关的 `GOPROXY` 与 adapter 的 `UV_INDEX` 是构建参数，Dockerfile 内默认官方源，`compose.yaml` 从同名环境变量转发，`.env.example` 给出注释掉的示例；本机在 `.env` 中换成镜像，CI 保持官方源。换源只影响下载来源，依赖的版本与哈希仍由 `go.mod`、`go.sum` 与 `uv.lock` 约束。
- Compose 默认绑定回环地址；私钥只经 `./secrets:/run/secrets:ro` 注入。
- 代码注释、docstring、文档和 commit message 使用中文；注释简练，可引用文档，不复述文档内容。
- 每类事实只有一个明确的机器源，文档是可读发布形式；手写架构原则与说明仍以文档为准。文档只描述当前实现，不记录过程变化、日期、编号或提交哈希，不出现本机信息与预设路径。
- 锚点外的散文只写行为、原因与上游观察；取值以生成表为准，不在散文里复述可由机器推导的数值、映射与白名单，需要引用时指向对应的表或环境变量名。
- 根目录 `justfile` 是质量命令与再生成顺序的唯一可执行来源，只做薄封装，不改变三个组件工具链彼此隔离；Windows 配方使用 `cmd.exe`，其他平台使用 just 默认 shell，格式检查、Git 归档、临时文件与环境变量等 shell 专用操作由对应组件的 Go/Python 标准库工具承担，不要求 Bash、tar、sed 或 find。镜像构建、`docker compose config`、完整栈离线冒烟与 Markdown 链接检查依赖本机不一定具备的工具，只存在于 `ci.yml`。
- `api.md` 的契约枚举与取值范围只以表格列出；响应与 SSE 帧的字段表由 schema 渲染，不在散文中另列字段。`BEGIN/END GENERATED` 锚点内是生成内容，不得手改；锚点外的标题、散文和链接可自由维护，测试与文档生成不得解析它们来提取契约。每个锚点都必须有对应的生成器：生成器停用某个区块时一并删除锚点，陈旧检查会拒绝没有生成器的锚点。
- 修改本文描述的命令、结构或规则时，同步更新本文。
