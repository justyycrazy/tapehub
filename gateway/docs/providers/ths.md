# 同花顺金融数据 API（ths）

Go 标准库 HTTP 直连 `https://fuyao.aicubes.cn`，通过 `X-api-key` 认证。支持 CN 股票/指数/ETF/期货/三类期权日线与同范围快照，不支持 SSE。凭据为 `TAPEHUB_THS_API_KEY`，variant/default_variant 均为 `ths`。

## 能力声明

下表由 `tools/docgen` 从 `configs/providers/ths.yaml` 生成；`—` 表示该维度对此能力无意义。ETF 只声明 `qfq`：上游没有 adjust 参数，数据固定为前复权口径。

<!-- BEGIN GENERATED: ths-capabilities -->
| data_type | market | asset_type | variant | interval | adjust | delivery | exchanges | operation | 标准字段 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| bars | CN | stock | ths | P1D | none、qfq、hfq | rest |  | a_share_historical | open、high、low、close、volume、amount |
| bars | CN | index | ths | P1D | none | rest |  | index_historical | open、high、low、close、volume、amount |
| bars | CN | etf | ths | P1D | qfq | rest |  | fund_historical | open、high、low、close、volume、amount |
| bars | CN | contract | ths | P1D | none | rest |  | futures_daily | open、high、low、close、volume、amount |
| bars | CN | commodity-option | ths | P1D | none | rest |  | options_daily | open、high、low、close、volume、amount |
| bars | CN | index-option | ths | P1D | none | rest |  | options_daily | open、high、low、close、volume、amount |
| bars | CN | etf-option | ths | P1D | none | rest |  | options_daily | open、high、low、close、volume、amount |
| quotes | CN | stock | ths | — | — | rest |  | a_share_snapshot | timestamp、last_price、volume、amount |
| quotes | CN | index | ths | — | — | rest |  | index_snapshot | timestamp、last_price、volume、amount |
| quotes | CN | etf | ths | — | — | rest |  | fund_snapshot | timestamp、last_price、volume、amount |
| quotes | CN | contract | ths | — | — | rest |  | futures_snapshot | timestamp、last_price、volume、amount |
| quotes | CN | commodity-option | ths | — | — | rest |  | options_snapshot | timestamp、last_price、volume、amount |
| quotes | CN | index-option | ths | — | — | rest |  | options_snapshot | timestamp、last_price、volume、amount |
| quotes | CN | etf-option | ths | — | — | rest |  | options_snapshot | timestamp、last_price、volume、amount |
<!-- END GENERATED: ths-capabilities -->

历史覆盖：

<!-- BEGIN GENERATED: ths-history -->
| data_type | market | asset_type | variant | 历史覆盖 |
| --- | --- | --- | --- | --- |
| bars | CN | stock | ths | P1D → 2005-01-01 起 |
| bars | CN | index | ths | P1D → 滚动 1825 天 |
| bars | CN | etf | ths | P1D → 滚动 1825 天 |
| bars | CN | contract | ths | P1D → 未声明 |
| bars | CN | commodity-option | ths | P1D → 未声明 |
| bars | CN | index-option | ths | P1D → 未声明 |
| bars | CN | etf-option | ths | P1D → 未声明 |
| quotes | CN | stock | ths | — |
| quotes | CN | index | ths | — |
| quotes | CN | etf | ths | — |
| quotes | CN | contract | ths | — |
| quotes | CN | commodity-option | ths | — |
| quotes | CN | index-option | ths | — |
| quotes | CN | etf-option | ths | — |
<!-- END GENERATED: ths-history -->

## 标的代码映射

标准代码转 thscode，后缀只接受[实现事实表](#实现事实)中的白名单，例如股票 `CN-SSE-600000 → 600000.SH`、期货 `CN-SHFE-CU2401 → CU2401.SHF`。其余规则：

- CZCE 期货统一四位年月转上游三位：`CN-CZCE-MA2701` → `MA701.CZC`。
- 期权原生码式：SHFE/INE 无连字符，DCE/GFEX/CFFEX 插入连字符，CZCE 四位转三位；例如 `CN-DCE-M2701C3500` → `M2701-C-3500.DCE`，`CN-CFFEX-IO2612C4000` → `IO2612-C-4000.CFE`。

白名单外直接 `UNSUPPORTED_CAPABILITY`。

## 参数、时间与单位

- 股票/指数/ETF historical 显式传 `interval=1d` 和毫秒 start/end，复权参数取事实表中的代码。
- 期货/期权显式传 `time_period=day_1`，不传 adjust。
- 股票/指数快照使用 `thscodes`，ETF 使用 `thscode`；期货/期权显式传 `session=intraday&trade_date=0`。
- 上游毫秒 Unix 统一转北京时间；标准化后按闭区间复核、升序分页。
- A 股 volume=股、turnover→amount=元；ETF/期货/期权单位未明示时原值透出，不编造换算。

## 上游行为

- 业务结果通常 HTTP 200，以信封 `code` 表达：0 成功，HTTP 429 或业务码 4001→`UPSTREAM_RATE_LIMITED`，其他非零→`UPSTREAM_ERROR`（携截断 upstream_code/message）。其他非 2xx、非 JSON、data/item 形态错误同样 loud 失败。
- bars 行兼容 `date_ms` 和 `timestamp` 时间键；缺时间字段为契约违背，合法 `item=[]` 返回空批。
- A 股个股窗口跨度限制 10 年；指数/ETF 声明最近约 5 年滚动窗口。已摘牌合约可能返回 3001，期权单点/暂时性数据缺口可能返回 5003，均不吞错。
- 快照 timestamp 是上游响应组装时刻，盘后可为请求时刻，不冒充最后成交时间。
- 期货/期权快照取分时有效时间升序后的末点 price；volume/amount 为分时全点求和。任一点对应字段缺失则该累计字段为 null；存在无时间戳跳点时两者都为 null，部分和不冒充累计。
- HTTP 客户端超时与应用层总超时同为 `TAPEHUB_UPSTREAM_TIMEOUT_SECONDS`；不跟随重定向，响应体上限见事实表，超限显式报错而非按非 JSON 处理；连接复用，停机关闭空闲连接。

## 实现事实

下表由 `tools/docgen` 直接读适配器里的声明生成：响应体上限、thscode 后缀、复权代码、operation 对应的端点与 quotes 的 extensions 白名单。快照 extensions 缺失不透出；期货/期权快照和 bars 无扩展字段。

<!-- BEGIN GENERATED: ths-facts -->
| 项目 | 取值 |
| --- | --- |
| 响应体上限 | 16 MiB |
| 各资产类型的交易所 → thscode 后缀 | `commodity-option` → {`CZCE` → `CZC`、`DCE` → `DCE`、`GFEX` → `GFE`、`INE` → `INE`、`SHFE` → `SHF`}、`contract` → {`CFFEX` → `CFE`、`CZCE` → `CZC`、`DCE` → `DCE`、`GFEX` → `GFE`、`INE` → `INE`、`SHFE` → `SHF`}、`etf-option` → {`SSE` → `SH`、`SZSE` → `SZ`}、`etf` → {`SSE` → `SH`、`SZSE` → `SZ`}、`index-option` → {`CFFEX` → `CFE`}、`index` → {`BSE` → `BJ`、`SSE` → `SH`、`SZSE` → `SZ`}、`stock` → {`BSE` → `BJ`、`SSE` → `SH`、`SZSE` → `SZ`} |
| 复权代码 | `hfq` → `backward`、`none` → `none`、`qfq` → `forward` |
| operation → 历史 K 线端点 | `a_share_historical` → `/api/a-share/prices/historical`、`fund_historical` → `/api/fund/market/historical`、`futures_daily` → `/api/futures/prices/daily`、`index_historical` → `/api/a-share-index/prices/historical`、`options_daily` → `/api/options/prices/daily` |
| operation → 快照端点 | `a_share_snapshot` → `/api/a-share/prices/snapshot`、`fund_snapshot` → `/api/fund/market/snapshot`、`futures_snapshot` → `/api/futures/prices/intraday`、`index_snapshot` → `/api/a-share-index/prices/snapshot`、`options_snapshot` → `/api/options/prices/intraday` |
| quotes extensions 白名单 | `open_price`、`high_price`、`low_price`、`prev_price`、`price_change`、`price_change_ratio_pct`、`price_amplitude_ratio_pct`、`turnover_ratio_pct` |
<!-- END GENERATED: ths-facts -->

## 路由

auto 参与范围与回退顺序统一见 [运维文档的内置回退链](../operations.md#内置回退链)，执行失败不换源。THS ETF `adjust=none` 不匹配，不进入该请求候选。
