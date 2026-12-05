# Tushare（tushare）

Tushare Pro 官方数据源接入：CN 个股日/周/月三复权 K 线、CN 指数日/周/月 K 线（无复权）、CN ETF 日线（无复权）、CN 期权合约日线（无复权，八所全覆盖）、期货单一合约/主力连续日线；无快照/流式。

## 概要

- 接入方式：官方 REST API `POST https://api.tushare.pro`，提交 JSON `{api_name, token, params}`。官方文档 <https://tushare.pro/document/2>：[HTTP 调取数据](https://tushare.pro/document/2?doc_id=130)、[pro_bar](https://tushare.pro/document/2?doc_id=109)、[fund_daily](https://tushare.pro/document/2?doc_id=127)、[fut_daily](https://tushare.pro/document/2?doc_id=146)、[opt_daily](https://tushare.pro/document/2?doc_id=159)；
- `pro_bar` 是 SDK 集成接口，HTTP 无法调用；manifest 保留 `pro_bar` 作为网关内部 operation 名，适配器按资产类型/周期直连对应 REST 数据接口：
  - 股票：`daily` / `weekly` / `monthly`（复权时另调 `adj_factor`）；
  - 指数：`index_daily` / `index_weekly` / `index_monthly`（官方枚举 I=沪深指数）；
  - ETF/期货/期权：`fund_daily` / `fut_daily` / `opt_daily`；
- Go 实现：直连 REST，经共享 `http.Client` 与 `context.Context`；token 在请求体 JSON 中传递，不写入日志或错误响应；
- 凭据：`TAPEHUB_TUSHARE_TOKEN`；未配置时不启用（能力目录仍可见 `enabled=false`），显式请求返回 `PROVIDER_DISABLED`；上游接口可用性受账户积分约束（fut_daily、opt_daily 与指数日线要求 2000 积分，fund_daily 要求 5000 积分）；
- 变体体系：单接口体系 Provider，变体与 `default_variant` 均为 `tushare`。

## 能力与上游映射

以 `configs/providers/tushare.yaml` 的 capabilities/operations 为准（全部 CN 市场、变体 tushare）：

| data_type | asset_type | 网关 operation | REST api_name | 周期 | adjust | 标准字段 |
| --- | --- | --- | --- | --- | --- | --- |
| bars | stock | pro_bar | daily / weekly / monthly（+adj_factor） | P1D/P1W/P1M | none/qfq/hfq | open/high/low/close/volume/amount |
| bars | index | pro_bar | index_daily / index_weekly / index_monthly | P1D/P1W/P1M | none | open/high/low/close/volume/amount |
| bars | etf | fund_daily | fund_daily | P1D | none | open/high/low/close/volume/amount |
| bars | 期权三子类 | opt_daily | opt_daily | P1D | none | open/high/low/close/volume/amount |
| bars | contract | fut_daily | fut_daily | P1D | none | open/high/low/close/volume/amount |
| bars | continuous | fut_daily | fut_daily | P1D | none | open/high/low/close/volume/amount |

历史覆盖（history.start）：stock 三周期 `1990-12-19`；index 三周期 `1991-01-01`；etf 日线 `2005-02-23`；continuous `1991-01-01`；期权三子类与 contract 为 null（合约级数据随挂牌起、随摘牌止）。

## 标的代码映射

- 股票 ts_code 后缀：SSE→SH、SZSE→SZ、BSE→BJ（`CN-SSE-600000 → 600000.SH`、`CN-BSE-920000 → 920000.BJ`）；
- 指数 ts_code：SSE→SH、SZSE→SZ；BSE 指数不在官方枚举内，不声明；
- ETF ts_code：SSE→SH、SZSE→SZ；
- 期货 ts_code：SHFE→SHF、DCE→DCE、INE→INE、CFFEX→CFX、CZCE→ZCE、GFEX→GFE（`CN-SHFE-CU2401 → CU2401.SHF`）；CZCE 与统一标准码同为 4 位年月直通，3 位月码被标准码校验拒绝；
- 主力连续（continuous）：多数交易所为**品种+L 主连**：`CN-SHFE-CU → CUL.SHF`、`CN-CZCE-SR → SRL.ZCE`、`CN-DCE-M → ML.DCE`、`CN-INE-SC → SCL.INE`、`CN-GFEX-LC → LCL.GFE`；CFFEX 直拼主力：`CN-CFFEX-IF → IF.CFX`；
- 期权 ts_code（opt_daily 八所）：
  - etf-option 数字合约码原样透传：SSE→SH（`CN-SSE-10012437 → 10012437.SH`）、SZSE→SZ；
  - 结构子类统一式 `{品种}{YYMM}{C/P}{行权价}` 逐所还原原生符号：CFFEX→CFX（`IO2611-C-4150.CFX`）、DCE→DCE（`M2612-C-3500.DCE`）、GFEX→GFE（`LC2701-C-90000.GFE`）为连字符式；SHFE→SHF（`FU2612C6100.SHF`）、INE→INE（`SC2701C550.INE`）无连字符直通；CZCE→ZCE（`CN-CZCE-SR2701C5900 → SR701C5900.ZCE`，四位年月转三位月码）；
- 各资产类型后缀表之外的 exchange 明确拒绝（`UNSUPPORTED_CAPABILITY`）。

## 周期 / 复权 / 单位映射

- 周期映射：股票与指数 `P1D→D`、`P1W→W`、`P1M→M`，映射为对应 REST 接口；fut_daily/fund_daily/opt_daily 仅日线；请求体日期参数格式 `YYYYMMDD`；
- 复权仅对股票生效：`none` 不调因子，qfq/hfq 经 `adj_factor` 在网关侧换算（见下节）。指数、ETF、期货、期权均无复权，只声明 none；网关 ETF 缺省复权为 qfq，tushare ETF 需显式 `adjust=none`；
- 单位换算（股票与指数共用）：**日线**上游 `vol` 手、`amount` 千元，换算为股（×100）、元（×1000）；**周/月线**上游已是股/元，不换算（官方文档称「手/千元」，与实际返回不符）。期货 `vol` 保持手，`amount` 万元→元（×10000）；ETF 与股票日线同口径；期权 vol 保持手（张），`amount` 万元→元（×10000）。

## 复权换算（qfq/hfq，仅股票）

适配器直连 REST 完成复权：

1. 调用 `daily`/`weekly`/`monthly` 取原始 K 线；
2. 调用 `adj_factor`（同 ts_code/日期窗口）取复权因子，按 `trade_date` 合并后 **bfill**（缺失因子取其后最近交易日因子）；
3. **hfq**：OHLC × 因子；**qfq**：OHLC × 因子 ÷ 查询窗口内最新交易日因子（按最大 trade_date 求取，不依赖行序）；
4. 有价格行但因子为空或最新因子非正时返回 `UPSTREAM_ERROR`；个别历史因子缺失或非正处 OHLC 置 null；
5. 周线 `trade_date` 为周内最后交易日，因子按该日期精确命中；月线同理。

## 上游行为

- 时间戳口径：`trade_date`（YYYYMMDD）→ 该交易日 00:00 北京时间（+08:00）；标准化后按闭区间 `[start, end]` 精确复核；统一分页由共享 `PaginateBars` 完成；
- 截断：fut_daily 单次上限 2000 条、fund_daily 5000 条、opt_daily 15000 条，达到上限时 `meta.partial=true`（上游保留窗口尾部，缺失的是头部更早数据）；股票与指数接口不做截断判定（partial 恒 false）；
- 空结果统一映射为空列表，按空批次返回、不报错；
- 错误映射：
  - HTTP 429 → `UPSTREAM_RATE_LIMITED`；
  - 业务码 `code != 0` 仅当 `msg` 包含「每分钟最多访问该接口」时映射 `UPSTREAM_RATE_LIMITED`，其余（含权限、积分类业务码）均为 `UPSTREAM_ERROR`；details 只透传上游 code，不透传 msg，不伪造 `retry_after`；
  - 非 JSON、data 非 object、fields 与 items 失配 → `UPSTREAM_ERROR`；缺 `trade_date` 等身份字段 loud 失败；
- 传输不跟随重定向，避免 307/308 重发含 token 的 POST 请求体；响应上限 64 MiB，超限显式报错；`upstream_code` 只保留有界标量。

## 快照与流式

不参与实时快照与 SSE 流式（未声明 quotes 能力，`FetchQuote` 显式拒绝且不发起上游调用）。

## 缺省路由参与

参与组合与回退顺序统一见[运维文档的内置回退链](../operations.md#内置回退链)。凭据缺失时 auto 跳过本 Provider，执行失败不换源。

## extensions 白名单

- stock/index（pro_bar）与 etf（fund_daily）：`pre_close`（前收盘价）、`change`（涨跌额）、`pct_chg`（涨跌幅）；周/月线上游无原生列时按前一根原始收盘价推导，窗口首根不透出；extensions 基于原始价，不随复权变化；
- 期货/期权（fut_daily/opt_daily）：`pre_close`（前收盘价）、`settle`（结算价）、`oi`（持仓量）。

均仅在存在且非 NaN 时透出。
