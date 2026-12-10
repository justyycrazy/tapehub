# AkShare（akshare）

AkShare 是 Python 公开数据聚合库，由 `tapehub-akshare-adapter` 单进程容器承载。TapeHub 不导入 Python SDK；Go `remote.Adapter` 调用内部 REST，Python 完成上游代码、字段、单位和时区转换，Go 再做闭区间复核、排序分页与公共响应。

## 启用与交付

- adapter 向 TapeHub 注册且心跳租约有效时启用；Compose 同时启用 `akshare` profile 和配置共享注册令牌，TapeHub 不配置 adapter URL。
- 无上游凭据，服务只有一个 Uvicorn worker；在飞上限见 adapter 运行说明的配置表。
- 只声明 bars，不支持 quotes/SSE。variant 集合与按资产类型的缺省 variant 见下方能力声明与 [api.md 的 variant 一节](../api.md#variant)。
- 能力与全部六维 operation match 见下方能力声明；SDK 版本精确锁定在 adapter 的依赖声明（`adapters/akshare/pyproject.toml`），operation 名即 SDK 函数名，升级 SDK 需通过离线契约测试。
- adapter 启动自检：进入服务前逐一确认已解析 operation 同名的 SDK 函数在顶层存在，缺失或 SDK 未安装时记 ERROR 日志并启动失败。

## 能力声明

下表由 `tools/docgen` 从 `configs/providers/akshare.yaml` 生成；`—` 表示该维度对此能力无意义，`exchanges` 留空表示继承公共命名空间。operation 名即 SDK 函数名。

<!-- BEGIN GENERATED: akshare-capabilities -->
| data_type | market | asset_type | variant | interval | adjust | delivery | exchanges | operation | 标准字段 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| bars | CN | stock | eastmoney | P1D、P1W、P1M | none、qfq、hfq | rest |  | stock_zh_a_hist_em | open、high、low、close、volume、amount |
| bars | CN | stock | sina | P1D | none、qfq、hfq | rest |  | stock_zh_a_hist_sina | open、high、low、close、volume、amount |
| bars | CN | stock | tencent | P1D | none、qfq、hfq | rest | CN：SSE、SZSE | stock_zh_a_hist_tx | open、high、low、close、volume、amount |
| bars | CN | index | eastmoney | P1D、P1W、P1M | none | rest |  | index_zh_hist_em | open、high、low、close、volume、amount |
| bars | CN | index | sina | P1D | none | rest | CN：SSE、SZSE | index_zh_daily_sina | open、high、low、close、volume |
| bars | CN | index | tencent | P1D | none | rest | CN：SSE、SZSE | index_zh_daily_tx | open、high、low、close、volume |
| bars | CN | etf | eastmoney | P1D、P1W、P1M | none、qfq、hfq | rest |  | fund_etf_hist_em | open、high、low、close、volume、amount |
| bars | HK | stock | eastmoney | P1D、P1W、P1M | none、qfq、hfq | rest |  | stock_hk_hist_em | open、high、low、close、volume、amount |
| bars | US | stock | eastmoney | P1D、P1W、P1M | none、qfq、hfq | rest | US：NYSE、NASDAQ | stock_us_hist_em | open、high、low、close、volume、amount |
| bars | CN | contract | sina | P1D | none | rest |  | futures_zh_daily_sina | open、high、low、close、volume |
| bars | CN | continuous | sina | P1D | none | rest |  | futures_zh_daily_sina | open、high、low、close、volume |
<!-- END GENERATED: akshare-capabilities -->

历史覆盖：

<!-- BEGIN GENERATED: akshare-history -->
| data_type | market | asset_type | variant | 历史覆盖 |
| --- | --- | --- | --- | --- |
| bars | CN | stock | eastmoney | P1D、P1W、P1M → 1990-12-19 起 |
| bars | CN | stock | sina | P1D → 1990-12-19 起 |
| bars | CN | stock | tencent | P1D → 1990-12-19 起 |
| bars | CN | index | eastmoney | P1D、P1W、P1M → 1991-01-01 起 |
| bars | CN | index | sina | P1D → 1991-01-01 起 |
| bars | CN | index | tencent | P1D → 1991-01-01 起 |
| bars | CN | etf | eastmoney | P1D、P1W、P1M → 2005-03-01 起 |
| bars | HK | stock | eastmoney | P1D、P1W、P1M → 2000-01-01 起 |
| bars | US | stock | eastmoney | P1D、P1W、P1M → 2000-01-01 起 |
| bars | CN | contract | sina | P1D → 未声明 |
| bars | CN | continuous | sina | P1D → 2009-03-01 起 |
<!-- END GENERATED: akshare-history -->

## 上游参数与映射

所有上游参数显式传递；周期与复权参数、各接口的 extensions 映射与 volume 换算系数见 [adapter 运行说明的事实表](../../../adapters/docs/providers/akshare.md#实现事实)。新浪/腾讯个股与指数、新浪期货只声明日线；新浪个股的 `period` 由 adapter 按周期推导，manifest 未声明的周期在参数推导阶段拒绝。

## 标的、时间与单位

- 东财 CN 个股/ETF/指数使用纯六位代码，支持 SSE/SZSE/BSE；新浪个股支持 `sh/sz/bj` 前缀，腾讯个股只支持 SSE/SZSE。
- 指数新浪/腾讯使用 `sh/sz` 前缀；东财指数使用纯代码，由上游映射表判定市场。
- 港股数字代码补零至五位；美股交易所到东财市场代码的映射见事实表，manifest 的 US `exchanges` 也只声明这两所，其他交易所在 operation 解析阶段拒绝。
- 新浪主连为品种代码加 `0`；单一合约原样传递。
- CN/HK 日线为交易日北京时间零点；美股日线先按美东零点确定交易日，公共证券日/周/月线周期键最终统一为该日北京时间 00:00。
- 东财 CN 个股、ETF 与指数的 volume 按事实表中的系数由手换算为股，与新浪/腾讯口径一致；新浪/腾讯个股及港美股为股。腾讯指数 volume 上游已是股，本服务仅透出 volume。期货 amount 不存在时为 null。

## 截断、错误与成本

部分接口无有效服务端时间过滤：新浪指数、新浪期货以及东财港美股可能全量拉取，由 Python 先过滤窗口、Go 再复核。请求成本与查询窗口无关，且公开聚合接口无 SLA，因此 AkShare 仅在 CN 个股/指数/ETF auto 路由中居尾位；期货与港美股只可显式指定。执行失败不重试、不换源。

SDK 缺失映射 `PROVIDER_NOT_IMPLEMENTED`，参数/标的不支持映射 `UNSUPPORTED_CAPABILITY`。SDK 抛出的异常映射：SDK 参数校验（起止日期顺序、无效代码等 `InvalidParameterError`，各 variant 都可能出现）映射 422 `INVALID_REQUEST`；`APIError`、`DataParsingError` 与 `NetworkError`、requests 传输异常等其余 SDK 异常映射 `UPSTREAM_ERROR`。缺失/NaN/Inf 为 null，不用 0 冒充。

东财 variant 使用进程内熔断：SDK 公开 `RateLimitError`（含 `Push2RateLimitError`）或明确 HTTP 429 立即返回 `UPSTREAM_RATE_LIMITED` 并开启冷却；无响应的连接错误、超时或分块传输中断连续达到 `TAPEHUB_AKSHARE_EASTMONEY_FAILURE_THRESHOLD` 后开启保护性冷却，但仍返回 `UPSTREAM_ERROR`，不把普通异常冒充限流。首次冷却时长由 `TAPEHUB_AKSHARE_EASTMONEY_COOLDOWN_SECONDS` 控制，连续冷却周期再次失败时由 `TAPEHUB_AKSHARE_EASTMONEY_REPEAT_COOLDOWN_SECONDS` 控制。到期仅允许一个 half-open 调用，其他请求快速失败；`TAPEHUB_AKSHARE_EASTMONEY_HALF_OPEN_TIMEOUT_SECONDS` 限制探针租约，到期重开冷却，迟到结果不得改变后续状态，成功后复位。`retry_after` 在冷却和 half-open 等待期间均有意义，但只表示本地最早重试时间，不保证上游解封，也不强杀 SDK 线程。JSON/字段映射、参数错误和空结果不进入失败计数，新浪/腾讯不受影响。状态不跨进程或 replica 共享。

日志只记录状态转换：打开或重开冷却时以 WARNING 输出原因、连续冷却次数和冷却秒数，开始 half-open 与成功关闭时以 INFO 记录；普通成功请求和冷却期重复拒绝不增加状态日志，迟到探针结果不产生恢复日志。公共请求错误日志仅输出 `tapehub_adapter_common.reasons` 统一注册的 reason 和有限、非负的 `retry_after`，未知 reason、异常正文、URL、行情响应和凭据不进入日志。

extensions 白名单见 adapter 运行说明的事实表；其他原始列不透出。
