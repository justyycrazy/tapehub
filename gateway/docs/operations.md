# 运维与配置

本文是 TapeHub 运行配置的可读说明与入口。凭据、环境变量默认值和内置回退链的 `BEGIN/END GENERATED` 区块由 `tools/docgen` 从实现与内嵌配置生成，其余内容为手写运维说明。API 语义见 [api.md](api.md)，Provider 细节见 [providers/](providers/)。

## 运行方式

### Docker Compose（推荐）

```bash
cp .env.example .env
docker compose pull
docker compose up --no-build -d
docker compose ps
docker compose logs -f tapehub
docker compose down
```

正式 Compose 默认只拉取 GHCR 的同版本 `linux/amd64` 镜像，不包含 `build`；将 `TAPEHUB_IMAGE_REGISTRY` 设为 `docker.io/justyycrazy` 可改用 Docker Hub，两个仓库的同版本镜像具有相同的 OCI digest 和 image ID。从源码构建时改用 `docker compose -f compose.yaml -f compose.dev.yaml up --build -d`；开发覆盖层中的四个镜像都以仓库根目录为构建上下文，由对应 Dockerfile 显式 COPY 所需内容。`.dockerignore` 只缩小构建上下文，不决定镜像内容。网关镜像采用多阶段构建：Go Alpine 编译静态二进制，运行阶段使用 Alpine、CA certificates 和 tzdata，以非 root 用户运行。四个镜像均在 `/licenses/` 携带项目许可证和可提取的第三方许可证/notice。`/health` 同时用于 Dockerfile 与 Compose 健康检查。

Compose 默认发布 `${TAPEHUB_BIND_HOST:-127.0.0.1}:${TAPEHUB_PORT:-8000}`。对外暴露前必须配置入站 API Key 或置于可信网络。容器收到 SIGTERM 后先向 SSE 客户端发送 `stream_closed`（reason=`server_shutdown`），等待 `http.Server.Shutdown` 完成在途请求排空后才关闭 Provider Runtime；排空超过固定的 `ShutdownTimeout`（不可配置）则强制关闭剩余连接；第一次信号后立即恢复后续信号的默认行为，第二次 Ctrl-C/SIGTERM 可强制退出。Compose 的 `stop_grace_period` 大于该排空时限。

### 本机 Go

在 `gateway/` 下执行：

```bash
go run ./cmd/tapehub
```

程序只读取环境变量，不自动加载 `.env`。上述最小启动命令不依赖 shell；POSIX shell 也可执行 `set -a; source ../.env; set +a` 后启动，其他 shell 按各自语法设置环境变量即可。默认监听 `127.0.0.1:8000`，容器镜像默认 `:8000`。

## Provider 启用与动态注册

七家直连 Provider 的凭据全部非空（去除首尾空白）才启用：

<!-- BEGIN GENERATED: provider-credentials -->
| Provider | 必需变量 |
| --- | --- |
| alphafeed | `TAPEHUB_ALPHAFEED_API_KEY` |
| futunn | `TAPEHUB_FUTUNN_APP_KEY`、`TAPEHUB_FUTUNN_PRIVATE_KEY_PATH` |
| ths | `TAPEHUB_THS_API_KEY` |
| tickflow | `TAPEHUB_TICKFLOW_API_KEY` |
| tiingo | `TAPEHUB_TIINGO_API_KEY` |
| tushare | `TAPEHUB_TUSHARE_TOKEN` |
| twelvedata | `TAPEHUB_TWELVEDATA_API_KEY` |
<!-- END GENERATED: provider-credentials -->

凭据缺失不阻止启动：能力目录默认保留 `enabled=false`，auto 路由跳过，显式请求返回 `PROVIDER_DISABLED` 并列出缺失变量；`override=true` 可改变目录启用状态，但不会补齐运行前提。上述 Provider 凭据统一由 `internal/config` 的 `credentialDefinitions` 描述，环境变量加载、缺失检查和日志脱敏值收集共用该表；私钥路径是必需配置但不作为秘密值收集。

`TAPEHUB_PROVIDER_ENABLED_OVERRIDES` 是 JSON 对象，例如 `{"ths":false,"tiingo":true}`。`false` 始终禁用；直连 Provider 的 `true` 不会伪造凭据，远程 Provider 的 `true` 也不能绕过注册租约。实际请求仍可能返回 `PROVIDER_NOT_IMPLEMENTED`。启用覆盖和 `TAPEHUB_PROVIDER_CONCURRENCY_LIMITS` 中的 Provider 名称都会在 Registry 启动组装时校验，未知名称直接启动失败。

### Python 远程 Provider

AkShare、Baostock、TqSdk 分别由独立的 `tapehub-akshare-adapter`、`tapehub-baostock-adapter`、`tapehub-tqsdk-adapter` 提供。TapeHub 不配置或保存静态 adapter URL；三个 Provider 启动时均在目录中显示 `enabled=false`、`runtime_status=unregistered`。

adapter 配置 `TAPEHUB_GATEWAY_URL` 后在后台注册并续租；注册、租约、实例冲突与重试规则见[adapter 协议文档](../../adapters/docs/protocol.md)，目录中的 `runtime_status`、`contract_status` 与对应错误码见 [api.md](api.md)。运维要点：

- 注册和心跳使用 `TAPEHUB_ADAPTER_REGISTRATION_TOKEN` 对应的 `X-Adapter-Token`，与公共 `X-Api-Key` 完全独立。令牌为空时注册端点返回 503，adapter 保持运行并退避重试。
- `TAPEHUB_ADAPTER_HEARTBEAT_INTERVAL_SECONDS` 与 `TAPEHUB_ADAPTER_LEASE_SECONDS` 决定心跳与租约时长，租约必须大于心跳间隔。
- TapeHub 反向请求的 `/health` 只验证 HTTP 进程活性，不登录 SDK、不访问上游，不能证明同步 SDK 线程或行情上游正常；adapter 侧的 REST/SSE 超时、有界并发与 Runtime 恢复机制见协议文档。

正式 Compose 拉取同版本网关与三个 adapter 镜像，开发覆盖层从仓库根目录构建它们；adapter 镜像随包携带 `gateway/contracts/adapter_v1` 的生成制品。adapter 仅支持随栈部署：随 Compose 栈启动并接入同栈网关，不独立运行，也不接入其他 TapeHub。其 `TAPEHUB_GATEWAY_URL` 由 Compose 固定为 `http://tapehub:8000`，上报地址固定为 `http://tapehub-<name>-adapter:8000`，均不能经 `.env` 覆盖。使用 adapter 时需在 `.env` 启用同名 profile，例如 `COMPOSE_PROFILES=akshare,baostock,tqsdk`，并为 TapeHub 和 adapter 配置同一个注册令牌。adapter 不发布宿主机端口，TapeHub 不对可选 adapter 设置硬启动依赖。

`TAPEHUB_TQSDK_AUTH_USER`、`TAPEHUB_TQSDK_AUTH_PASSWORD` 及 TqSdk Runtime 参数只注入 `tapehub-tqsdk-adapter`，TapeHub 不读取或保存这些凭据。已注册 adapter 缺 TqSdk 凭据时仍显示 ready，数据请求由 adapter 返回 409 `PROVIDER_DISABLED`，执行失败不触发换源。

TqSdk shared 模式额外提供 `POST /internal/v1/quotes/stream` 内部 SSE，其协议、linger、队列、保活与重连参数以[adapter 协议文档](../../adapters/docs/protocol.md)与 [TqSdk adapter 运行说明](../../adapters/docs/providers/tqsdk.md)为准，`.env.example` 列出全部变量；digest 未验证期间对应 Provider 保持禁用。内部 SSE 不使用 REST 客户端总超时：首次建连/响应头仍受 `TAPEHUB_UPSTREAM_TIMEOUT_SECONDS` 约束，运行期由读看门狗与指数退避重连保护。内部 SSE heartbeat 与注册心跳是两套独立机制：前者只维持数据流，不透传到公共流，也不重置公共空闲计时。

Futu 私钥必须是与 AppKey 公钥配对的未加密 PEM，支持 Ed25519、PKCS#1/PKCS#8 RSA。Docker 将宿主机 `secrets/futunn_private_key.pem` 映射为容器内 `/run/secrets/futunn_private_key.pem`，Compose 自动使用后者。禁止把私钥提交到仓库、写入镜像或日志。

## 环境变量

<!-- BEGIN GENERATED: environment-defaults -->
| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `TAPEHUB_ADAPTER_HEARTBEAT_INTERVAL_SECONDS` | `5` | 注册响应下发的心跳间隔 |
| `TAPEHUB_ADAPTER_LEASE_SECONDS` | `15` | 心跳租约时长，必须大于心跳间隔 |
| `TAPEHUB_ADAPTER_REGISTRATION_TOKEN` | 空 | adapter 注册共享令牌；空时禁止注册 |
| `TAPEHUB_API_KEYS` | `[]` | JSON 字符串数组；非空启用 `X-Api-Key`，拒绝 null、空白及重复元素 |
| `TAPEHUB_CLIENT_RATE_LIMIT_PER_MINUTE` | `0` | 每身份固定 60 秒窗口上限，0 关闭 |
| `TAPEHUB_DEPLOYMENT_MODE` | `single` | 仅接受 `single` |
| `TAPEHUB_HTTP_ADDR` | `127.0.0.1:8000` | HTTP 监听地址；镜像内默认 `:8000` |
| `TAPEHUB_MAX_LIMIT` | `5000` | 统一分页最大 limit |
| `TAPEHUB_PROVIDER_CONCURRENCY_LIMITS` | `{}` | 按 Provider 分组上限 JSON 对象；拒绝 null；非空时全局上限失效，未列出的 Provider 默认 4 |
| `TAPEHUB_PROVIDER_ENABLED_OVERRIDES` | `{}` | Provider 启用覆盖 JSON 对象；拒绝 null |
| `TAPEHUB_ROUTING_CONFIG_PATH` | 空 | 外部路由 YAML 路径，整体替换内置路由 |
| `TAPEHUB_STREAM_FIRST_STATUS_TIMEOUT_SECONDS` | `30` | `StreamService` 统一约束 Tiingo/Twelve Data/TqSdk 公共冷流首个 `subscribed`，超时以 `stream_closed/quote_not_ready` 结束；心跳不延期，不影响已建立流的 idle 规则 |
| `TAPEHUB_STREAM_HEARTBEAT_SECONDS` | `15` | SSE 心跳间隔 |
| `TAPEHUB_STREAM_IDLE_TIMEOUT_SECONDS` | `300` | 无行情事件后的本地退订时间 |
| `TAPEHUB_STREAM_MAX_CLIENTS` | `8` | SSE 并发客户端上限 |
| `TAPEHUB_STREAM_QUEUE_SIZE` | `64` | 每客户端 quote 与 status 各自的缓冲上限；status 挤满后流受控终止 |
| `TAPEHUB_TIINGO_FIRST_SNAPSHOT_TIMEOUT` | `5` | Tiingo 冷订阅首包秒数 |
| `TAPEHUB_TIINGO_SUBSCRIPTION_LIMIT` | `8` | forex/crypto 各自并发 symbol 软上限 |
| `TAPEHUB_TWELVEDATA_FIRST_SNAPSHOT_TIMEOUT` | `5` | Twelve Data 冷订阅首包秒数 |
| `TAPEHUB_TWELVEDATA_SUBSCRIPTION_LIMIT` | `8` | forex/crypto WS 活跃订阅 symbol 软上限 |
| `TAPEHUB_UPSTREAM_CONCURRENCY_LIMIT` | `40` | 网关侧在飞上游调用全局上限，满时快速返回 429 `CONCURRENCY_LIMIT` 不排队 |
| `TAPEHUB_UPSTREAM_TIMEOUT_SECONDS` | `30` | bars/quotes 应用层总超时，同时是直连 Provider HTTP 客户端与远程 REST 的单请求超时、内部 SSE 首次建连/响应头上限；Baostock 宽分钟窗口可调到 120，并同步调大 baostock adapter 的 `TAPEHUB_BAOSTOCK_CALL_TIMEOUT_SECONDS` |
<!-- END GENERATED: environment-defaults -->

所有秒数配置必须是有限正数，并能转换为正的 `time.Duration`；NaN、Inf、下溢为 0 或超出 Duration 范围均会在启动时拒绝。

Compose 另识别 `TAPEHUB_BIND_HOST` 和 `TAPEHUB_PORT`，它们只控制宿主机发布地址。`TAPEHUB_IMAGE_REGISTRY` 与 `TAPEHUB_IMAGE_TAG` 同时决定四个发布镜像，默认命名空间为 `ghcr.io/justyycrazy`，可整套切换为 `docker.io/justyycrazy`；不得为不同服务单独选择 registry 或版本。服务 `/health.version` 来自构建时的 `version.txt`，遗留的 `TAPEHUB_VERSION` 环境变量不会覆盖它。公共路由、`/health.api_version` 与能力目录 `meta.catalog_version` 统一使用 `configs.PublicAPIVersion`；不提供 `TAPEHUB_API_VERSION` 或 `TAPEHUB_CATALOG_VERSION` 环境覆盖。

开发覆盖层中的 Go 镜像构建参数 `GOPROXY` 默认 `https://proxy.golang.org,direct`，adapter 镜像构建参数 `UV_INDEX` 默认 `https://pypi.org/simple`，两者都取自同名环境变量，网络环境需要时在 `.env` 中换成镜像，例如 `GOPROXY=https://goproxy.cn,direct`，也可以只在单次构建时前置为环境变量。它们只改变下载来源，依赖的版本与哈希仍分别取自 `go.mod`、`go.sum` 与 `uv.lock`。整套升级、回滚和发布验收见[发布文档](release.md)。

## Provider 装配与一致性校验

`cmd/tapehub` 的 `providerRegistrations` 是 Provider 名称与构造器的唯一装配表。加载 manifest、核对名称和构造 adapter 共用同一注册项；内嵌 manifest 与注册项的一一对应由离线测试保证。

manifest 加载时统一校验 Domain 的资产类型、数据类型、复权类型和周期，并展开 capability 的 market/asset/variant/interval/adjust 组合，检查 capability 与 operation 双向覆盖。catalog v1 可用 `exchanges: {MARKET: [...]}` 收窄交易所，未声明时继承公共命名空间；加载和注册时复核 market 引用、空列表、重复值及 exchange + asset_type 合法性，选源与 adapter 的 operation 解析共用该约束。delivery 只允许 `rest/sse`，每个 capability 必须包含 `rest`，SSE 仅限 quotes；Registry 同时检查 SSE 声明必须具有 `QuoteStreamer` 实现。capability `fields` 只声明标准输出字段并检查必填项、未知值和重复项，Provider 扩展字段继续由各自的响应白名单维护。

Registry 调用每个 adapter 的 `ValidateOperation` 核对完整 operation 及其执行映射，同时检查 Provider manifest/routing 的 market + asset_type 是否属于 `instrument_rules.yaml` 的公共命名空间。Futunn、Tiingo、Tushare 和 THS 的 operation 注册表同时驱动启动校验与请求分派。远程 adapter 只验证内部 DTO 和 operation 非空，Python 端实现仍由 adapter 契约及其离线测试负责。

HTTP variant 白名单由 Registry 从 default variant、按资产覆盖、capability 和 operation 汇总，不单独维护。Provider 的上游周期、复权、交易所和 Symbol 映射仍封装在各自适配器中，由离线请求构造测试覆盖，不并入公共 Domain。HTTP 路由由 `routeDefinitions` 统一驱动注册、405 方法检查和内部 adapter 路由识别。

普通环境变量只在 `settingDefinitions` 声明名称、说明、读取方式与部署形态，Provider 凭据只在 `credentialDefinitions` 声明；配置加载器只读取这些声明，未声明的进程环境变量不会进入设置。凭据、默认值和回退链区块与 Go 默认配置、Compose 注入保持一致；生成与校验入口由根 `justfile` 的对应配方维护。

CI 在同一次检出内按工具链执行：`gateway`、`adapters`、`probes` 各自运行 `justfile` 里对应的检查配方（`probes` 另以声明的最低依赖版本重跑测试），`generated` 校验生成物、发布版本、工作流语法和测试的无文档边界，`docs` 检查相对链接，`security` 扫描仓库依赖，`images` 构建并扫描四个开发镜像，再验证正式/开发 Compose 以及完整栈版本、adapter 注册和网关重启恢复。Release 工作流在 tag 上复用这些质量与冒烟边界，将同一批已验收镜像发布到 GHCR 和 Docker Hub，并在全新 runner 中复核两个仓库的 digest 与 image ID 后创建 GitHub Release；详见[发布文档](release.md)。

## 自定义路由

内置 `configs/routing.yaml` 在编译时嵌入二进制。设置 `TAPEHUB_ROUTING_CONFIG_PATH` 可整体替换，不做合并。Compose 已转发同名变量；Docker 使用外部文件时仍需自行增加只读挂载，并把变量指向容器路径。

每条路由显式声明三维 match 与完整 order。启动时校验未知 Provider、重复/空路由、Provider 未声明的组合和能力缺少路由，任何错误都启动失败。routing 的 `match.data_type`、`match.asset_type` 统一经过 Domain 校验，公共命名空间不合法的 market + asset_type 同样启动失败。

### 内置回退链

下表由 `tools/docgen` 从 `configs/routing.yaml` 生成并经 `-check` 复核；Provider 文档只链接本表，不重复维护回退链。

<!-- BEGIN GENERATED: routing-defaults -->
| data_type | market | asset_type | order |
| --- | --- | --- | --- |
| bars | CN | stock | baostock, ths, alphafeed, tickflow, tushare, futunn, akshare |
| bars | CN | index | baostock, ths, alphafeed, tickflow, tushare, futunn, akshare |
| bars | CN | etf | baostock, ths, alphafeed, tickflow, tushare, futunn, akshare |
| bars | CN | contract | tqsdk, ths, tushare |
| bars | CN | continuous | tqsdk, tushare |
| bars | CN | weighted-index | tqsdk |
| bars | CN | commodity-option | tqsdk, ths, tushare |
| bars | CN | index-option | tqsdk, ths, tushare |
| bars | CN | etf-option | tqsdk, ths, tushare |
| bars | HK | stock | futunn, alphafeed, tickflow |
| bars | HK | etf | futunn |
| bars | US | stock | futunn, alphafeed, tickflow, twelvedata |
| bars | US | etf | futunn, alphafeed, tickflow, twelvedata |
| bars | GLOBAL | forex | twelvedata, tiingo |
| bars | GLOBAL | crypto | twelvedata, tiingo |
| quotes | CN | stock | ths, alphafeed, tickflow, futunn |
| quotes | CN | index | ths, alphafeed, tickflow, futunn |
| quotes | CN | etf | ths, alphafeed, tickflow, futunn |
| quotes | CN | contract | tqsdk |
| quotes | CN | continuous | tqsdk |
| quotes | CN | weighted-index | tqsdk |
| quotes | CN | commodity-option | tqsdk, ths |
| quotes | CN | index-option | tqsdk, ths |
| quotes | CN | etf-option | tqsdk, ths |
| quotes | HK | stock | futunn, alphafeed, tickflow |
| quotes | HK | etf | futunn |
| quotes | US | stock | futunn, alphafeed, tickflow |
| quotes | US | etf | futunn, alphafeed, tickflow |
| quotes | GLOBAL | forex | twelvedata, tiingo |
| quotes | GLOBAL | crypto | twelvedata, tiingo |
<!-- END GENERATED: routing-defaults -->

## 标的解析规则

内置 `configs/instrument_rules.yaml` 在编译时嵌入二进制，是统一标准码的命名空间、编码格式、品种归属和资产类型推导的唯一事实来源。规则文件的 `version` 必须为 1；`standard_instruments` 声明 market/exchange/asset_type 组合，`aliases` 声明别名及 symbol 形状，`cn_security` 声明市场、symbol 正则和号段，`cn_futures`、`cn_options` 声明衍生品正则、类型和品种清单，`hk_stock`、`us_stock` 声明市场、默认类型和识别参数；`forex` 声明货币对正则、命名空间、币种约束及 base/quote 去重，`crypto` 声明自身的货币对正则与命名空间，不接受币种清单配置。Go 只保留三段式词法、正则编译、候选生成和通用校验算法，不在 Domain 另存市场、交易所或品种白名单。

三段式标准码的拼接统一由 Domain 的 `FormatInstrumentCode` 负责，`Instrument.Code()` 与候选生成共用该入口。资产、数据、复权类型分别只在 Domain 的 `assetTypes`、`dataTypes`、`adjustments` 注册表声明：程序内固定引用使用对应的 `Must...`，HTTP 参数和 YAML 等外部输入使用对应的 `Parse...`。周期统一使用 `ValidateInterval`，日内判断由周期结构推导。Provider manifest 的 capability、operation、default variant override 以及 routing match 均在启动加载时经过同一校验，未知域值会启动失败。

启动时严格解析并编译规则，未知字段、错误版本、无效正则、重复号段、非法候选、跨配置不一致或品种配置错误均导致启动失败；请求期间不重复读盘或编译正则。货币对的 base/quote 由同一 YAML 正则捕获，经 Application 校验后随标准标的传递，Provider 不另设拆码规则。

标准码组合、期货品种清单及期权专属补充表是入口校验的强制事实源，非法组合、未收录品种或非法月份都会被拒绝，规则见 [api.md](api.md#instrument)；新品种上市后必须及时维护清单。

不提供外部覆盖路径或热更新：修改规则后需重新构建并发布二进制，清单维护属于发布与运维责任。

## 安全纪律

- 凭据仅经环境变量和私钥文件注入；`.env`、`secrets/*`、`*.pem` 均不提交。
- 日志不记录 API Key、AppKey、签名、私钥、完整行情响应或 WS 订阅帧。
- 上游异常和 HTTP 错误正文不穿透 API；公共错误 details 只保留状态码、业务码及经过脱敏截断的受控业务消息。5xx 诊断日志带 request_id、provider、数据类型、标的和脱敏截断 Cause；常规 `/health` 200 访问日志抑制。
- 默认无入站鉴权是可信网络/回环部署的边界，不应直接暴露公网；公网部署和私密漏洞报告见[安全政策](../../SECURITY.md)。
- `/health` 无鉴权且不调用上游；公共业务端点使用 API Keys，TapeHub 的 adapter 注册端点使用独立注册令牌。三个 adapter 的 `/health` 同样不登录 SDK、不访问上游。
- 三个 adapter 不配置宿主机 `ports`，数据端点不实现内部 API Key；只有 adapter → TapeHub 的注册、心跳和注销要求 `X-Adapter-Token`。TqSdk 账户仅存在于 tqsdk 容器环境，绝不进入内部 RPC。
- 限流计数是单进程内存状态，不跨实例共享。

## 测试

质量门禁在仓库根目录执行 `just gateway-check`；竞态检测与公开示例更新流程见 [gateway/README.md](../README.md)，其余再生成顺序由根 `justfile` 维护。

所有测试使用 `httptest` 和本地 WS 服务，不访问真实上游，不读取真实 `.env`。race 需要 CGO 和 C 编译器；GitHub Actions 在 Ubuntu 上执行完整 race 门禁。
