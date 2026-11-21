# TickFlow（tickflow）

三市场行情 REST API 接入：CN/HK/US 个股 + CN 指数/ETF 与 US ETF 日/周/月 K 线与实时快照（无状态 REST 单次调用），凭据型回退源。

## 概要

- 接入方式：REST API（`GET https://api.tickflow.org/v1/klines` / `GET /v1/quotes`），官方文档 <https://docs.tickflow.org/zh-hans/>（按官方文档逐参数核实）；
- Go 实现：直连 REST，经共享 `http.Client` 与 `context.Context`；认证经 `x-api-key` 请求头（官方文档唯一认证方式）；
- 凭据：`TAPEHUB_TICKFLOW_API_KEY`，只经内存使用（禁止写入代码/manifest/日志/异常响应）。未配置时不启用（能力目录仍可见 `enabled=false`），显式请求返回 `PROVIDER_DISABLED`；环境变量全表见 ../operations.md；
- 变体体系：单接口 Provider，变体与 `default_variant` 均为 `tickflow`；缺省请求即可路由，也可显式传 `variant=tickflow`。

## 能力与上游映射

以 `configs/providers/tickflow.yaml` 的 capabilities/operations 为准（六维 match 全显式枚举；bars 按市场拆块逐市场声明——三市场周期集与复权相同、历史深度不同）：

| data_type | 市场 | asset_type | 变体 | 上游接口 | 周期 | adjust | 标准字段 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| bars | CN/HK/US | stock | tickflow | `GET /v1/klines` | P1D/P1W/P1M | none/qfq/hfq | open/high/low/close/volume/amount |
| bars | CN | index | tickflow | `GET /v1/klines` | P1D/P1W/P1M | none | open/high/low/close/volume/amount |
| bars | CN | etf | tickflow | `GET /v1/klines` | P1D/P1W/P1M | none/qfq/hfq | open/high/low/close/volume/amount |
| bars | US | etf | tickflow | `GET /v1/klines` | P1D/P1W/P1M | none/qfq/hfq | open/high/low/close/volume/amount |
| quotes | CN/HK/US | stock | tickflow | `GET /v1/quotes?symbols=…` | — | — | timestamp/last_price/volume/amount |
| quotes | CN | index/etf | tickflow | `GET /v1/quotes?symbols=…` | — | — | timestamp/last_price/volume/amount |
| quotes | US | etf | tickflow | `GET /v1/quotes?symbols=…` | — | — | timestamp/last_price/volume/amount |

history.start（北京时间零点，实测）：CN `1990-12-19`（上交所开业日）、HK `2000-01-01`、US `2000-01-01`（实测首根 1962-01-02 与 alphafeed 逐位一致——同源库底）。

## 标的代码映射

标准代码 `{market}-{exchange}-{symbol}` → 上游 `代码.市场后缀`（与 alphafeed 同表）：

| 市场 | exchange 段 | 后缀 | 示例 |
| --- | --- | --- | --- |
| CN | SSE/SZSE/BSE | SH/SZ/BJ | CN-SSE-600000 → 600000.SH、CN-BSE-920047 → 920047.BJ |
| HK | — | HK | HK-HKEX-00700 → 00700.HK |
| US | — | US | US-NASDAQ-AAPL → AAPL.US |

词汇表内但本 Provider 未接入的组合与未支持市场明确拒绝（`UNSUPPORTED_CAPABILITY`），不透传上游。

## 周期 / 复权 / 单位映射

- 周期映射：`P1D→1d`、`P1W→1w`、`P1M→1M`；官方枚举另含 `10m`（文档与实测不符、上游实测接受），维持不声明；`count` 上游默认 100，适配器恒显式传单次上限 10000；
- 不声明的周期及原因：分钟族（`1m/5m/15m/30m/60m`）免费档无分钟 K 线权限；季线 `1Q` 无法用 ISO 8601 Duration 表达；年线 `1Y` 超出项目周期上界；
- 复权映射：`qfq→forward`（比例前复权）、`hfq→backward`、`none→none`；上游另有 `forward_additive`/`backward_additive` 差值加法变体不对外暴露；复权生效结论（实证）与 alphafeed 相同：个股/ETF 三复权生效（锚定为上游全序列端点）、指数仅 none；
- 单位：无换算，volume/amount 原值透出；HK/US 日线 `amount` 上游原值 0；CN 指数/ETF 口径 `vol` 手、`amount` 元。

## 上游行为定案

- 时间戳口径：K 线与快照 `timestamp` 均为毫秒，输出统一北京时间 `+08:00`；CN/HK 日线为北京时间零点、US 日线为美东零点；周/月线根=周/月内最后交易日键位（2026-01 availability 实证：2025-01 P1W 首根 2025-01-03、P1M 首根 2025-01-27）——与 futunn 口径不同，跨源周/月线根日期不可直比；
- K 线响应为列式结构（`{data: {timestamp[], …}}`）；缺失值与 NaN 统一映射 null；主字段列缺失或不等长 loud 失败；多 key 批量包装显式拒绝；
- 截断/分页：上游单次上限 10000 根，达到上限时诚实标记 `meta.partial=true`；统一分页由共享 `PaginateBars` 完成，闭区间 `[start, end]` 在标准化后精确复核；
- 错误指纹（官方文档核实 + 实证）：
  - 官方错误体 `ApiError {code: 字符串(如 INVALID_PERIOD/SYMBOL_NOT_FOUND), message, details?}`，HTTP 状态码 400/401/403/404；业务码字符串与原始错误体不穿透 API，统一包装 `UPSTREAM_ERROR`；
  - 限频：官方概览「超出限制时返回 429 Too Many Requests」→ HTTP 429 映射 `UPSTREAM_RATE_LIMITED`；实测 6.5s 间隔未触发限频，上游无 `retry_after_ms` 字段；
  - 无效标的：官方文档 klines 定义 404「标的不存在」（错误码示例含 SYMBOL_NOT_FOUND）；实测 200 空数组不报错——两种形态均映射 `UPSTREAM_ERROR`，不静默返回空结果；
- 快照响应：官方文档为 `{data: [...]}` 包装（Quote 条目 required 全字段、`session` 交易时段枚举 pre_market/regular/after_hours/closed/halted/lunch_break、`ext` 按 `type` 判别式 cn_equity/us_equity/hk_equity）；实测返回裸 `list[dict]` 与文档不符——按官方 REST 文档解析 `{data: [...]}` 包装，防御兼容裸数组；
- 快照契约违背：`timestamp`（毫秒）缺失/非法、`last_price` 不可解析、data 数组为空抛 `UPSTREAM_ERROR`（不伪造时间或价格，不静默返回）。

## 快照与流式

- 快照：无状态 REST 单标的单次 `GET /v1/quotes` 调用，无订阅/缓存语义；不产生 `QUOTE_NOT_READY`——要么返回快照，要么返回上游错误；
- 快照扩容（实证）：统一 quotes 端点对 CN 指数/ETF 与 US ETF 端到端放行，行结构与 stock 快照完全同形（与 alphafeed 侧逐位互证，同源引擎）；`ext.type` 不在白名单；CN 指数行 `ext` 无 `turnover_rate`；US ETF 快照 `amount` 为真实成交额；快照时间戳为最近交易日收盘时刻；
- 标准字段：`timestamp`/`last_price`/`volume`/`amount`；五档盘口上游无源字段，恒 null；比例字段为小数比例（1% = 0.01）；
- 流式：不支持 SSE 流，`/v1/market/quotes/stream` 受理阶段返回 `UNSUPPORTED_CAPABILITY`。

## 缺省路由参与

当前回退链顺序以 `configs/routing.yaml` 为准。参与组合与角色（均为凭据型回退位）：

- bars CN stock / CN index / CN etf：回退位（ths 居首、alphafeed 居前）；
- bars HK stock：alphafeed 之后回退；
- bars US stock / US etf：twelvedata/alphafeed 之后回退；
- quotes CN stock / CN index / CN etf：回退位（ths/alphafeed 居前）；
- quotes HK stock / US stock / US etf：alphafeed 之后回退。

## extensions 白名单

- bars：`prev_close`（前收盘价）、`open_interest`（持仓量）、`settlement_price`（结算价）——均为上游可选字段（官方文档核实），存在且非空时透出（个股场景通常仅 `prev_close` 出现）；
- quotes 顶层：`region`（市场区域，字符串）、`session`（交易时段，官方枚举；实测未观察到时缺失不透出）、`prev_close`/`open`/`high`/`low`（数值）；
- quotes `ext` 块：`name`（标的名称，字符串）、`amplitude`/`change_amount`/`change_pct`/`turnover_rate`（数值，比例为小数）；`ext.type` 不在白名单、不透出。
