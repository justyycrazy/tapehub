# Twelve Data（twelvedata）

全球行情数据商 Twelve Data 的适配器：GLOBAL 外汇/加密货币与美股（个股/ETF）历史 K 线（REST），GLOBAL 外汇/加密货币实时快照与 SSE 流（WS 订阅缓存，快照与流同源）。

## 概要

- 接入方式：历史 K 线走官方 REST API（`GET https://api.twelvedata.com/time_series`），快照与实时流走官方 WebSocket API（`wss://ws.twelvedata.com/v1/quotes/price`），官方文档 <https://twelvedata.com/docs/>；
- Go 实现：直连 REST + WebSocket，经共享 `http.Client` 与 `context.Context`；REST 认证经 `Authorization: apikey <key>` 请求头（官方文档推荐的两种形态之一，Key 不进入 URL 与日志），WS 认证经连接 URI 查询参数 `apikey`（上游 WS 约定，错误日志脱敏）；
- 凭据变量：`TAPEHUB_TWELVEDATA_API_KEY`（历史与实时共用；只经内存使用，绝不写日志）；未配置时默认不启用——能力目录仍可见（`enabled=false`），auto 路由跳过，显式请求返回 `PROVIDER_DISABLED`；
- 变体体系：单接口 Provider，`variants` 与 `default_variant` 均为 `twelvedata`——缺省请求即可路由，也可显式传 `variant=twelvedata`；
- 本文只记录本 Provider 专属行为：跨 Provider 通用 API 约定见 [api.md](../api.md)，环境变量全表见[运维文档](../operations.md#环境变量)，缺省回退链以 `configs/routing.yaml` 为准，其可读形式见[内置回退链](../operations.md#内置回退链)。

## 能力声明

下表由 `tools/docgen` 从 `configs/providers/twelvedata.yaml` 生成；`—` 表示该维度对此能力无意义。全部 bars 组合调用同一上游接口 `GET /time_series`（美股额外显式传 `exchange` 与 `adjust`），全部 quotes 组合的上游接口为 WS `subscribe` 动作的 `price` 事件推送（快照读订阅缓存，流式直读事件）。

<!-- BEGIN GENERATED: twelvedata-capabilities -->
| data_type | market | asset_type | variant | interval | adjust | delivery | exchanges | operation | 标准字段 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| bars | GLOBAL | forex | twelvedata | PT1M、PT5M、PT15M、PT30M、PT45M、PT1H、PT2H、PT4H、PT8H、P1D、P1W、P1M | none | rest |  | time_series | open、high、low、close |
| bars | GLOBAL | crypto | twelvedata | PT1M、PT5M、PT15M、PT30M、PT45M、PT1H、PT2H、PT4H、PT8H、P1D、P1W、P1M | none | rest |  | time_series | open、high、low、close |
| bars | US | stock | twelvedata | PT1M、PT5M、PT15M、PT30M、PT45M、PT1H、PT2H、PT4H、PT8H、P1D、P1W、P1M | none、qfq | rest |  | time_series | open、high、low、close、volume |
| bars | US | etf | twelvedata | PT1M、PT5M、PT15M、PT30M、PT45M、PT1H、PT2H、PT4H、PT8H、P1D、P1W、P1M | none、qfq | rest |  | time_series | open、high、low、close、volume |
| quotes | GLOBAL | forex、crypto | twelvedata | — | — | rest、sse |  | quote | timestamp、last_price |
<!-- END GENERATED: twelvedata-capabilities -->

历史覆盖（北京时间零点）：

<!-- BEGIN GENERATED: twelvedata-history -->
| data_type | market | asset_type | variant | 历史覆盖 |
| --- | --- | --- | --- | --- |
| bars | GLOBAL | forex | twelvedata | PT1M → 2020-04-01 起；PT5M → 2020-03-01 起；PT15M、PT30M、PT45M、PT1H、PT2H、PT4H、PT8H → 2020-01-01 起；P1D → 2003-12-01 起；P1W、P1M → 2000-01-01 起 |
| bars | GLOBAL | crypto | twelvedata | PT1M → 2020-04-01 起；PT5M → 2020-03-01 起；PT15M → 2020-02-01 起；PT30M、PT45M、PT1H、PT2H、PT4H、PT8H、P1D、P1W、P1M → 2020-01-01 起 |
| bars | US | stock | twelvedata | PT1M → 2020-04-01 起；PT5M → 2020-02-01 起；PT15M、PT30M、PT45M → 2019-11-01 起；PT1H → 2019-02-01 起；PT2H、PT4H、PT8H → 2019-07-01 起；P1D、P1W、P1M → 2000-01-01 起 |
| bars | US | etf | twelvedata | PT1M → 2020-04-01 起；PT5M、PT15M、PT30M、PT45M、PT1H、PT2H、PT4H、PT8H → 2020-02-01 起；P1D、P1W、P1M → 2000-01-01 起 |
| quotes | GLOBAL | forex、crypto | twelvedata | — |
<!-- END GENERATED: twelvedata-history -->

- 上游 values 元素字段（datetime/open/high/low/close/volume）均为**字符串**，标准化为数值；缺失/NaN → `null`；
- history.start 为保守声明：早于 2000-01-01 的 forex/US 历史按 2000-01-01 声明，早于 2020-01-01 的 crypto 历史按 2020-01-01 声明，其余对齐月首；
- crypto 的 volume 上游可能缺失 → `null`（能力 fields 不含 volume）。

## 标的代码映射

- 外汇：`GLOBAL-OTC-EURUSD → symbol "EUR/USD"`（默认标准代码为六字母无分隔形式，base/quote 均须属于统一 YAML 规则声明的币种且不同，币种清单见 [api.md](../api.md#instrument)；适配器使用统一 YAML 规则捕获的 base/quote 还原斜杠；exchange 段限定 `OTC`——场外聚合报价）；
- 加密货币：`GLOBAL-CRYPTO-BTCUSD → symbol "BTC/USD"`（默认标准代码为非空字母或数字 base 加 `USD`；base/quote 同样来自统一规则捕获，不由适配器写死 quote；exchange 段限定 `CRYPTO`；不支持交易所专属对与 `exchange` 筛选参数）；
- 美股：`US-NASDAQ-AAPL → symbol=AAPL + exchange=NASDAQ`（交易所原生 ticker 原样透传 + 显式传 `exchange` 消歧同名 ticker）；
  - 各资产类型接受的 exchange 段见[实现事实表](#实现事实)；OTC 粉单（数据质量差）与 IEX（目录仅 65 个标的）不接入；
- 拒绝范围：仅支持能力声明中的资产类型与命名空间，其余抛 `UNSUPPORTED_CAPABILITY`；**CN/HK 不声明**——上游免费档（Basic）可用标的各仅 1 个（其余为 Pro/Venture 门槛 404），且官方交易所页标注 XSHG/XSHE 为 EOD-only。

## 周期 / 复权 / 单位映射

- 周期代码见事实表；周期代码之间不做换算，`PT1M` ≠ `P1M`；
- 复权映射（仅美股资产类型传参；外汇/加密货币无复权概念不传）：上游代码见事实表，其中 `qfq` 对应上游的拆股+分红前复权，除息日前历史回溯调整——与国内「前复权含分红」口径一致；`hfq` 上游无等价物，能力不声明；
- **参数名陷阱**：上游 REST 只认 `adjust`，传 `adj` 会被静默忽略落回上游默认（=splits 仅拆股）；不传时上游默认 splits，因此美股始终显式传参；
  - etf 复权同 stock 生效；需要原始价请显式传 `adjust=none`；
- 单位换算：外汇/加密货币无成交量——标准 `volume` 为 `null`（能力 fields 不含 volume）；美股 `volume` 有值；`amount` 上游无字段恒 `null`；上游数值均为字符串，标准化后**原值透出**，不做二次换算。

## 上游行为

- 单次上限：`outputsize` 的上限见事实表，适配器显式传最大值（上游默认仅 30）；上游按日期范围过滤，适配器标准化后按闭区间 `[start, end]` 复核；返回数量达上限且最早一根仍晚于请求 `start` 时更早数据取不到——`meta.partial=true` 且 `warnings` 提示；
- 排序：显式传 `order=asc`；本地仍统一升序排序后分页（统一契约兜底）；
- bar 时间墙钟口径按资产类型区分：
  - 外汇按 **Australia/Sydney**（AEDT/AEST 随夏令时切换）；加密货币按 **UTC**；美股按 **America/New_York**（EST/EDT 随夏令时切换）；
  - 日线/周线/月线上游强制返回交易所本地 date-only 时间（零点）。美股证券先确定交易日，公共周期键最终为该日北京时间 00:00；外汇/加密货币保留各自时间口径。Go 侧内嵌 IANA 时区库（`time/tzdata`），不依赖运行环境 tzdata；
  - `start_date`/`end_date` 为上游口径墙钟 `YYYY-MM-DDTHH:MM:SS`（无时区后缀），由适配器从北京时间转换后显式传递；
- 已知数据源差异：外汇 `1h` 与 `1day` 数据源不一致——任何日切窗口的 1h 聚合都无法精确还原 `1day` 的 OHLC，需要日线请直接请求 `P1D`；加密货币 `1h` 聚合可完美还原 `1day`（UTC 0 点日切）；
- 区间无数据行为：上游返回 400（指纹 "No data is available on the specified dates"）而非空列表——适配器按指纹归一化为**空结果**，不作为错误；
- 错误映射：
  - 错误响应 JSON `{code, message, status:"error"}`；429「API request limit reached for your key」→ `UPSTREAM_RATE_LIMITED`；
  - 401「Invalid or incorrect API key」、403（升级计划）、404（Requested data could not be found）→ `UPSTREAM_ERROR`；
  - 无效标的 → 404；其余统一 `UPSTREAM_ERROR`；
- 免费档配额（官方 Introduction 页）：REST credits 每分钟计数，Basic 计划另有每日 800 credits 上限（UTC 零点重置）；
- 显式传参原则：`interval`/`outputsize`/`order`/`start_date`/`end_date`（及美股 `exchange`/`adjust`）全部显式传递，不依赖上游默认值。
- 传输不跟随重定向，响应体上限见事实表，超限显式报错而非按非 JSON 处理。

## 实时快照与 SSE 流（WS 订阅缓存）

- 快照与流统一走 WS 订阅，不使用 REST `/quote` 与官方 SDK；
- 共享 Runtime：单一 WS 连接服务 forex+crypto（免费档限单连接，多连接互踢会陷入重连死循环）；快照（`GET /v1/market/quotes`）与流（`GET /v1/market/quotes/stream`）同源读缓存；
- 协议：`{"action": "subscribe|unsubscribe", "params": {"symbols": …}}` 单 symbol 逐条发送；订阅确认 `subscribe-status`（`fails` 非空为拒订）；同一连接上每个 symbol 只发一次订阅帧，重连或退订后重新订阅才再次发送；
- 保活与治理：客户端按事实表中的间隔发 `{"action": "heartbeat"}`（上游约 10s 无应答即断开）；任何报文刷新静默窗口，静默达到看门狗时长即判定僵死重连；断连对全部 symbol 广播 `upstream_disconnected` 后按固定退避重连重订，绝不静默断流；
- REST 快照冷订阅首包超时由 `TAPEHUB_TWELVEDATA_FIRST_SNAPSHOT_TIMEOUT` 决定，超时 408 `QUOTE_NOT_READY`；活跃订阅读缓存即时返回；引用归零后的 linger 时长见事实表，窗口内重订免上游 churn。冷流首个 `subscribed` 的等待上限由 `TAPEHUB_STREAM_FIRST_STATUS_TIMEOUT_SECONDS` 决定，超时以 `stream_closed/quote_not_ready` 结束，最后一个 pending 引用立即退订而不进入 linger；共享 symbol 仍有其他引用时不得误清状态；
- WS credit = 活跃订阅 symbol 数，上限由 `TAPEHUB_TWELVEDATA_SUBSCRIPTION_LIMIT` 决定；退订/断连即时释放、重订免费；达上限返回 429 `UPSTREAM_SUBSCRIPTION_LIMIT`，越界由上游 `subscribe-status.fails` 兜底，以 `stream_closed/subscription_failed` 终结 listener、失败化快照 waiter 并阻止失败 epoch 的迟到 tick 和重订；
- 字段口径（`price` 事件）：
  - `timestamp` 为分钟桶 Unix 秒，按 UTC 解释 → 北京时间；`last_price` 取 `price`；
  - 五档盘口、`volume`、`amount` 上游无源字段，**恒 null**（不得用 0 冒充）；
  - 缺 `timestamp`/缺可解析 `price` 属上游契约违背，返回 `UPSTREAM_ERROR`（不伪造时间或价格）。

## 缺省路由参与

GLOBAL 外汇/加密货币与美股是该 Provider 的原生能力面（分钟级全周期矩阵），CN/HK 不声明不参与。具体组合与回退顺序统一见[运维文档的内置回退链](../operations.md#内置回退链)；凭据未配置时 auto 跳过，执行失败不换源。

## 实现事实

下表由 `tools/docgen` 直接读适配器里的声明生成：响应体上限、单次上限、周期与复权代码、各资产类型接受的 exchange 段、WS 连接治理参数与 quotes 的 extensions 字段。白名单中的 `currency_base`/`currency_quote` 为基础/计价货币名称，`exchange` 为报价来源交易所或聚合名（外汇通常缺失不透出），`type` 为资产类别（如 "Physical Currency"），均为字符串字段，缺失不透出；网关注入的快照年龄字段为 linger 窗口内缓存命中时的年龄毫秒数，其余数值与嵌套字段不透出；bars 无 extensions。

<!-- BEGIN GENERATED: twelvedata-facts -->
| 项目 | 取值 |
| --- | --- |
| 单次请求的 outputsize 上限 | 5000 行 |
| 响应体上限 | 64 MiB |
| 周期代码 | `P1D` → `1day`、`P1M` → `1month`、`P1W` → `1week`、`PT15M` → `15min`、`PT1H` → `1h`、`PT1M` → `1min`、`PT2H` → `2h`、`PT30M` → `30min`、`PT45M` → `45min`、`PT4H` → `4h`、`PT5M` → `5min`、`PT8H` → `8h` |
| 复权代码 | `none` → `none`、`qfq` → `all` |
| 各资产类型接受的 exchange 段 | `crypto` → {`CRYPTO`}、`etf` → {`CBOE`、`NASDAQ`、`NYSE`}、`forex` → {`OTC`}、`stock` → {`CBOE`、`NASDAQ`、`NYSE`} |
| 请求时显式传 exchange 与 adjust 的资产类型 | `etf`、`stock` |
| quotes extensions 白名单 | `currency_base`、`currency_quote`、`exchange`、`type` |
| 网关注入的快照 extensions 字段 | `snapshot_age_ms` |
| WS 心跳间隔 | 10 秒 |
| WS 建连超时 | 20 秒 |
| WS 静默看门狗 | 45 秒 |
| WS 断连退避 | 2 秒 |
| 引用归零后的 linger 时长 | 1 分钟 |
<!-- END GENERATED: twelvedata-facts -->
