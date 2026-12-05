# Tushare（tushare）

Tushare Pro 官方数据源接入：CN 个股日/周/月三复权 K 线 + CN 指数日/周/月 K 线（无复权）+ CN ETF 日线（无复权）+ CN 期权合约日线（无复权，八所全覆盖）+ 期货单一合约/主力连续日线；auto 参与范围以路由配置为准；无快照/流式。

## 概要

- 接入方式：官方 REST API `POST https://api.tushare.pro`（提交 JSON `{api_name, token, params}`，官方文档 doc_id=130「通过HTTP调取数据」）；
- **重要架构差异**：官方文档 doc_id=109 明确 `pro_bar` 是 SDK 集成接口、「在SDK层做了一些逻辑处理，目前暂时没法用 http 的方式调取」——本实现保留 manifest 内部 operation 名 `pro_bar`（沿用能力契约），适配器按资产类型/周期直连对应 REST 数据接口：
  - 股票：`daily` / `weekly` / `monthly`（复权时另调 `adj_factor`）；
  - 指数：`index_daily` / `index_weekly` / `index_monthly`（官方枚举 I=沪深指数）；
  - ETF/期货/期权：`fund_daily` / `fut_daily` / `opt_daily`（官方 doc_id=127/146/159，可直接 HTTP 调用）；
- Go 实现：直连 REST，经共享 `http.Client` 与 `context.Context`；token 在请求体 JSON 中传递（禁止写入代码/manifest/日志/异常响应）；
- 凭据：`TAPEHUB_TUSHARE_TOKEN`；未配置时不启用（能力目录仍可见 `enabled=false`），显式请求返回 `PROVIDER_DISABLED`；上游接口可用性受账户积分约束（fut_daily 要求 2000 积分、fund_daily 5000 积分、opt_daily 2000 积分，指数日线 2000 积分）；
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

历史覆盖（history.start，实测）：stock 三周期 `1990-12-19`；index 三周期 `1991-01-01`（实证下界声明，真实最早 bar ≈1991-01-18）；etf 日线 `2005-02-23`（510050.SH 上市日；官方口径 fund_daily 起始 2000-01-03 系 LOF 更早数据，未实证不声明）；期权三子类与 contract `null`（合约级数据随挂牌起、随摘牌止）；continuous `1991-01-01`（实证下界）。

## 标的代码映射

- 股票 ts_code 后缀（SSE/SZSE 按文档示例核实，BSE 经确认）：SSE→SH、SZSE→SZ、BSE→BJ（`CN-SSE-600000 → 600000.SH`、`CN-BSE-920000 → 920000.BJ`，920 段实证可用）；
- 指数 ts_code（doc_id=109 官方枚举「I=沪深指数」）：与股票同表——SSE→SH、SZSE→SZ。BSE 指数不在官方枚举内，不声明、映射层明确拒绝；
- ETF ts_code（fund_daily 场内基金接口，doc_id=127，沪深同构）：SSE→SH、SZSE→SZ；拒绝范围 {SSE, SZSE}；
- 期货 ts_code：SHFE→SHF、DCE→DCE、INE→INE、CFFEX→CFX、CZCE→ZCE、GFEX→GFE（`CN-SHFE-CU2401 → CU2401.SHF`）；CZCE 与统一标准码同为 4 位年月直通（3 位旧写法由域层构造期拒绝）；
- 主力连续（continuous）：多数交易所**品种+L 主连**——`CN-SHFE-CU → CUL.SHF`、`CN-CZCE-SR → SRL.ZCE`、`CN-DCE-M → ML.DCE`、`CN-INE-SC → SCL.INE`、`CN-GFEX-LC → LCL.GFE`；CFFEX 例外直拼主力——`CN-CFFEX-IF → IF.CFX`；
- 期权 ts_code（opt_daily 八所；六所按 doc_id=159，**INE/GFEX 经官方目录与日 K 双重确认**——官方枚举未列这两所，属文档滞后）：
  - etf-option 数字合约码原样透传：SSE→SH（`CN-SSE-10012437 → 10012437.SH`）、SZSE→SZ；
  - 结构子类统一式 `{品种}{YYMM}{C/P}{行权价}` 逐所还原原生符号：CFFEX→CFX（`CN-CFFEX-IO2611C4150 → IO2611-C-4150.CFX`，连字符式）、DCE→DCE（`M2612-C-3500.DCE`，连字符式）、SHFE→SHF（`FU2612C6100.SHF`，无连字符直通）、CZCE→ZCE（`CN-CZCE-SR2701C5900 → SR701C5900.ZCE`，统一式 4 位年月 → 原生 3 位月码）、INE→INE（`SC2701C550.INE`，无连字符直通）、GFEX→GFE（`LC2701-C-90000.GFE`，连字符式——与该所期货主连「品种+L」不同构）；
- 拒绝范围：各资产类型后缀表之外的 exchange 明确拒绝（`UNSUPPORTED_CAPABILITY`）；绝不预填未核实条目。

## 周期 / 复权 / 单位映射

- 周期映射：pro_bar freq `P1D→D`、`P1W→W`、`P1M→M`（股票与指数同表，映射为对应 REST 接口）；fut_daily/fund_daily/opt_daily 仅日线（上游接口本身无其他周期）；请求体日期参数 `YYYYMMDD`；
- 复权映射（仅股票资产类型）：`none` 不传 adj、qfq/hfq 经 `adj_factor` 接口在网关侧换算（见下节）；**指数复权不支持**（官方 adj「只针对股票」，`index_*` 接口无复权）、**ETF/期权无复权**（fund_daily/opt_daily 无 adj 语义；ETF 复权需 fund_adj 因子自算不在范围）、fut_daily 无复权——网关 ETF 缺省复权为 qfq，tushare ETF 缺省请求会被能力过滤，显式 `adjust=none` 可达；
- 单位换算按周期分支（同窗求和互证，**股票与指数共用**）：**日线**上游 `vol` 手、`amount` 千元 → 换算股（×100）、元（×1000）；**周/月线**上游实数据已是股/元 → 如实透传（×1）——官方文档对周月线声明「手/千元」（doc_id=95/171/172）与实数据矛盾（文档错误），同周/同月日线求和 vs 周/月线单 bar 比率精确 ×100/×1000；期货 `vol` 保持手、`amount` 万元→元（×10000）；ETF 与股票日线同口径（doc_id=127）；期权 vol 保持手（张）、`amount` 万元→元（×10000，与期货同款口径）。

## 复权换算（qfq/hfq，仅股票）

官方 `pro_bar` 的复权在 SDK 层现算（源码语义，仅作参考）；本实现按同一语义直连 REST 完成：

1. 调用 `daily`/`weekly`/`monthly` 取原始 K 线；
2. 调用 `adj_factor`（同 ts_code/日期窗口）取复权因子，按 `trade_date` 合并后 **bfill**（缺失因子取其后最近交易日因子）；
3. **hfq**：OHLC × 因子；**qfq**：OHLC × 因子 ÷ 查询窗口内最新交易日因子（SDK 取上游最新在前行序的首行因子，本实现按最大 trade_date 求取，与该行序等价且不依赖行序）；
4. 有价格行但因子窗口为空时返回 `UPSTREAM_ERROR`，避免伪装成窗口内无交易；最新 qfq 因子非正同样 loud fail，个别历史因子缺失或非正处 OHLC 置 null；
5. 周线 `trade_date` 为周内最后交易日，因子按该日期精确命中；月线同理。

## 上游行为定案

- 时间戳口径：`trade_date`（YYYYMMDD）→ 该交易日 00:00 北京时间（+08:00）；标准化后按闭区间 `[start, end]` 精确复核；统一分页由共享 `PaginateBars` 完成；
- 截断/分页：fut_daily 单次上限 2000 条（主连 CUL.SHF 16 年窗口实测恰 2000）、fund_daily 5000 条、opt_daily 15000 条——达到上限时 `meta.partial=true`（上游截断为「保尾截头」，缺的是窗口头部更早数据）；pro_bar 未核实单次行数上限，不启用截断判定（partial 恒 false）；
- 空结果（items 空）统一映射为空列表，按空批次返回、不报错；
- 错误指纹（官方 doc_id=130 核实 + 实证）：
  - HTTP 429 → `UPSTREAM_RATE_LIMITED`；
  - 业务码 `code != 0` 默认 `UPSTREAM_ERROR`；仅当 `msg` 明确包含「每分钟最多访问该接口」时映射 `UPSTREAM_RATE_LIMITED`，该防御性指纹不表示 `40203` 等任何业务码单独等价于限频。权限/积分及其他业务码不冒充分类，`40002` 不映射为参数错误；details 只透传上游 code，不透传 msg，不虚构固定 `retry_after`；
  - 非 JSON / data 非 object / fields 与 items 失配 → `UPSTREAM_ERROR`；缺 `trade_date` 等身份字段 loud 失败。
- 传输不跟随重定向，避免 307/308 重发含 token 的 POST 请求体；响应上限 64 MiB，超限显式报错；`upstream_code` 只保留有界标量。

## 快照与流式

不参与实时快照与 SSE 流式（未声明 quotes 能力、`FetchQuote` 显式拒绝且不发起上游调用）。

## 缺省路由参与

参与组合与回退顺序统一见[运维文档的内置回退链](../operations.md#内置回退链)，本文不再复述 order。凭据缺失时 auto 跳过本 Provider，执行失败不换源。

## extensions 白名单

- stock/index（pro_bar）与 etf（fund_daily）：`pre_close`（前收盘价）、`change`（涨跌额）、`pct_chg`（涨跌幅）——指数行同列集；
- 期货/期权（fut_daily/opt_daily）：`pre_close`（前收盘价）、`settle`（结算价）、`oi`（持仓量）——期权行另含 pre_settle（昨结算）上游字段，白名单未收录（与期货保持对称）。

均仅在存在且非 NaN 时透出（缺失不冒充）。
