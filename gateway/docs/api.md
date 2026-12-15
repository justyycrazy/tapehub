# API 与数据约定

本文是 TapeHub 对外 API 与跨 Provider 数据约定的可读发布形式。契约枚举与取值范围只以表格列出；`BEGIN/END GENERATED` 锚点内的请求、表格和示例由 `tools/docgen` 从 `contracts/public_v1` 的 schema、请求声明与 `examples/` 公开示例以及各 Provider manifest 生成，锚点外为手写语义说明。运行配置见 [operations.md](operations.md)，各上游映射见 [providers/](providers/)。

## 健康检查

<!-- BEGIN GENERATED: health-request -->
```http
GET /health
```
<!-- END GENERATED: health-request -->

返回 HTTP 200，不鉴权、不访问上游：

<!-- BEGIN GENERATED: health-response -->
```json
{
  "api_version": "v1",
  "service": "tapehub",
  "status": "ok",
  "timestamp": "2026-01-01T00:00:00+08:00",
  "version": "0.1.0"
}
```
<!-- END GENERATED: health-response -->

## 认证与限流

`TAPEHUB_API_KEYS` 留空时公共业务端点无入站鉴权；配置 JSON 数组后，公共业务端点要求 `X-Api-Key` 命中白名单，失败返回 401 `UNAUTHORIZED`。数组元素必须是非空白且不重复的字符串，`null`、空元素和重复元素均在启动时拒绝。`/health` 始终豁免；`/internal/v1/adapters/register|heartbeat|unregister` 属于内部协议，使用独立的 `X-Adapter-Token`，不复用公共 API Key 或客户端限流。

`TAPEHUB_CLIENT_RATE_LIMIT_PER_MINUTE` 大于 0 时启用每身份 60 秒固定窗口限流。身份为命中的 API Key，未配置白名单时为 anonymous；超限返回 429 `CLIENT_RATE_LIMITED` 和 `Retry-After`。`/health` 豁免。

未知路径与方法不匹配同样返回统一错误包络：鉴权开启时未知路径先做鉴权（无有效 key 返回 401），通过后返回 404 `NOT_FOUND`；已知路径但方法不匹配返回 405 `METHOD_NOT_ALLOWED`，并携带该端点允许的 `Allow` 方法（公共端点为 GET，内部注册端点为 POST）。已知路径带多余尾斜杠同样 404；双斜杠等非规范路径仍由 mux 重定向清洗。

## 能力目录

<!-- BEGIN GENERATED: capabilities-requests -->
```http
GET /v1/capabilities?asset_type=stock&interval=P1D
GET /v1/providers/ths/capabilities
```
<!-- END GENERATED: capabilities-requests -->

只读取本地目录，支持 `provider`、`data_type`、`market`、`asset_type`、`interval`、`variant` 过滤。每条 Provider 数据包含 `enabled`、`runtime_status`、按资产类型的 `default_variant` 和 capabilities。直连 Provider 缺凭据且未以 `override=true` 显式覆盖时 `enabled=false`，`runtime_status=unknown`；覆盖启用不会补齐凭据，执行仍受实际运行前提约束。AkShare/Baostock/TqSdk 由 adapter 注册与心跳租约动态决定：未注册为 `enabled=false`、`runtime_status=unregistered`，租约有效为 `enabled=true`、`runtime_status=ready`，超时为 `enabled=false`、`runtime_status=expired`；override=true 不能绕过租约。远程 Provider 的 `runtime_status` 只表示注册与租约状态，不表示 SDK 或上游会话健康；TqSdk 退避、重建和 FATAL 期间仍可能显示 `ready`，实际请求错误与 `retry_after` 才是该阶段的可重试依据。quotes capability 的 `delivery` 同时声明公共交付形式：支持快照流的 Provider 包含 `rest` 与 `sse`，声明 `sse` 必须具有对应流实现。capability `fields` 仅包含标准输出字段，Provider 特有的 `extensions` 白名单独立维护。catalog v1 的 capability 可选声明 `exchanges: {MARKET: [...]}` 收窄指定市场的交易所范围；未声明时继承 `instrument_rules.yaml` 的公共命名空间，auto 与显式请求都在执行前应用该约束。远程 Provider 另有 `contract_status`：`verified` 表示注册 digest 与 Gateway manifest 一致，`unverified` 表示缺失 digest，`mismatch` 表示不一致；缺失或不匹配均不能执行。

能力响应的字段：

<!-- BEGIN GENERATED: capabilities-response-fields -->
| 字段 | 类型 | 必有 | 说明 |
| --- | --- | --- | --- |
| `data` | array<object> | 是 | 全部 Provider 的能力视图 |
| `data[].provider` | string | 是 | Provider 名称 |
| `data[].enabled` | boolean | 是 | 当前是否参与路由 |
| `data[].runtime_status` | string | 是 | 注册与租约状态：直连 Provider 恒为 `unknown`，远程 Provider 为 `unregistered`/`ready`/`expired` |
| `data[].default_variant` | object<string> | 是 | 按资产类型的默认 variant |
| `data[].capabilities` | array<Capability> | 是 | 能力声明 |
| `data[].capabilities[].data_type` | string | 是 | 数据类型 |
| `data[].capabilities[].markets` | array<string> | 是 | 适用市场代码 |
| `data[].capabilities[].asset_types` | array<string> | 是 | 适用资产类型 |
| `data[].capabilities[].delivery` | array<string> | 是 | 交付形式，必含 rest，支持流的 Provider 另含 sse |
| `data[].capabilities[].variants` | array<string> | 是 | 可用的数据变体 |
| `data[].capabilities[].intervals` | array<IntervalEntry> | 是 | 各周期及其历史深度声明 |
| `data[].capabilities[].intervals[].code` | string | 是 | 周期代码 |
| `data[].capabilities[].intervals[].history` | History | 是 | 历史深度声明 |
| `data[].capabilities[].intervals[].history.start` | string \| null | 是 | 最早可查时刻；未声明为 null |
| `data[].capabilities[].intervals[].history.end` | string \| null | 是 | 最晚可查时刻；未声明为 null |
| `data[].capabilities[].intervals[].history.retention_days` | integer \| null | 是 | 滚动保留天数；未声明为 null |
| `data[].capabilities[].adjustments` | array<string> | 是 | 支持的复权类型 |
| `data[].capabilities[].fields` | array<string> | 是 | 声明的标准输出字段 |
| `data[].capabilities[].exchanges` | object<array<string>> | 否 | 按市场收窄的交易所范围；未声明时继承公共命名空间 |
| `data[].contract_status` | string | 否 | 仅远程 Provider 返回：注册 digest 与 Gateway manifest 的比对结果 |
| `meta` | object | 是 | 目录元信息 |
| `meta.request_id` | string | 是 | 请求追踪 ID，与 `X-Request-ID` 响应头一致 |
| `meta.generated_at` | string | 是 | 目录生成时刻，统一北京时间 |
| `meta.catalog_version` | string | 是 | 能力目录所属公共 API 主版本，由 `public_v1` 契约决定 |
<!-- END GENERATED: capabilities-response-fields -->

## 历史 K 线

<!-- BEGIN GENERATED: bars-request -->
```http
GET /v1/market/bars?provider=ths&asset_type=stock&instrument=CN-SSE-600000&interval=P1D&start=2026-01-01T00%3A00%3A00%2B08%3A00&end=2026-01-31T00%3A00%3A00%2B08%3A00&offset=0&limit=100
```
<!-- END GENERATED: bars-request -->

参数：`provider`（默认 auto）、`asset_type`/`instrument`/`interval`/`start`/`end` 必填，`adjust`/`variant` 可选，`offset` 默认 0，`limit` 默认 500。

<!-- BEGIN GENERATED: bars-response -->
```json
{
  "data": {
    "asset_type": "stock",
    "bars": [
      {
        "amount": 1050,
        "close": 10.5,
        "extensions": null,
        "high": 11,
        "low": 9,
        "open": 10,
        "timestamp": "2026-01-01T00:00:00+08:00",
        "volume": 100
      }
    ],
    "instrument": "CN-SSE-600000",
    "interval": "P1D"
  },
  "meta": {
    "count": 1,
    "limit": 100,
    "offset": 0,
    "partial": false,
    "provider": "ths",
    "received_at": "2026-01-01T00:00:00+08:00",
    "request_id": "req_sample",
    "source_time": null,
    "variant": "ths"
  },
  "warnings": []
}
```
<!-- END GENERATED: bars-response -->

响应字段：

<!-- BEGIN GENERATED: bars-response-fields -->
| 字段 | 类型 | 必有 | 说明 |
| --- | --- | --- | --- |
| `data` | object | 是 | K 线数据 |
| `data.instrument` | string | 是 | 标准代码 `{MARKET}-{EXCHANGE}-{SYMBOL}`，统一大写 |
| `data.asset_type` | string | 是 | 资产类型 |
| `data.interval` | string | 是 | 周期代码 |
| `data.bars` | array<Bar> | 是 | 按 timestamp 升序的 K 线；空结果为空数组 |
| `data.bars[].timestamp` | string | 是 | K 线时刻，统一北京时间；证券日/周/月线为该交易日 00:00 |
| `data.bars[].open` | number \| null | 是 | 开盘价，缺失为 null |
| `data.bars[].high` | number \| null | 是 | 最高价，缺失为 null |
| `data.bars[].low` | number \| null | 是 | 最低价，缺失为 null |
| `data.bars[].close` | number \| null | 是 | 收盘价，缺失为 null |
| `data.bars[].volume` | number \| null | 是 | 成交量；股票为股，其他资产按上游口径，缺失为 null |
| `data.bars[].amount` | number \| null | 是 | 成交额，市场原币，不做汇率换算；缺失为 null |
| `data.bars[].extensions` | object \| null | 是 | Provider 白名单扩展字段；无扩展为 null |
| `meta` | object | 是 | 分页与归属信息 |
| `meta.request_id` | string | 是 | 请求追踪 ID，与 `X-Request-ID` 响应头一致 |
| `meta.provider` | string | 是 | 实际执行的 Provider |
| `meta.variant` | string | 是 | 实际执行的数据变体 |
| `meta.source_time` | string \| null | 是 | 上游声明的数据时间；未提供为 null |
| `meta.received_at` | string | 是 | 网关收到上游响应的时刻，统一北京时间 |
| `meta.offset` | integer | 是 | 本页起始偏移 |
| `meta.limit` | integer | 是 | 本页最大条数 |
| `meta.count` | integer | 是 | 本页 K 线条数 |
| `meta.partial` | boolean | 是 | 结果是否疑似被上游截断；为 true 时同时给出 warning |
| `warnings` | array<string> | 是 | 提示信息；无提示为空数组 |
<!-- END GENERATED: bars-response-fields -->

结果按 timestamp 升序后切片；`partial=true` 表示已识别或达到上游上限的疑似截断，同时返回 warning。不返回 total。

## 实时快照

<!-- BEGIN GENERATED: quote-request -->
```http
GET /v1/market/quotes?provider=futunn&asset_type=stock&instrument=US-NASDAQ-AAPL
```
<!-- END GENERATED: quote-request -->

参数只有 `provider`、`asset_type`、`instrument`、`variant`。快照无 interval、adjust、时间范围或分页。THS/Futu/AlphaFeed/TickFlow 是无状态 REST 单次调用；Tushare/AkShare/Baostock 未声明快照能力；Tiingo 与 Twelve Data 使用 WS 订阅缓存，TqSdk shared 模式由 Python adapter 使用共享订阅 Runtime，三者的快照均与 SSE 流同源。冷订阅首包超时均返回 408 `QUOTE_NOT_READY`；TqSdk `per_request` 备用模式不支持流。

响应字段如下；五档盘口无数据时为 null，不编造。

<!-- BEGIN GENERATED: quote-response-fields -->
| 字段 | 类型 | 必有 | 说明 |
| --- | --- | --- | --- |
| `data` | object | 是 | 快照数据 |
| `data.instrument` | string | 是 | 标准代码 `{MARKET}-{EXCHANGE}-{SYMBOL}`，统一大写 |
| `data.asset_type` | string | 是 | 资产类型 |
| `data.quote` | Quote | 是 | 快照；五档盘口无数据时为 null |
| `data.quote.timestamp` | string | 是 | 快照时刻，统一北京时间 |
| `data.quote.last_price` | number \| null | 是 | 最新价，缺失为 null |
| `data.quote.bid_price1` | number \| null | 是 | 第一档买价，缺失为 null |
| `data.quote.bid_volume1` | number \| null | 是 | 第一档买量，缺失为 null |
| `data.quote.bid_price2` | number \| null | 是 | 第二档买价，缺失为 null |
| `data.quote.bid_volume2` | number \| null | 是 | 第二档买量，缺失为 null |
| `data.quote.bid_price3` | number \| null | 是 | 第三档买价，缺失为 null |
| `data.quote.bid_volume3` | number \| null | 是 | 第三档买量，缺失为 null |
| `data.quote.bid_price4` | number \| null | 是 | 第四档买价，缺失为 null |
| `data.quote.bid_volume4` | number \| null | 是 | 第四档买量，缺失为 null |
| `data.quote.bid_price5` | number \| null | 是 | 第五档买价，缺失为 null |
| `data.quote.bid_volume5` | number \| null | 是 | 第五档买量，缺失为 null |
| `data.quote.ask_price1` | number \| null | 是 | 第一档卖价，缺失为 null |
| `data.quote.ask_volume1` | number \| null | 是 | 第一档卖量，缺失为 null |
| `data.quote.ask_price2` | number \| null | 是 | 第二档卖价，缺失为 null |
| `data.quote.ask_volume2` | number \| null | 是 | 第二档卖量，缺失为 null |
| `data.quote.ask_price3` | number \| null | 是 | 第三档卖价，缺失为 null |
| `data.quote.ask_volume3` | number \| null | 是 | 第三档卖量，缺失为 null |
| `data.quote.ask_price4` | number \| null | 是 | 第四档卖价，缺失为 null |
| `data.quote.ask_volume4` | number \| null | 是 | 第四档卖量，缺失为 null |
| `data.quote.ask_price5` | number \| null | 是 | 第五档卖价，缺失为 null |
| `data.quote.ask_volume5` | number \| null | 是 | 第五档卖量，缺失为 null |
| `data.quote.volume` | number \| null | 是 | 成交量，单位按上游口径；缺失为 null |
| `data.quote.amount` | number \| null | 是 | 成交额，单位按上游口径；缺失为 null |
| `data.quote.extensions` | object \| null | 是 | Provider 白名单扩展字段；无扩展为 null |
| `meta` | object | 是 | 归属信息 |
| `meta.request_id` | string | 是 | 请求追踪 ID，与 `X-Request-ID` 响应头一致 |
| `meta.provider` | string | 是 | 实际执行的 Provider |
| `meta.variant` | string | 是 | 实际执行的数据变体 |
| `meta.received_at` | string | 是 | 网关收到快照的时刻，统一北京时间 |
<!-- END GENERATED: quote-response-fields -->

## 实时快照流（SSE）

<!-- BEGIN GENERATED: stream-request -->
```http
GET /v1/market/quotes/stream?provider=tiingo&asset_type=forex&instrument=GLOBAL-OTC-EURUSD
Accept: text/event-stream
```
<!-- END GENERATED: stream-request -->

Tiingo 与 Twelve Data 支持 GLOBAL forex/crypto；TqSdk shared 模式支持 CN contract/continuous/weighted-index/stock/index/etf 及三类期权。其余 Provider 返回 422 `UNSUPPORTED_CAPABILITY`。`provider=auto` 时 GLOBAL forex/crypto 按回退链命中 Twelve Data，Tiingo 需显式指定；TqSdk 居首的 CN 期货、主连、加权指数和三类期权可直接命中 TqSdk。CN stock/index/etf 可显式指定 TqSdk，auto 路由不因流能力重排。参数与快照一致。每帧为 `event:` + `data:` JSON + 空行：

<!-- BEGIN GENERATED: stream-events -->
| event | data | 语义 |
| --- | --- | --- |
| status | `{status,instrument,asset_type,provider,reason}` | 状态通知，取值见下方状态表 |
| quote | `{instrument,asset_type,quote,provider,variant,received_at}` | 与快照同构 |
| heartbeat | `{type,request_id,ts}` | 空闲保活，含冷订阅等待期 |
<!-- END GENERATED: stream-events -->

status 帧的取值：

<!-- BEGIN GENERATED: stream-statuses -->
| status | 是否终态 | 含义 |
| --- | --- | --- |
| `subscribed` | 否 | 首个业务事件及恢复确认 |
| `upstream_disconnected` | 否 | 过渡态 |
| `recycling` | 否 | TqSdk 代际重建 |
| `idle_unsubscribed` | 是 | 空闲退订 |
| `stream_closed` | 是 | 可含 reason |
<!-- END GENERATED: stream-statuses -->

`stream_closed` 携带的 reason：

<!-- BEGIN GENERATED: stream-close-reasons -->
| reason | 含义 |
| --- | --- |
| `provider_disabled` | Provider 被禁用 |
| `subscription_failed` | 标的权限、存在性等确定性订阅失败 |
| `reconnect_exhausted` | 内部 SSE 冷流重连耗尽 |
| `server_shutdown` | 服务停机 |
| `quote_not_ready` | 冷流首个 `subscribed` 超时 |
| `upstream_error` | 上游错误 |
<!-- END GENERATED: stream-close-reasons -->

各帧 `data` 的字段：

<!-- BEGIN GENERATED: status-frame-fields -->
| 字段 | 类型 | 必有 | 说明 |
| --- | --- | --- | --- |
| `status` | string | 是 | 流状态，取值见状态表 |
| `instrument` | string | 是 | 订阅的标准代码，统一大写 |
| `asset_type` | string | 是 | 资产类型 |
| `provider` | string | 是 | 提供该流的 Provider |
| `reason` | string | 否 | 仅 `stream_closed` 等带原因的状态出现 |
<!-- END GENERATED: status-frame-fields -->

<!-- BEGIN GENERATED: quote-frame-fields -->
| 字段 | 类型 | 必有 | 说明 |
| --- | --- | --- | --- |
| `instrument` | string | 是 | 标准代码，统一大写 |
| `asset_type` | string | 是 | 资产类型 |
| `quote` | Quote | 是 | 与快照同构 |
| `provider` | string | 是 | 提供行情的 Provider |
| `variant` | string | 是 | 实际执行的数据变体 |
| `received_at` | string | 是 | 网关收到该行情的时刻，统一北京时间 |
<!-- END GENERATED: quote-frame-fields -->

<!-- BEGIN GENERATED: heartbeat-frame-fields -->
| 字段 | 类型 | 必有 | 说明 |
| --- | --- | --- | --- |
| `type` | string | 是 | 恒为 `heartbeat` |
| `request_id` | string | 是 | 请求追踪 ID，与 `X-Request-ID` 响应头一致 |
| `ts` | string | 是 | 心跳时刻，统一北京时间 |
<!-- END GENERATED: heartbeat-frame-fields -->

`stream_closed` 是最后一个业务帧，reason 见下方原因表。客户端收到 `stream_closed` 或 `idle_unsubscribed` 后应按终结处理，不应把过渡态 `upstream_disconnected` 当成 Provider 已禁用或订阅已失败；正常响应体 EOF 仍用于确认连接结束。

通用语义：冷流首个 `subscribed` 的等待上限由 `TAPEHUB_STREAM_FIRST_STATUS_TIMEOUT_SECONDS` 决定，超时以 `stream_closed/quote_not_ready` 结束，心跳不延长该期限；首个 `subscribed` 之后该期限失效。公共心跳间隔、无行情后的本地退订时长与并发客户端上限分别由 `TAPEHUB_STREAM_HEARTBEAT_SECONDS`、`TAPEHUB_STREAM_IDLE_TIMEOUT_SECONDS`、`TAPEHUB_STREAM_MAX_CLIENTS` 决定，默认值见[环境变量表](operations.md#环境变量)；慢客户端 quote 缓冲丢旧保新，缓冲内未消费 status 挤满上限后流以 `stream_closed/upstream_error` 受控结束，status 不被静默丢弃；客户端断开即释放订阅引用。上游软订阅上限错误的 details 只返回 `active_count`，不暴露其他客户端的 symbol 列表。受理错误在响应头发出前返回统一 JSON，流中断连以事件表达。

TqSdk 还有 adapter ↔ gateway 内部 SSE 跳：TqApi 代际重建通过 `recycling → subscribed` 恢复，TqApi 连接异常由 adapter 内部恢复时，已建立的流先收到 `upstream_disconnected`，恢复期间新接入的流不回放缓存，均按 `subscribed → quote` 恢复；gateway 与 adapter 连接断开则发 `upstream_disconnected`，退避重连后重新收到 `subscribed`。adapter 内部 heartbeat 只作连接保活，不透传也不重置公共空闲计时；订阅 linger 仅由 adapter 管理，时长由 `TAPEHUB_TQSDK_SUBSCRIPTION_LINGER_SECONDS` 决定。首次未缓存的不存在合约可能在 HTTP 200 后以 `stream_closed/subscription_failed` 结束；已命中负缓存时则在响应头前直接返回 422 `INVALID_REQUEST` JSON。无存活代际的 non-existent 退避期间，未命中负缓存的新 TqSdk K 线、REST 快照和流均在入口立即返回 429 `CONCURRENCY_LIMIT`（reason=`recycling_backoff`），不会排队、自动等待或耗尽首状态超时；负缓存命中仍按前述规则直接返回 422，其他代际重建期间的 K 线仍为有界等待。

## 标的解析

<!-- BEGIN GENERATED: resolve-requests -->
```http
GET /v1/instruments/resolve?q=000001&asset_type=index
GET /v1/instruments/resolve?q=AAPL&exchange=NASDAQ
GET /v1/instruments/resolve?q=CU
GET /v1/instruments/resolve?q=CU2701
```
<!-- END GENERATED: resolve-requests -->

`q` 必填，`asset_type`/`exchange` 可选。响应恒为 200（含空候选），多候选时 `ambiguous=true`。规则：

- 标准代码：大写归一回显并标记可确定的 asset_type；US/HK 为 `stock`，CN 六位证券代码按代码段标记，GLOBAL 按下方 Forex/Crypto 规则校验并标记。所有标准候选还必须通过 `standard_instruments` 组合及符号校验；无法确定合法 asset_type 时返回空候选。
- 六位 CN 证券代码：按本节末尾的号段表生成候选，长号段优先匹配；一条规则声明多个候选时全部返回，可用 asset_type/exchange 收窄。
- CN 衍生品标准代码：1~2 位字母为 `continuous`（可显式传 `weighted-index` 区分），1~2 位字母加两位年份和两位月份为 `contract`，月份只允许 `01~12`。contract/continuous/weighted-index 必须命中 `configs/instrument_rules.yaml` 的品种表且交易所一致，未收录或不匹配均返回空候选；两位年份不用于判断合约是否挂牌或过期。
- 裸 CN 期货代码：已收录品种可生成主连和合约候选，如 `CU` → `CN-SHFE-CU`（continuous）、`CU2701` → `CN-SHFE-CU2701`（contract）；主连可显式传 `asset_type=weighted-index`。未收录品种不生成候选，月份约束与标准代码相同。
- CN 期权标准代码：品种和月份后加 C/P 和多位行权价。商品期权复用 `cn_futures.products` 校验品种归属；期权专属品种使用 `cn_options.products`。品种必须已收录且交易所一致，再由 `standard_instruments` 中该交易所声明的期权类型区分 `commodity-option` 与 `index-option`，未收录或不匹配均返回空候选。SSE 1 开头、SZSE 9 开头的八位数字为 `etf-option`。这些规则不证明实际期权合约存在，也不生成裸期权候选。
- 1~5 位数字：港股补零至五位，asset_type 为 `stock`。
- 美股只经显式入口生成：完整 US 标准码直接回显（symbol 为 1~5 位字母，可带单字母 class-share 后缀，如 `BRK.B`）；`AAPL.US` 生成 NYSE/NASDAQ/CBOE 三候选；裸 ticker 仅在 `exchange=NYSE/NASDAQ/CBOE` 时生成该交易所的单候选，如 `AAPL&exchange=NASDAQ`。无美国交易所参数的裸 `AAPL`、`BRK.B` 不生成美股候选；单独传 `asset_type=stock` 或 `exchange=AMEX/OTC/IEX` 不开启裸 ticker 解析，AMEX/OTC/IEX 完整标准码也因不在 `standard_instruments` 中而返回空候选。
- Forex/Crypto 的识别正则、候选市场/交易所/资产类型均由 `configs/instrument_rules.yaml` 声明，裸代码和标准代码共用同一套配置，如 `USDJPY` → `GLOBAL-OTC-USDJPY`、`BTCUSD` → `GLOBAL-CRYPTO-BTCUSD`、`1000SHIBUSD` → `GLOBAL-CRYPTO-1000SHIBUSD`；币种约束见下方请求规范。
- 同一裸代码同时符合多类规则时生成多候选，可用 asset_type/exchange 收窄；例如 `AUDUSD` 同时符合 Forex 与 Crypto 的结构规则。
- 支持 `600000.SH`、`sh600000` 等常见前后缀。

六位 CN 证券代码的号段规则由 `configs/instrument_rules.yaml` 声明：

<!-- BEGIN GENERATED: instrument-cn-securities -->
| 号段 | 候选（交易所 / asset_type） |
| --- | --- |
| `000` | `SZSE` / `stock`、`SSE` / `index` |
| `001`、`002`、`003`、`3` | `SZSE` / `stock` |
| `159` | `SZSE` / `etf` |
| `399` | `SZSE` / `index` |
| `899` | `BSE` / `index` |
| `92`、`4`、`8` | `BSE` / `stock` |
| `5` | `SSE` / `etf` |
| `6` | `SSE` / `stock` |
<!-- END GENERATED: instrument-cn-securities -->

解析只做格式推导、清单归属检查和候选类型标注，不验证标的存在；行情请求仍须显式携带 asset_type。合法月份不证明具体合约已经挂牌或仍然有效，品种清单也不代表任一 Provider 的支持范围。品种清单、月份检查和货币对识别配置同时用于本接口与 bars/quotes/stream 的标准码入口校验；Provider 的能力与映射白名单仍独立生效，组合合法不代表任一 Provider 都支持。

响应字段：

<!-- BEGIN GENERATED: resolve-response-fields -->
| 字段 | 类型 | 必有 | 说明 |
| --- | --- | --- | --- |
| `data` | object | 是 | 解析结果 |
| `data.query` | string | 是 | 解析用的查询串 |
| `data.ambiguous` | boolean | 是 | 候选是否多于一个 |
| `data.candidates` | array<object> | 是 | 按格式推导的候选；不验证标的是否存在 |
| `data.candidates[].instrument` | string | 是 | 标准代码，统一大写 |
| `data.candidates[].market` | string | 是 | 市场代码 |
| `data.candidates[].exchange` | string | 是 | 交易所代码 |
| `data.candidates[].symbol` | string | 是 | 品种代码 |
| `data.candidates[].asset_type` | string | 是 | 推导出的资产类型 |
| `meta` | object | 是 | 请求归属信息 |
| `meta.request_id` | string | 是 | 请求追踪 ID，与 `X-Request-ID` 响应头一致 |
| `meta.generated_at` | string | 是 | 响应时刻，统一北京时间 |
<!-- END GENERATED: resolve-response-fields -->

## 请求规范

### instrument

格式 `{market}-{exchange}-{symbol}`，大小写不敏感，响应统一大写，如 `CN-SSE-600000`、`US-NASDAQ-AAPL`、`GLOBAL-OTC-EURUSD`。不接受裸代码或点分三段。

三段结构以外的统一编码语义均以 `configs/instrument_rules.yaml` 为唯一事实来源，Domain 不维护市场、交易所或品种白名单。resolve 和三条行情入口按 `standard_instruments` 验证 market + exchange + asset_type 组合；Forex/Crypto 组合由各自配置段声明。CN 六位证券代码同时按号段复核交易所与资产类型，CN 期货复核品种、交易所和月份，期权及货币对复核各自符号规则。验证失败返回 422 `INVALID_REQUEST`，不会进入 Provider 路由或调用。组合合法不等于具体标的存在，也不等于任一 Provider 支持。

Forex/Crypto 的入口识别以 `instrument_rules.yaml` 为准。默认 Forex symbol 为无 `/` 的六字母组合，前 3 位为 base、后 3 位为 quote；二者必须不同，且均属于下表列出的币种，如 `GLOBAL-OTC-AUDUSD`。默认 Crypto symbol 为非空字母或数字 base 加 `USD`，如 `GLOBAL-CRYPTO-BTCUSD`、`GLOBAL-CRYPTO-1000SHIBUSD`。base/quote 由 YAML 正则的命名捕获组提取并传递给 Provider，不在代码中另设拆码规则。默认规则下 symbol 不含 `/`，Crypto quote 只允许 `USD`；Provider 可使用更窄的独立白名单。品种段总长仍不得超过 32 字符。

Forex 允许的币种：

<!-- BEGIN GENERATED: instrument-forex-currencies -->
| Forex 允许的币种 |
| --- |
| `AUD`、`CAD`、`CHF`、`CNY`、`EUR`、`GBP`、`HKD`、`JPY`、`NZD`、`USD` |
<!-- END GENERATED: instrument-forex-currencies -->

公共接口可用的 market/exchange 以 `standard_instruments` 为准，见下表。CN 的 CSI 与 US 的 AMEX/OTC/IEX 不声明任何合法资产组合，三段结构可解析也会被统一验证拒绝。Provider 接入范围可以是更窄子集，由其能力/映射白名单拒绝。

<!-- BEGIN GENERATED: instrument-markets -->
| market | exchanges |
| --- | --- |
| CN | BSE、CFFEX、CZCE、DCE、GFEX、INE、SHFE、SSE、SZSE |
| GLOBAL | CRYPTO、OTC |
| HK | HKEX |
| US | CBOE、NASDAQ、NYSE |
<!-- END GENERATED: instrument-markets -->

三类期权的交易所范围见下表。结构期权 symbol 为 `{品种}{YYMM}{C/P}{行权价}`，如 `CU2701C102000`；带连字符的写法与 CZCE 三位月码不合法。`contract` × CZCE 必须四位年月，如 `CN-CZCE-MA2701`，由 THS 适配器还原上游三位月码。

<!-- BEGIN GENERATED: instrument-options -->
| asset_type | exchanges |
| --- | --- |
| `commodity-option` | CZCE、DCE、GFEX、INE、SHFE |
| `etf-option` | SSE、SZSE |
| `index-option` | CFFEX |
<!-- END GENERATED: instrument-options -->

### asset_type

必填，不根据代码推断。合法值见下表；合法标准类型不等于任一 Provider 都支持。

<!-- BEGIN GENERATED: asset-types -->
| asset_type | 含义 |
| --- | --- |
| `commodity-option` | 商品期权 |
| `continuous` | 主连 |
| `contract` | 期货合约 |
| `crypto` | 加密货币 |
| `etf` | ETF |
| `etf-option` | ETF 期权 |
| `forex` | 外汇 |
| `index` | 指数 |
| `index-option` | 股指期权 |
| `stock` | 股票 |
| `weighted-index` | 加权指数 |
<!-- END GENERATED: asset-types -->

### variant

各 Provider 的 variant 集合、缺省 variant 与按资产类型的覆盖由 manifest 汇总生成，以能力目录为准：

<!-- BEGIN GENERATED: variant-defaults -->
| Provider | variant 集合 | default_variant | 按资产类型的覆盖 |
| --- | --- | --- | --- |
| akshare | eastmoney、sina、tencent | eastmoney | continuous → sina、contract → sina |
| alphafeed | alphafeed | alphafeed |  |
| baostock | baostock | baostock |  |
| futunn | futunn | futunn |  |
| ths | ths | ths |  |
| tickflow | tickflow | tickflow |  |
| tiingo | tiingo | tiingo |  |
| tqsdk | tqsdk | tqsdk |  |
| tushare | tushare | tushare |  |
| twelvedata | twelvedata | twelvedata |  |
<!-- END GENERATED: variant-defaults -->

缺省时使用 manifest 的按资产默认 variant，响应 meta 回显；显式 variant 严格匹配，不静默降级。

### adjust

合法值见下表。缺省时 stock/ETF 为 `qfq`，其他资产为 `none`。实际支持子集以能力目录为准，例如 THS ETF 只有 qfq，Tiingo 只有 none。

<!-- BEGIN GENERATED: adjustments -->
| adjust | 含义 |
| --- | --- |
| `hfq` | 后复权 |
| `none` | 不复权 |
| `qfq` | 前复权 |
<!-- END GENERATED: adjustments -->

### interval

使用单分量 ISO 8601 Duration，示例与各分量上限见下方两张表。`PT1M` 与 `P1M` 不同，`PT1H` 与 `PT60M` 是不同代码；不支持组合周期、P1Y 或超过月线的声明。各 Provider 只接受自身 manifest 声明的子集。

<!-- BEGIN GENERATED: interval-examples -->
| interval | 周期 |
| --- | --- |
| `PT1S` | 秒 |
| `PT1M` | 分钟 |
| `PT1H` | 小时 |
| `P1D` | 日 |
| `P1W` | 周 |
| `P1M` | 月 |
<!-- END GENERATED: interval-examples -->

<!-- BEGIN GENERATED: interval-limits -->
| 分量 | 写法 | 上限 |
| --- | --- | --- |
| 日 | `P{n}D` | 31 |
| 小时 | `PT{n}H` | 24 |
| 分钟 | `PT{n}M` | 60 |
| 月 | `P{n}M` | 1 |
| 秒 | `PT{n}S` | 60 |
| 周 | `P{n}W` | 4 |
<!-- END GENERATED: interval-limits -->

### 时间、时区与分页

- start/end 是闭区间 `[start,end]`，start 必须早于 end。
- 必须是携带时区偏移的 ISO datetime；纯日期和裸时间拒绝。
- 服务和全市场行情时间统一北京时间 `+08:00`，适配器负责上游时区转换。
- 证券 stock/index/etf 的 P1D/P1W/P1M 使用交易日周期键：保留上游交易日，公共 timestamp 统一为该日北京时间 00:00，不是盘中成交时刻；外汇、期货及分钟族仍按各自上游时间口径转换。
- 上游只按日期过滤时，标准化后再次做闭区间复核；因此美股 end 当日 00:00 能包含该交易日日线。
- offset ≥ 0，limit ≥ 1 且不超过 `TAPEHUB_MAX_LIMIT`；统一在内存分页，不落盘。

## 数值与扩展字段

价格原值按各 Provider 文档透出；股票 volume 单位为股，amount 为对应市场原币成交额，不做汇率换算。缺失、NaN、Inf 统一为 JSON `null`，不用 0 冒充。Provider 特有字段只经 `extensions` 白名单：THS/AlphaFeed/TickFlow/Tushare/AkShare/Baostock/TqSdk 按能力带出前收盘、涨跌幅、持仓量等白名单字段，Tiingo/Twelve Data bars 无扩展字段；逐家白名单见 [providers/](providers/) 文档。Python adapter 不透传原始 DataFrame 或未白名单字段。

## 错误处理

<!-- BEGIN GENERATED: error-response -->
```json
{
  "error": {
    "code": "UNSUPPORTED_CAPABILITY",
    "details": {
      "provider": "futunn"
    },
    "message": "Provider does not declare quote streaming.",
    "request_id": "req_sample"
  }
}
```
<!-- END GENERATED: error-response -->

<!-- BEGIN GENERATED: error-response-fields -->
| 字段 | 类型 | 必有 | 说明 |
| --- | --- | --- | --- |
| `error` | object | 是 | 统一错误包络；响应头发出前的失败都用它表达 |
| `error.code` | string | 是 | 错误码，取值与 HTTP 状态见错误码表 |
| `error.message` | string | 是 | 受控的错误描述，不含上游原始异常与凭据 |
| `error.request_id` | string | 是 | 请求追踪 ID，与 `X-Request-ID` 响应头一致 |
| `error.details` | object | 是 | 受控的错误细节，常见键有 `provider`、`reason`、`retry_after`；无细节时为空对象 |
<!-- END GENERATED: error-response-fields -->

<!-- BEGIN GENERATED: error-codes -->
| 错误码 | HTTP | 含义 |
| --- | --- | --- |
| CLIENT_RATE_LIMITED | 429 | 入站固定窗口限流 |
| CONCURRENCY_LIMIT | 429 | 网关侧在飞上游调用达到上限（可按 Provider 分组），或 Python adapter/TqSdk Runtime 侧在飞请求达到上限 |
| INVALID_REQUEST | 422 | 参数或标准代码校验失败 |
| METHOD_NOT_ALLOWED | 405 | 已知路径但方法不匹配，响应携带端点允许的 `Allow` 方法 |
| NOT_FOUND | 404 | 未知路径 |
| NO_PROVIDER_AVAILABLE | 409 | auto 无可用候选 |
| PROVIDER_DISABLED | 409 | Provider 被禁用、凭据不完整，或远程 adapter 未注册/租约过期（后两者 `details.reason` 为 `adapter_not_registered` 或 `adapter_heartbeat_expired`） |
| PROVIDER_NOT_FOUND | 404 | Provider 不存在 |
| PROVIDER_NOT_IMPLEMENTED | 501 | 显式启用后运行前提仍缺失，如私钥不可读 |
| QUOTE_NOT_READY | 408 | Tiingo/Twelve Data/TqSdk 冷订阅首包未就绪 |
| STREAM_LIMIT_REACHED | 429 | SSE 客户端达到上限 |
| UNAUTHORIZED | 401 | 入站 API Key 缺失/错误 |
| UNSUPPORTED_CAPABILITY | 422 | 能力/operation/流不支持 |
| UPSTREAM_ERROR | 502 | 上游其他错误或契约违背 |
| UPSTREAM_RATE_LIMITED | 429 | 上游限频 |
| UPSTREAM_SUBSCRIPTION_LIMIT | 429 | Tiingo/Twelve Data 并发订阅 symbol 达到软上限 |
| UPSTREAM_TIMEOUT | 504 | 上游整体超时 |
<!-- END GENERATED: error-codes -->

SDK/上游原始异常和凭据不穿透 API。`details.retry_after` 存在时为有限、非负的数值秒数，表示本地建议的最早重试间隔，不保证上游届时恢复；上游未提供可靠恢复时间时不伪造该字段。
