# AlphaFeed（alphafeed）

海外市场行情 REST API 接入：CN/HK/US 三市场个股 + CN 指数/ETF 与 US ETF 日/周/月 K 线与实时快照，HK 个股 K 线、HK/US 个股快照、CN 指数/ETF 与 US ETF K 线与快照的缺省源。

## 概要

- 接入方式：官方 REST API（`GET https://api.alphafeed.org/v1/klines` / `GET /v1/quotes`），官方文档 <https://docs.alphafeed.org/zh-hans/>（按官方文档逐参数核实）；
- Go 实现：直连 REST，经共享 `http.Client` 与 `context.Context`；认证经 `X-API-Key` 请求头（官方亦支持 `api_key` 查询参数，网关不使用——Key 不进入 URL 与日志）；
- 凭据：`TAPEHUB_ALPHAFEED_API_KEY`，只经内存使用（禁止写入代码/manifest/日志/异常响应）。未配置时不启用（能力目录仍可见 `enabled=false`），显式请求返回 `PROVIDER_DISABLED`；环境变量全表见 ../operations.md；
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

| 市场 | history.start | 规则（实测） |
| --- | --- | --- |
| CN | 1990-12-19T00:00:00+08:00 | 实测首根=上交所开业日 |
| HK | 2000-01-01T00:00:00+08:00 | HK 同 US 归一 |
| US | 2000-01-01T00:00:00+08:00 | 实测早于 2000-01-01 归一（首根实测 1962-01-02） |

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

- 周期映射：`P1D→1d`、`P1W→1w`、`P1M→1M`（官方枚举核实；月线 1M 区别于分钟 1m）；上游按毫秒时间戳过滤（`start_time`/`end_time` 含端点），`count` 恒传单次上限 10000；
- 不声明的周期及原因：分钟族（1m~60m）需上游套餐单独开通「分钟K线权限」；季线 `1Q` 无法用 ISO 8601 Duration 表达；年线 `1Y` 超出项目「最大支持到月线」的周期上界；
- 复权映射：`qfq→forward`（前复权）、`hfq→backward`（后复权）、`none→none`；上游另有 `forward_additive`/`backward_additive` 差值加法变体，不对外暴露。上游自身默认 forward、period 默认 1d、count 默认 100，均与网关声明默认值无关，适配器始终显式传参；
- 复权生效结论（实证）：CN/HK/US 个股三复权生效、CN/US ETF 三复权生效（复权锚定为上游全序列端点而非查询窗口端点，hfq 与 qfq 差常数比例 ≈0.5476）、指数无复权仅声明 none；
- 单位：无换算，上游 volume/amount 原值透出；CN 指数/ETF 口径 `vol` 手、`amount` 元（与 tushare 同窗互证）；HK/US 日线 `amount` 上游原值 0（无成交额数据，按原值透出、非缺失 null）。

## 上游行为定案

- 时间戳口径：K 线 `timestamp` 为毫秒；CN/HK 日线为北京时间零点，US 日线为美东零点（归一化北京时间随夏令时在 12:00/13:00 漂移）；输出统一北京时间 `+08:00`。周线根=周内最后交易日键位、月线根=月内最后交易日键位——与 futunn 的周首日/自然月首日口径不同，跨源周/月线根日期不可直比；
- K 线响应为列式结构（`{data: {timestamp[], open[], …}}` 各数组等长、同下标对应同一根 K 线）；缺失值与 NaN 统一映射 null（不用 0 冒充）；主字段列缺失或不等长 loud 失败（`UPSTREAM_ERROR`）；
- CN 指数/ETF 与 US ETF 扩容（实证）：统一 klines 端点对指数/ETF 代码不做证券类型路由拒绝，代码映射与 stock 完全共用，映射层零分支；HK/US 指数无覆盖（10 个候选符号 instruments 未收录，防御性直测空），维持不声明；
- 截断/分页：上游单次上限 10000 根，达到上限时无法确认是否被截断，诚实标记 `meta.partial=true`；统一分页由共享 `PaginateBars` 完成，闭区间 `[start, end]` 在标准化后精确复核；
- 错误指纹（官方文档核实 + 实证）：
  - 上游 429（响应含 `retry_after_ms`）→ `UPSTREAM_RATE_LIMITED`（HTTP 429，`retry_after_ms` 可得时透传 details）；
  - 401（API Key 无效或缺失）/403（套餐无权限）等其余上游异常统一 `UPSTREAM_ERROR`（原始错误体不穿透 API）；
  - 无效标的上游返回 200 空 data（实测）：适配器按契约违背抛 `UPSTREAM_ERROR`（不静默返回空结果）；
- 批量包装防御：`{symbol: 列式数据}` 多 key 形态无法判定唯一标的，显式拒绝（不静默取第一个）。

## 快照与流式

- 快照（`GET /v1/quotes?symbols=…`）：网关为单标的快照语义、单元素 symbols 调用；
- 快照扩容（实证）：统一 quotes 端点对 CN 指数/ETF（SSE/SZSE 两交易所段）与 US ETF（NYSE/NASDAQ 两交易所段）端到端放行，行结构与 stock 快照完全同形；`ext.type` 维持 `cn_equity`/`us_equity` 不区分证券类型（本就不在白名单）；CN 指数行 `ext` 无 `turnover_rate`；US ETF 快照 `amount` 为真实成交额（与 US bars 日线 `amount` 原值 0 口径不同）；快照时间戳为最近交易日收盘时刻（CN 15:00、US 美东 16:00，北京时间归一）；
- 标准字段：`timestamp`/`last_price`/`volume`/`amount`；五档盘口上游无源字段恒 null（不用 0 冒充）；比例类扩展字段为小数比例（1% = 0.01）；
- 交付模型：纯 REST 单次调用语义——无推送接口，无首包超时/`QUOTE_NOT_READY`（调用失败统一 `UPSTREAM_ERROR`）；
- 流式：不实现，`/v1/market/quotes/stream` 路由到 alphafeed 返回 `UNSUPPORTED_CAPABILITY`（与 tickflow 一致）。

## 缺省路由参与

当前回退链顺序以 `configs/routing.yaml` 为准，本文不复述 order 列表。参与组合与角色：

- bars CN stock / CN index / CN etf：凭据型回退位（免费无凭据的 ths 居首）；
- bars HK stock：缺省；
- bars US stock / US etf：twelvedata 之后回退；
- quotes CN stock / CN index / CN etf：回退位（ths 居首）；
- quotes HK stock / US stock / US etf：缺省。

## extensions 白名单

- bars：`prev_close`（前收盘价，上游可选字段，存在且非空时透出）；
- quotes 顶层：`region`（市场区域，字符串）、`prev_close`/`open`/`high`/`low`（数值）；
- quotes `ext` 块：`name`（标的名称，字符串）、`amplitude`/`change_amount`/`change_pct`/`turnover_rate`（数值，比例为小数）；`ext.type`（如 `cn_equity`）不在白名单、不透出。
