# AlphaFeed（alphafeed）

海外市场行情 REST API 接入：CN/HK/US 个股 + CN 指数/ETF 与 US ETF 的日/周/月 K 线与实时快照。

## 概要

- 接入方式：官方 REST API（`GET https://api.alphafeed.org/v1/klines` / `GET /v1/quotes`），官方文档 <https://docs.alphafeed.org/zh-hans/>；
- Go 实现：直连 REST，经共享 `http.Client` 与 `context.Context`；认证经 `X-API-Key` 请求头（上游另支持 `api_key` 查询参数，网关不使用，Key 不进入 URL 与日志）；
- 凭据：`TAPEHUB_ALPHAFEED_API_KEY`，只经内存使用。未配置时默认不启用（能力目录仍可见 `enabled=false`），显式请求返回 `PROVIDER_DISABLED`；环境变量全表见[运维文档](../operations.md#环境变量)；
- 变体体系：单接口 Provider，变体与 `default_variant` 均为 `alphafeed`；缺省请求即可路由，也可显式传 `variant=alphafeed`。

## 能力声明

下表由 `tools/docgen` 从 `configs/providers/alphafeed.yaml` 生成；`—` 表示该维度对此能力无意义。bars 各组合调用 `GET /v1/klines`，quotes 调用 `GET /v1/quotes?symbols=…`。

<!-- BEGIN GENERATED: alphafeed-capabilities -->
| data_type | market | asset_type | variant | interval | adjust | delivery | exchanges | operation | 标准字段 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| bars | CN | stock | alphafeed | P1D、P1W、P1M | none、qfq、hfq | rest |  | klines | open、high、low、close、volume、amount |
| bars | CN | index | alphafeed | P1D、P1W、P1M | none | rest |  | klines | open、high、low、close、volume、amount |
| bars | CN | etf | alphafeed | P1D、P1W、P1M | none、qfq、hfq | rest |  | klines | open、high、low、close、volume、amount |
| bars | HK | stock | alphafeed | P1D、P1W、P1M | none、qfq、hfq | rest |  | klines | open、high、low、close、volume、amount |
| bars | US | stock | alphafeed | P1D、P1W、P1M | none、qfq、hfq | rest |  | klines | open、high、low、close、volume、amount |
| bars | US | etf | alphafeed | P1D、P1W、P1M | none、qfq、hfq | rest |  | klines | open、high、low、close、volume、amount |
| quotes | CN、HK、US | stock | alphafeed | — | — | rest |  | quotes | timestamp、last_price、volume、amount |
| quotes | CN | index | alphafeed | — | — | rest |  | quotes | timestamp、last_price、volume、amount |
| quotes | CN | etf | alphafeed | — | — | rest |  | quotes | timestamp、last_price、volume、amount |
| quotes | US | etf | alphafeed | — | — | rest |  | quotes | timestamp、last_price、volume、amount |
<!-- END GENERATED: alphafeed-capabilities -->

历史覆盖（北京时间零点；三市场周期集相同但历史深度不同，故 bars 按市场拆块声明）：

<!-- BEGIN GENERATED: alphafeed-history -->
| data_type | market | asset_type | variant | 历史覆盖 |
| --- | --- | --- | --- | --- |
| bars | CN | stock | alphafeed | P1D、P1W、P1M → 1990-12-19 起 |
| bars | CN | index | alphafeed | P1D、P1W、P1M → 未声明 |
| bars | CN | etf | alphafeed | P1D、P1W、P1M → 未声明 |
| bars | HK | stock | alphafeed | P1D、P1W、P1M → 2000-01-01 起 |
| bars | US | stock | alphafeed | P1D、P1W、P1M → 2000-01-01 起 |
| bars | US | etf | alphafeed | P1D、P1W、P1M → 未声明 |
| quotes | CN、HK、US | stock | alphafeed | — |
| quotes | CN | index | alphafeed | — |
| quotes | CN | etf | alphafeed | — |
| quotes | US | etf | alphafeed | — |
<!-- END GENERATED: alphafeed-history -->

quotes 为快照能力：interval/adjust 维度无意义，capabilities 与 operations match 中显式空/null。

## 标的代码映射

标准代码 `{market}-{exchange}-{symbol}` → 上游 `代码.市场后缀`。HK/US 为市场级后缀（exchange 段不参与上游语义），CN 按交易所段消歧；后缀取值见[实现事实表](#实现事实)，例如 `CN-SSE-600519 → 600519.SH`、`HK-HKEX-00700 → 00700.HK`、`US-NASDAQ-AAPL → AAPL.US`。

词汇表内但本 Provider 未接入的组合（如 CN 的 CSI/期货交易所段）与未支持市场明确拒绝（`UNSUPPORTED_CAPABILITY`），不透传上游。

## 周期 / 复权 / 单位映射

- 周期与复权的上游代码见事实表；上游按毫秒时间戳过滤（`start_time`/`end_time` 含端点），`count` 恒传单次上限（见事实表）；
- 不声明的周期及原因：分钟族（1m~60m）需上游套餐单独开通「分钟K线权限」；季线 `1Q` 无法用 ISO 8601 Duration 表达；年线 `1Y` 超出项目周期上界；
- 上游默认 forward、period 默认 1d、count 默认 100，适配器始终显式传参；上游另有 `forward_additive`/`backward_additive` 差值加法变体，不对外暴露；
- 个股与 ETF 三种复权均生效，复权锚定为上游全序列端点而非查询窗口端点；指数无复权，仅声明 none；
- 单位：无换算，上游 volume/amount 原值透出；CN 指数/ETF 口径 `vol` 手、`amount` 元。HK/US 日线 `amount` 上游原值 0 表示无成交额数据，映射为 null。

## 上游行为

- 时间戳口径：K 线 `timestamp` 为毫秒；CN/HK 日线为北京时间零点，US 日线先按美东零点确定交易日，证券日/周/月线最终统一为该交易日北京时间零点。周线根=周内最后交易日、月线根=月内最后交易日，与 futunn 的周首日/自然月首日口径不同，跨源周/月线根日期不可直比；
- K 线响应为列式结构（`{data: {timestamp[], open[], …}}` 各数组等长、同下标对应同一根 K 线）；缺失值与 NaN 统一映射 null；主字段列缺失或不等长 loud 失败（`UPSTREAM_ERROR`）；
- 指数/ETF 与个股共用同一 klines 端点和代码映射；HK/US 指数不声明；
- 截断/分页：上游单次上限见事实表，达到上限时无法确认是否被截断，标记 `meta.partial=true`；统一分页由共享 `PaginateBars` 完成，闭区间 `[start, end]` 在标准化后精确复核；
- 批量包装 `{symbol: 列式数据}` 多 key 形态无法判定唯一标的，显式拒绝；
- 传输不跟随重定向，响应体上限见事实表，超限显式报错而非按非 JSON 处理。

## 错误映射

- 上游 429（响应含 `retry_after_ms`）→ `UPSTREAM_RATE_LIMITED`（`retry_after_ms` 可得时透传 details）；
- 401（API Key 无效或缺失）/403（套餐无权限）等其余上游异常统一 `UPSTREAM_ERROR`（原始错误体不穿透 API）；
- 无效标的上游返回 200 空 data：按契约违背抛 `UPSTREAM_ERROR`。

## 快照与流式

- 快照（`GET /v1/quotes?symbols=…`）：网关为单标的快照语义、单元素 symbols 调用；
- CN 指数/ETF（SSE/SZSE）与 US ETF（NYSE/NASDAQ）快照与 stock 快照共用统一 quotes 端点，行结构同形；`ext.type` 不在白名单、不透出；CN 指数行 `ext` 无 `turnover_rate`；US ETF 快照 `amount` 为真实成交额（与 US bars 日线 `amount` 缺失哨兵口径不同）；快照时间戳为最近交易日收盘时刻（CN 15:00、US 美东 16:00，北京时间归一）；
- 五档盘口上游无源字段恒 null；比例类扩展字段为小数比例（1% = 0.01）；
- 交付模型：纯 REST 单次调用语义，无推送接口，无首包超时/`QUOTE_NOT_READY`（调用失败按上文错误映射返回）；
- 流式：不实现，`/v1/market/quotes/stream` 路由到 alphafeed 返回 `UNSUPPORTED_CAPABILITY`。

## 缺省路由参与

参与组合与回退顺序统一见[运维文档的内置回退链](../operations.md#内置回退链)，本文不复述 order 列表。凭据缺失时 auto 跳过，执行失败不换源。

## 实现事实

下表由 `tools/docgen` 直接读适配器里的声明生成：响应体上限、单次上限、周期与复权代码、代码后缀与 extensions 白名单。bars 的 `prev_close` 为上游可选字段，存在且非空时透出；快照顶层的 `region` 为市场区域，`ext` 块的 `name` 为标的名称。

<!-- BEGIN GENERATED: alphafeed-facts -->
| 项目 | 取值 |
| --- | --- |
| 单次请求的 K 线上限 | 10000 根 |
| 响应体上限 | 64 MiB |
| 周期代码 | `P1D` → `1d`、`P1M` → `1M`、`P1W` → `1w` |
| 复权代码 | `hfq` → `backward`、`none` → `none`、`qfq` → `forward` |
| 市场级代码后缀 | `HK` → `HK`、`US` → `US` |
| CN 交易所代码后缀 | `BSE` → `BJ`、`SSE` → `SH`、`SZSE` → `SZ` |
| bars extensions 白名单 | `prev_close` |
| quotes 顶层字符串 extensions 白名单 | `region` |
| quotes 顶层数值 extensions 白名单 | `prev_close`、`open`、`high`、`low` |
| quotes ext 块字符串 extensions 白名单 | `name` |
| quotes ext 块数值 extensions 白名单 | `amplitude`、`change_amount`、`change_pct`、`turnover_rate` |
<!-- END GENERATED: alphafeed-facts -->
