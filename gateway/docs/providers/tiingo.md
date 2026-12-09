# Tiingo（tiingo）

Go 实现 GLOBAL 外汇/加密货币历史 K 线（REST）与实时快照/SSE（共享 WS）。凭据为 `TAPEHUB_TIINGO_API_KEY`，REST 经 `Authorization: Token <key>`，WS token 只在订阅帧中传递。variant/default_variant 均为 `tiingo`。

## 能力声明

下表由 `tools/docgen` 从 `configs/providers/tiingo.yaml` 生成；`—` 表示该维度对此能力无意义。bars 中 forex 调用 `GET /tiingo/fx/<ticker>/prices`，crypto 调用 `GET /tiingo/crypto/prices`。

<!-- BEGIN GENERATED: tiingo-capabilities -->
| data_type | market | asset_type | variant | interval | adjust | delivery | exchanges | operation | 标准字段 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| bars | GLOBAL | forex | tiingo | PT1H、PT4H、P1D | none | rest |  | fx_prices | open、high、low、close |
| bars | GLOBAL | crypto | tiingo | PT1H、PT4H、P1D | none | rest |  | crypto_prices | open、high、low、close、volume |
| quotes | GLOBAL | forex、crypto | tiingo | — | — | rest、sse |  | quote | timestamp、last_price、bid_price1、ask_price1、bid_volume1、ask_volume1 |
<!-- END GENERATED: tiingo-capabilities -->

历史覆盖：

<!-- BEGIN GENERATED: tiingo-history -->
| data_type | market | asset_type | variant | 历史覆盖 |
| --- | --- | --- | --- | --- |
| bars | GLOBAL | forex | tiingo | PT1H、PT4H、P1D → 2020-01-01 起 |
| bars | GLOBAL | crypto | tiingo | PT1H、PT4H、P1D → 2020-01-01 起 |
| quotes | GLOBAL | forex、crypto | tiingo | — |
<!-- END GENERATED: tiingo-history -->

## 历史 K 线

`GLOBAL-OTC-EURUSD` → `eurusd`，`GLOBAL-CRYPTO-BTCUSD` → `btcusd`；标准品种段统一为大写无 `/` 形式，Tiingo 适配器转小写，market/exchange/asset 白名单外拒绝。货币对由统一 YAML 规则校验并捕获 base/quote（币种约束见 [../api.md](../api.md#instrument)），适配器不另设币种或 quote 规则。resampleFreq 取[实现事实表](#实现事实)中的周期代码，startDate/endDate/resampleFreq 全部显式传，UTC 墙钟格式无时区后缀。

上游 date 按 ISO 8601 解析，裸时间按 UTC，输出统一北京时间并做闭区间复核。forex 扁平行与 crypto `priceData` 嵌套行统一拍平；crypto volume 为 base 币计，amount 恒 null，forex volume/amount 恒 null。

forex 档案硬边界见事实表：start 提前时钳到起点，end 完全早于起点直接空批不发请求；命中档案边界指纹的 400 响应归一为空批。crypto 历史外窗口正常返回空批。

crypto 返回行数达到事实表中的上限时标 partial；上游分段保头截尾，不做多段聚合。HTTP 429→`UPSTREAM_RATE_LIMITED`，其他 HTTP≥400、非 JSON/非数组、缺 date→`UPSTREAM_ERROR`。HTTP 客户端超时与应用层总超时同为 `TAPEHUB_UPSTREAM_TIMEOUT_SECONDS`；不跟随重定向，响应体上限见事实表，超限显式报错。

## WS 快照与 Runtime

每种资产类型懒启动一个共享 Runtime，快照与 SSE 同源；各资产类型的 WS 端点与订阅帧 thresholdLevel 见[实现事实表](#实现事实)。订阅帧包含 eventName=subscribe、authorization、thresholdLevel 和单 symbol tickers；退订帧同构。同一连接上每个 symbol 只发一次订阅帧，重连或退订后重新订阅才再次发送。连接治理参数（建连超时、静默看门狗、断连退避与 linger 时长）同样见事实表，此外：

- per-symbol 引用计数；引用归零，linger 到期后真退订并清缓存，窗口内复活取消退订。
- 活跃订阅即时读缓存；REST 快照冷订阅的首包等待时长由 `TAPEHUB_TIINGO_FIRST_SNAPSHOT_TIMEOUT` 决定，超时 `QUOTE_NOT_READY`。
- forex/crypto 各自的活跃 symbol 上限由 `TAPEHUB_TIINGO_SUBSCRIPTION_LIMIT` 决定，超限 `UPSTREAM_SUBSCRIPTION_LIMIT`。
- 重连后自动重订活跃 symbol。
- 断连广播过渡态 `upstream_disconnected`，停机以 `stream_closed/server_shutdown` 终结；停机取消全部任务。

下行 Q/T 位置数组按固定格式解析：fx Q 为 8 元素，crypto Q 多 exchange 为 9 元素，T 为 5/6 元素；对象形态防御兼容。按 ticker 过滤非订阅报文，H 心跳仅用于连接活性，E 错误帧脱敏记录；仅当 response 含明确 ticker 或单元素 tickers 时将该 symbol 以 `stream_closed/subscription_failed` 终结，无法归属时只记录日志。

快照 last_price 取 lastPrice，缺失回退 midPrice；两者都缺失或 date 无效为契约违背。映射单档 bid/ask price/size，其他档位 null；lastSize 不冒充累计 volume，标准 volume/amount 恒 null。extensions 的上游字段与网关注入字段均见事实表；网关注入的快照年龄为 Runtime 到达时刻距读取时刻的毫秒数。

## SSE

`GET /v1/market/quotes/stream` 与快照共用订阅。首条匹配数据先产生 `subscribed`，再产生 quote；重连重订同样处理。冷流首个 `subscribed` 的等待上限由 `TAPEHUB_STREAM_FIRST_STATUS_TIMEOUT_SECONDS` 决定，超时以 `stream_closed/quote_not_ready` 结束并释放当前引用，最后一个 pending 引用立即退订而不进入 linger；共享 symbol 仍有其他引用时不得误清状态。通用心跳、空闲退订、客户端容量和 quote 丢旧保新见 [../api.md](../api.md)。正常流关闭释放监听和引用，上游退订仍遵守 linger。

GLOBAL forex/crypto 的 bars、quotes 和流的 auto 回退顺序统一见[运维文档的内置回退链](../operations.md#内置回退链)，执行失败不换源。

## 实现事实

下表由 `tools/docgen` 直接读适配器里的声明生成：响应体上限、单次上限、周期代码、bars operation 与资产类型的对应、档案边界、各资产类型的 WS 端点与 thresholdLevel、extensions 字段与 WS 连接治理参数。

<!-- BEGIN GENERATED: tiingo-facts -->
| 项目 | 取值 |
| --- | --- |
| 响应体上限 | 64 MiB |
| crypto 单次响应达到该行数时标记 partial | 5001 行 |
| 周期代码 | `P1D` → `1day`、`PT15M` → `15min`、`PT1H` → `1hour`、`PT1M` → `1min`、`PT2H` → `2hour`、`PT30M` → `30min`、`PT4H` → `4hour`、`PT5M` → `5min` |
| bars operation → 资产类型 | `crypto_prices` → `crypto`、`fx_prices` → `forex` |
| 外汇档案硬边界（UTC） | `2020-01-01T00:00:00` |
| 各资产类型的 WS 端点 | `crypto` → `wss://api.tiingo.com/crypto`、`forex` → `wss://api.tiingo.com/fx` |
| 各资产类型的 WS thresholdLevel | `crypto` → 2、`forex` → 5 |
| quotes extensions 白名单 | `exchange` |
| 网关注入的快照 extensions 字段 | `snapshot_age_ms` |
| WS 建连超时 | 20 秒 |
| WS 静默看门狗 | 3 分钟 |
| WS 断连退避 | 2 秒 |
| 引用归零后的 linger 时长 | 1 分钟 |
<!-- END GENERATED: tiingo-facts -->
