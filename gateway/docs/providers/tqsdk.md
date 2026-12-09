# TqSdk（tqsdk）

TqSdk 官方 Python SDK 由 `tapehub-tqsdk-adapter` 单进程容器承载，提供 CN 历史 K 线、实时快照和 shared 模式实时 SSE 流。adapter 与网关之间使用版本化内部 SSE 协议，契约见[adapter 协议文档](../../../adapters/docs/protocol.md)。

## 启用、凭据与权限

- adapter 向 TapeHub 注册且心跳租约有效时启用，不参与 TapeHub 凭据推断；Compose 同时启用 `tqsdk` profile 和配置共享注册令牌，TapeHub 不配置 adapter URL。
- `TAPEHUB_TQSDK_AUTH_USER` / `TAPEHUB_TQSDK_AUTH_PASSWORD` 只注入 tqsdk adapter。TapeHub 不读取、保存或转发它们，内部 RPC 也不含凭据。
- adapter 缺任一凭据时仍可注册并通过健康检查，但数据请求返回 409 `PROVIDER_DISABLED` 和缺失变量名。目录仍为 enabled；auto 选中后该执行错误不换源。
- 账户档位决定实际权限，结构能力不以当前账户权限动态改写。bars 在共享 Runtime 内直接完成标的与权限校验，失败在配置的请求 deadline（`TAPEHUB_TQSDK_FETCH_TIMEOUT`）内显式返回并释放名额；超时返回 504。

## 能力声明

下表由 `tools/docgen` 从 `configs/providers/tqsdk.yaml` 生成；`—` 表示该维度对此能力无意义，`exchanges` 留空表示继承公共命名空间。证券 stock/index/etf 的 `exchanges` 只声明 SSE/SZSE，BSE 在选源与执行前拒绝；衍生品 capability 独立，不受该交易所收窄影响。

<!-- BEGIN GENERATED: tqsdk-capabilities -->
| data_type | market | asset_type | variant | interval | adjust | delivery | exchanges | operation | 标准字段 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| bars | CN | contract | tqsdk | PT1M、PT5M、PT15M、PT30M、PT1H、P1D | none | rest |  | get_kline_serial | open、high、low、close、volume |
| bars | CN | continuous | tqsdk | PT1M、PT5M、PT15M、PT30M、PT1H、P1D | none | rest |  | get_kline_serial | open、high、low、close、volume |
| bars | CN | weighted-index | tqsdk | PT1M、PT5M、PT15M、PT30M、PT1H、P1D | none | rest |  | get_kline_serial | open、high、low、close、volume |
| bars | CN | stock | tqsdk | PT1M、PT5M、PT15M | none | rest | CN：SSE、SZSE | get_kline_serial | open、high、low、close、volume |
| bars | CN | stock | tqsdk | PT30M、PT1H、P1D | none、qfq、hfq | rest | CN：SSE、SZSE | get_kline_serial | open、high、low、close、volume |
| bars | CN | index | tqsdk | PT1M、PT5M、PT15M、PT30M、PT1H、P1D | none | rest | CN：SSE、SZSE | get_kline_serial | open、high、low、close、volume |
| bars | CN | etf | tqsdk | PT1M、PT5M、PT15M | none | rest | CN：SSE、SZSE | get_kline_serial | open、high、low、close、volume |
| bars | CN | etf | tqsdk | PT30M、PT1H、P1D | none、qfq、hfq | rest | CN：SSE、SZSE | get_kline_serial | open、high、low、close、volume |
| bars | CN | commodity-option | tqsdk | P1D | none | rest |  | get_kline_serial | open、high、low、close、volume |
| bars | CN | index-option | tqsdk | P1D | none | rest |  | get_kline_serial | open、high、low、close、volume |
| bars | CN | etf-option | tqsdk | P1D | none | rest |  | get_kline_serial | open、high、low、close、volume |
| quotes | CN | stock、index、etf | tqsdk | — | — | rest、sse | CN：SSE、SZSE | get_quote | timestamp、last_price、bid_price1、bid_volume1、bid_price2、bid_volume2、bid_price3、bid_volume3、bid_price4、bid_volume4、bid_price5、bid_volume5、ask_price1、ask_volume1、ask_price2、ask_volume2、ask_price3、ask_volume3、ask_price4、ask_volume4、ask_price5、ask_volume5、volume、amount |
| quotes | CN | contract、continuous、weighted-index、commodity-option、index-option、etf-option | tqsdk | — | — | rest、sse |  | get_quote | timestamp、last_price、bid_price1、bid_volume1、bid_price2、bid_volume2、bid_price3、bid_volume3、bid_price4、bid_volume4、bid_price5、bid_volume5、ask_price1、ask_volume1、ask_price2、ask_volume2、ask_price3、ask_volume3、ask_price4、ask_volume4、ask_price5、ask_volume5、volume、amount |
<!-- END GENERATED: tqsdk-capabilities -->

历史覆盖：

<!-- BEGIN GENERATED: tqsdk-history -->
| data_type | market | asset_type | variant | 历史覆盖 |
| --- | --- | --- | --- | --- |
| bars | CN | contract | tqsdk | PT1M、PT5M、PT15M、PT30M、PT1H、P1D → 未声明 |
| bars | CN | continuous | tqsdk | PT1M → 滚动 14 天；PT5M → 滚动 84 天；PT15M → 滚动 240 天；PT30M → 滚动 450 天；PT1H → 滚动 840 天；P1D → 2016-01-01 起 |
| bars | CN | weighted-index | tqsdk | PT1M → 滚动 14 天；PT5M → 滚动 70 天；PT15M → 滚动 180 天；PT30M → 滚动 390 天；PT1H → 滚动 690 天；P1D → 2016-01-01 起 |
| bars | CN | stock | tqsdk | PT1M → 滚动 28 天；PT5M → 滚动 150 天；PT15M → 滚动 450 天 |
| bars | CN | stock | tqsdk | PT30M → 滚动 930 天；PT1H → 滚动 1500 天；P1D → 2018-01-01 起 |
| bars | CN | index | tqsdk | PT1M → 滚动 28 天；PT5M → 滚动 150 天；PT15M → 滚动 450 天；PT30M → 滚动 930 天；PT1H → 滚动 1500 天；P1D → 2018-01-01 起 |
| bars | CN | etf | tqsdk | PT1M → 滚动 28 天；PT5M → 滚动 150 天；PT15M → 滚动 450 天 |
| bars | CN | etf | tqsdk | PT30M → 滚动 930 天；PT1H → 滚动 1500 天；P1D → 2018-01-01 起 |
| bars | CN | commodity-option | tqsdk | P1D → 未声明 |
| bars | CN | index-option | tqsdk | P1D → 未声明 |
| bars | CN | etf-option | tqsdk | P1D → 未声明 |
| quotes | CN | stock、index、etf | tqsdk | — |
| quotes | CN | contract、continuous、weighted-index、commodity-option、index-option、etf-option | tqsdk | — |
<!-- END GENERATED: tqsdk-history -->

bars 调用 `get_kline_serial`，quotes 调用 `get_quote`。上游 bars 无成交额，amount 恒为 null；快照 amount 为元，证券 volume 为股，期货 volume 保持手。

## 标的与参数

- SHFE/INE/DCE/GFEX 品种段小写；CFFEX 保持大写；CZCE 单一合约四位年月还原为上游三位，如 `CN-CZCE-MA2701 → CZCE.MA701`。
- 主连为 `KQ.m@交易所.品种`，加权指数为 `KQ.i@交易所.品种`。
- 证券/指数/ETF 为 `SSE.600000` 形式；ETF 期权数字码直拼。
- 结构期权按交易所还原：SHFE/INE 品种小写无连字符；DCE/GFEX 品种小写并加连字符；CZCE 大写三位月码；CFFEX 大写加连字符。
- 周期与复权的上游参数见 [adapter 运行说明的事实表](../../../adapters/docs/providers/tqsdk.md#实现事实)，全部显式传递。

K 线固定取最新 N 根（N 见事实表），再按请求闭区间过滤。取满 N 根且最早一根仍晚于 start 时 `partial=true`；Go 重新复核窗口、升序和分页。bars datetime 为纳秒 epoch，quotes datetime 为北京时间墙钟，最终统一 `+08:00`。`datetime <= 0` 的上游填充行直接丢弃；常驻 K 线序列组合达到 `TAPEHUB_TQSDK_KLINE_SERIES_LIMIT` 时触发代际回收。

## 共享 Runtime

共享模式（`TAPEHUB_TQSDK_CONN_MODE` 的缺省值）下，每容器一个懒启动 Runtime 和专属驱动线程。退避、阈值与限频窗口等取值见 adapter 运行说明的事实表，可配置项见其配置表：

- 历史请求经有界在飞闸门（`TAPEHUB_TQSDK_MAX_INFLIGHT_FETCH`）进入 SDK 私有事件循环；快照按请求订阅、等待首包并在成功/超时/取消后释放引用。流与快照复用同一缓存和 response mapper。
- 代际重建：连续 `wait_update` 异常、每日固定时刻或订阅/序列阈值都会触发重建，发 `recycling` 状态并失败在飞请求，全部活跃订阅随新一代重订，首包后恢复 `subscribed → quote`。Runtime 持续非 READY 超过替换宽限期或进入 FATAL 后由适配器替换。
- 构造失败：暂时性失败按指数退避重试，期间快照与流返回 429 `CONCURRENCY_LIMIT`（reason=`generation_rebuilding`），K 线在请求 deadline 内有界等待；连续构造失败达到上限转 FATAL，在飞请求失败，`details.reason` 固定为 `runtime_fatal`，异常摘要只出现在 adapter 内部脱敏日志中。
- 不存在合约：`contains non-existent instrument` 错误立即触发代际重建，该 symbol 进入进程内负缓存（TTL 与条数上限见事实表，每日回收时清空）。首次未缓存的流可能在 HTTP 200 后以 `stream_closed/subscription_failed` 结束；负缓存命中的 K 线、快照和流均在响应头前返回 422 `INVALID_REQUEST`，不进入 SDK。重建退避期间，未命中负缓存的其他新请求返回 429 `CONCURRENCY_LIMIT`（reason=`recycling_backoff`），不排队、不自动等待。
- 引用与 linger：上游协议不支持取消订阅，最后一个引用释放后经配置的 linger 时长（`TAPEHUB_TQSDK_SUBSCRIPTION_LINGER_SECONDS`）再转休眠，linger 内重订复用活跃缓存。休眠订阅累计达到 `TAPEHUB_TQSDK_SUBSCRIPTION_LIMIT` 触发代际回收，活跃订阅自动重订；K 线常驻序列达到 `TAPEHUB_TQSDK_KLINE_SERIES_LIMIT` 时，在在飞排空后、距上次回收不短于事实表中的最小间隔时回收。linger 只在 adapter 侧管理。
- 权限：明确的行情权限错误只终止对应 symbol 的订阅，同一标的的在途 K 线与快照返回 502 `UPSTREAM_ERROR`（reason=`permission_denied`），不触发代际重建。
- 冷 REST 快照的首包等待时长由 `TAPEHUB_TQSDK_FIRST_SNAPSHOT_TIMEOUT` 决定，超时返回 408 `QUOTE_NOT_READY`；流等待首包时发内部 heartbeat，不使用该 408。公共冷流首个 `subscribed` 由 `StreamService` 统一限时（`TAPEHUB_STREAM_FIRST_STATUS_TIMEOUT_SECONDS`），超时以 `stream_closed/quote_not_ready` 结束，内部 heartbeat 不延长该期限。
- `per_request` 仅作备用模式，每请求创建并关闭独立 `TqApi`；流请求在响应头前返回 422 `UNSUPPORTED_CAPABILITY`。

退避时长、复位条件等 Runtime 细节见 [TqSdk adapter 运行说明](../../../adapters/docs/providers/tqsdk.md)。

bars 与 quotes 的 extensions 白名单与 adapter 注入的快照字段见 [adapter 运行说明的事实表](../../../adapters/docs/providers/tqsdk.md#实现事实)。缺失/NaN/Inf 不透出，真实 0 保留。
