# TickFlow（tickflow）

三市场行情 REST API 接入：CN/HK/US 个股 + CN 指数/ETF 与 US ETF 日/周/月 K 线与实时快照（无状态 REST 单次调用），凭据型回退源。

## 概要

- 接入方式：REST API（`GET https://api.tickflow.org/v1/klines` / `GET /v1/quotes`），官方文档 <https://docs.tickflow.org/zh-hans/>；
- Go 实现：直连 REST，经共享 `http.Client` 与 `context.Context`；认证经 `X-Api-Key` 请求头（上游唯一认证方式）；
- 凭据：`TAPEHUB_TICKFLOW_API_KEY`，只经内存使用。未配置时默认不启用（能力目录仍可见 `enabled=false`），显式请求返回 `PROVIDER_DISABLED`；环境变量全表见[运维文档](../operations.md#环境变量)；
- 变体体系：单接口 Provider，变体与 `default_variant` 均为 `tickflow`；缺省请求即可路由，也可显式传 `variant=tickflow`。

## 能力声明

下表由 `tools/docgen` 从 `configs/providers/tickflow.yaml` 生成；`—` 表示该维度对此能力无意义。bars 按市场拆块逐市场声明（三市场周期集与复权相同、历史深度不同），各组合调用 `GET /v1/klines`；quotes 调用 `GET /v1/quotes?symbols=…`。

<!-- BEGIN GENERATED: tickflow-capabilities -->
| data_type | market | asset_type | variant | interval | adjust | delivery | exchanges | operation | 标准字段 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| bars | CN | stock | tickflow | P1D、P1W、P1M | none、qfq、hfq | rest |  | klines | open、high、low、close、volume、amount |
| bars | CN | index | tickflow | P1D、P1W、P1M | none | rest |  | klines | open、high、low、close、volume、amount |
| bars | CN | etf | tickflow | P1D、P1W、P1M | none、qfq、hfq | rest |  | klines | open、high、low、close、volume、amount |
| bars | HK | stock | tickflow | P1D、P1W、P1M | none、qfq、hfq | rest |  | klines | open、high、low、close、volume、amount |
| bars | US | stock | tickflow | P1D、P1W、P1M | none、qfq、hfq | rest |  | klines | open、high、low、close、volume、amount |
| bars | US | etf | tickflow | P1D、P1W、P1M | none、qfq、hfq | rest |  | klines | open、high、low、close、volume、amount |
| quotes | CN、HK、US | stock | tickflow | — | — | rest |  | quotes | timestamp、last_price、volume、amount |
| quotes | CN | index | tickflow | — | — | rest |  | quotes | timestamp、last_price、volume、amount |
| quotes | CN | etf | tickflow | — | — | rest |  | quotes | timestamp、last_price、volume、amount |
| quotes | US | etf | tickflow | — | — | rest |  | quotes | timestamp、last_price、volume、amount |
<!-- END GENERATED: tickflow-capabilities -->

历史覆盖（北京时间零点）：

<!-- BEGIN GENERATED: tickflow-history -->
| data_type | market | asset_type | variant | 历史覆盖 |
| --- | --- | --- | --- | --- |
| bars | CN | stock | tickflow | P1D、P1W、P1M → 1990-12-19 起 |
| bars | CN | index | tickflow | P1D、P1W、P1M → 未声明 |
| bars | CN | etf | tickflow | P1D、P1W、P1M → 未声明 |
| bars | HK | stock | tickflow | P1D、P1W、P1M → 2000-01-01 起 |
| bars | US | stock | tickflow | P1D、P1W、P1M → 2000-01-01 起 |
| bars | US | etf | tickflow | P1D、P1W、P1M → 未声明 |
| quotes | CN、HK、US | stock | tickflow | — |
| quotes | CN | index | tickflow | — |
| quotes | CN | etf | tickflow | — |
| quotes | US | etf | tickflow | — |
<!-- END GENERATED: tickflow-history -->

## 标的代码映射

标准代码 `{market}-{exchange}-{symbol}` → 上游 `代码.市场后缀`（与 alphafeed 同表）：HK/US 为市场级后缀，CN 按交易所段消歧；后缀取值见[实现事实表](#实现事实)，例如 `CN-SSE-600000 → 600000.SH`、`CN-BSE-920047 → 920047.BJ`、`HK-HKEX-00700 → 00700.HK`、`US-NASDAQ-AAPL → AAPL.US`。

词汇表内但本 Provider 未接入的组合与未支持市场明确拒绝（`UNSUPPORTED_CAPABILITY`），不透传上游。

## 周期 / 复权 / 单位映射

- 周期与复权的上游代码见事实表；`count` 上游默认 100，适配器恒显式传单次上限（见事实表）；
- 不声明的周期及原因：分钟族（`1m/5m/15m/30m/60m`）免费档无分钟 K 线权限；季线 `1Q` 无法用 ISO 8601 Duration 表达；年线 `1Y` 超出项目周期上界；
- 上游另有 `forward_additive`/`backward_additive` 差值加法变体，不对外暴露；个股/ETF 三复权生效（锚定为上游全序列端点），指数仅 none；
- 单位：无换算，volume/amount 原值透出；HK/US 日线 `amount` 上游原值 0 是缺失哨兵，公共输出为 null；CN 指数/ETF 口径 `vol` 手、`amount` 元。

## 上游行为

- 时间戳口径：K 线与快照 `timestamp` 均为毫秒，输出统一北京时间 `+08:00`；CN/HK 日线为北京时间零点，US 日线先按美东零点确定交易日，证券日/周/月线最终统一为该交易日北京时间零点；周/月线根=周/月内最后交易日，与 futunn 口径不同，跨源周/月线根日期不可直比；
- K 线响应为列式结构（`{data: {timestamp[], …}}`）；缺失值与 NaN 统一映射 null；主字段列缺失或不等长 loud 失败；多 key 批量包装显式拒绝；
- 截断/分页：上游单次上限见事实表，达到上限时无法确认是否被截断，标记 `meta.partial=true`；统一分页由共享 `PaginateBars` 完成，闭区间 `[start, end]` 在标准化后精确复核；
- 快照响应接受 `{data: [...]}` 包装与裸数组两种形态；`timestamp` 缺失/非法、`last_price` 不可解析或 data 数组为空按契约违背抛 `UPSTREAM_ERROR`；
- 传输不跟随重定向，响应体上限见事实表，超限显式报错而非按非 JSON 处理。

## 错误映射

- 上游 429 → `UPSTREAM_RATE_LIMITED`；
- 官方错误体 `ApiError {code, message, details?}`（HTTP 400/401/403/404）统一包装 `UPSTREAM_ERROR`，业务码字符串与原始错误体不穿透 API；
- 无效标的返回 404 或 200 空数组，均映射 `UPSTREAM_ERROR`，不静默返回空结果。

## 快照与流式

- 快照：无状态 REST 单标的单次 `GET /v1/quotes` 调用，无订阅/缓存语义；不产生 `QUOTE_NOT_READY`，要么返回快照，要么返回上游错误；
- CN 指数/ETF 与 US ETF 快照与 stock 快照共用统一 quotes 端点，行结构同形；`ext.type` 不在白名单；CN 指数行 `ext` 无 `turnover_rate`；US ETF 快照 `amount` 为真实成交额；快照时间戳为最近交易日收盘时刻；
- 五档盘口上游无源字段，恒 null；比例字段为小数比例（1% = 0.01）；
- 流式：不支持 SSE 流，`/v1/market/quotes/stream` 受理阶段返回 `UNSUPPORTED_CAPABILITY`。

## 缺省路由参与

参与组合与回退顺序统一见[运维文档的内置回退链](../operations.md#内置回退链)，本文不复述 order 列表。凭据缺失时 auto 跳过，执行失败不换源。

## 实现事实

下表由 `tools/docgen` 直接读适配器里的声明生成：响应体上限、单次上限、周期与复权代码、代码后缀与 extensions 白名单。bars 的扩展字段均为上游可选字段，存在且非空时透出；快照顶层的 `session` 为交易时段，缺失不透出；`ext` 块的 `name` 为标的名称。

<!-- BEGIN GENERATED: tickflow-facts -->
| 项目 | 取值 |
| --- | --- |
| 单次请求的 K 线上限 | 10000 根 |
| 响应体上限 | 64 MiB |
| 周期代码 | `P1D` → `1d`、`P1M` → `1M`、`P1W` → `1w` |
| 复权代码 | `hfq` → `backward`、`none` → `none`、`qfq` → `forward` |
| 市场级代码后缀 | `HK` → `HK`、`US` → `US` |
| CN 交易所代码后缀 | `BSE` → `BJ`、`SSE` → `SH`、`SZSE` → `SZ` |
| bars extensions 白名单 | `prev_close`、`open_interest`、`settlement_price` |
| quotes 顶层字符串 extensions 白名单 | `region`、`session` |
| quotes 顶层数值 extensions 白名单 | `prev_close`、`open`、`high`、`low` |
| quotes ext 块字符串 extensions 白名单 | `name` |
| quotes ext 块数值 extensions 白名单 | `amplitude`、`change_amount`、`change_pct`、`turnover_rate` |
<!-- END GENERATED: tickflow-facts -->
