# AlphaFeed（alphafeed）

海外市场行情 REST API 接入：CN/HK/US 个股 + CN 指数/ETF 与 US ETF 的日/周/月 K 线与实时快照。

## 概要

- 接入方式：官方 REST API（`GET https://api.alphafeed.org/v1/klines` / `GET /v1/quotes`），官方文档 <https://docs.alphafeed.org/zh-hans/>；
- Go 实现：直连 REST，经共享 `http.Client` 与 `context.Context`；认证经 `X-API-Key` 请求头（上游另支持 `api_key` 查询参数，网关不使用，Key 不进入 URL 与日志）；
- 凭据：`TAPEHUB_ALPHAFEED_API_KEY`，只经内存使用。未配置时不启用（能力目录仍可见 `enabled=false`），显式请求返回 `PROVIDER_DISABLED`；环境变量全表见 ../operations.md；
- 变体体系：单接口 Provider，变体与 `default_variant` 均为 `alphafeed`；缺省请求即可路由，也可显式传 `variant=alphafeed`。

## 能力与上游映射

以 `configs/providers/alphafeed.yaml` 的 capabilities/operations 为准（六维 match 全显式枚举）：

| data_type | 市场 | asset_type | 变体 | 上游接口 | 周期 | adjust | 标准字段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| bars | CN/HK/US | stock | alphafeed | `GET /v1/klines` | P1D/P1W/P1M | none/qfq/hfq | open/high/low/close/volume/amount |
| bars | CN | index | alphafeed | `GET /v1/klines` | P1D/P1W/P1M | none | open/high/low/close/volume/amount |
| bars | CN | etf | alphafeed | `GET /v1/klines` | P1D/P1W/P1M | none/qfq/hfq | open/high/low/close/volume/amount |
| bars | US | etf | alphafeed | `GET /v1/klines` | P1D/P1W/P1M | none/qfq/hfq | open/high/low/close/volume/amount |
| quotes | CN/HK/US | stock | alphafeed | `GET /v1/quotes?symbols=…` | —（快照无周期） | —（快照无复权） | timestamp/last_price/volume/amount |
| quotes | CN | index/etf | alphafeed | `GET /v1/quotes?symbols=…` | — | — | timestamp/last_price/volume/amount |
| quotes | US | etf | alphafeed | `GET /v1/quotes?symbols=…` | — | — | timestamp/last_price/volume/amount |

历史覆盖（history.start，北京时间零点；三市场周期集相同但历史深度不同，故 bars 按市场拆块声明）：

| 市场 | 资产 | history.start |
| --- | --- | --- |
| CN | stock | 1990-12-19T00:00:00+08:00 |
| HK | stock | 2000-01-01T00:00:00+08:00 |
| US | stock | 2000-01-01T00:00:00+08:00 |

CN index/etf 与 US etf 的 history.start 未声明（null）。

quotes 为快照能力：interval/adjust 维度无意义，capabilities 与 operations match 中显式空/null。

## 标的代码映射

标准代码 `{market}-{exchange}-{symbol}` → 上游 `代码.市场后缀`。HK/US 为市场级后缀（exchange 段不参与上游语义），CN 按交易所段消歧：

| 市场 | exchange 段 | 后缀 | 示例 |
| --- | --- | --- | --- |
| CN | SSE | SH | CN-SSE-600519 → 600519.SH |
| CN | SZSE | SZ | CN-SZSE-000001 → 000001.SZ |
| CN | BSE | BJ | CN-BSE-920047 → 920047.BJ |
| HK | — | HK | HK-HKEX-00700 → 00700.HK |
| US | — | US | US-NASDAQ-AAPL → AAPL.US |

词汇表内但本 Provider 未接入的组合（如 CN 的 CSI/期货交易所段）与未支持市场明确拒绝（`UNSUPPORTED_CAPABILITY`），不透传上游。

## 周期 / 复权 / 单位映射

- 周期映射：`P1D→1d`、`P1W→1w`、`P1M→1M`（月线 `1M` 区别于分钟 `1m`）；上游按毫秒时间戳过滤（`start_time`/`end_time` 含端点），`count` 恒传单次上限 10000；
- 不声明的周期及原因：分钟族（1m~60m）需上游套餐单独开通「分钟K线权限」；季线 `1Q` 无法用 ISO 8601 Duration 表达；年线 `1Y` 超出项目周期上界；
- 复权映射：`qfq→forward`（前复权）、`hfq→backward`（后复权）、`none→none`；上游另有 `forward_additive`/`backward_additive` 差值加法变体，不对外暴露。上游默认 forward、period 默认 1d、count 默认 100，适配器始终显式传参；
- 个股与 ETF 三种复权均生效，复权锚定为上游全序列端点而非查询窗口端点；指数无复权，仅声明 none；
- 单位：无换算，上游 volume/amount 原值透出；CN 指数/ETF 口径 `vol` 手、`amount` 元。HK/US 日线 `amount` 上游原值 0 表示无成交额数据，映射为 null。

## 上游行为

- 时间戳口径：K 线 `timestamp` 为毫秒；CN/HK 日线为北京时间零点，US 日线先按美东零点确定交易日，证券日/周/月线最终统一为该交易日北京时间零点。周线根=周内最后交易日、月线根=月内最后交易日，与 futunn 的周首日/自然月首日口径不同，跨源周/月线根日期不可直比；
- K 线响应为列式结构（`{data: {timestamp[], open[], …}}` 各数组等长、同下标对应同一根 K 线）；缺失值与 NaN 统一映射 null；主字段列缺失或不等长 loud 失败（`UPSTREAM_ERROR`）；
- 指数/ETF 与个股共用同一 klines 端点和代码映射；HK/US 指数不声明；
- 截断/分页：上游单次上限 10000 根，达到上限时无法确认是否被截断，标记 `meta.partial=true`；统一分页由共享 `PaginateBars` 完成，闭区间 `[start, end]` 在标准化后精确复核；
- 批量包装 `{symbol: 列式数据}` 多 key 形态无法判定唯一标的，显式拒绝；
- 传输不跟随重定向，响应上限 64 MiB，超限显式报错而非按非 JSON 处理。

## 错误映射

- 上游 429（响应含 `retry_after_ms`）→ `UPSTREAM_RATE_LIMITED`（`retry_after_ms` 可得时透传 details）；
- 401（API Key 无效或缺失）/403（套餐无权限）等其余上游异常统一 `UPSTREAM_ERROR`（原始错误体不穿透 API）；
- 无效标的上游返回 200 空 data：按契约违背抛 `UPSTREAM_ERROR`。

## 快照与流式

- 快照（`GET /v1/quotes?symbols=…`）：网关为单标的快照语义、单元素 symbols 调用；
- CN 指数/ETF（SSE/SZSE）与 US ETF（NYSE/NASDAQ）快照与 stock 快照共用统一 quotes 端点，行结构同形；`ext.type` 不在白名单、不透出；CN 指数行 `ext` 无 `turnover_rate`；US ETF 快照 `amount` 为真实成交额（与 US bars 日线 `amount` 缺失哨兵口径不同）；快照时间戳为最近交易日收盘时刻（CN 15:00、US 美东 16:00，北京时间归一）；
- 标准字段：`timestamp`/`last_price`/`volume`/`amount`；五档盘口上游无源字段恒 null；比例类扩展字段为小数比例（1% = 0.01）；
- 交付模型：纯 REST 单次调用语义，无推送接口，无首包超时/`QUOTE_NOT_READY`（调用失败统一 `UPSTREAM_ERROR`）；
- 流式：不实现，`/v1/market/quotes/stream` 路由到 alphafeed 返回 `UNSUPPORTED_CAPABILITY`。

## 缺省路由参与

参与组合与回退顺序统一见[运维文档的内置回退链](../operations.md#内置回退链)，本文不复述 order 列表。凭据缺失时 auto 跳过，执行失败不换源。

## extensions 白名单

- bars：`prev_close`（前收盘价，上游可选字段，存在且非空时透出）；
- quotes 顶层：`region`（市场区域，字符串）、`prev_close`/`open`/`high`/`low`（数值）；
- quotes `ext` 块：`name`（标的名称，字符串）、`amplitude`/`change_amount`/`change_pct`/`turnover_rate`（数值，比例为小数）；`ext.type` 不在白名单、不透出。
