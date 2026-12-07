# 同花顺金融数据 API（ths）

Go 标准库 HTTP 直连 `https://fuyao.aicubes.cn`，通过 `X-api-key` 认证。支持 CN 股票/指数/ETF/期货/三类期权日线与同范围快照，不支持 SSE。凭据为 `TAPEHUB_THS_API_KEY`，variant/default_variant 均为 `ths`。

## 能力与端点

| data_type | asset_type | 端点 | adjust |
| --- | --- | --- | --- |
| bars | stock | `GET /api/a-share/prices/historical` | none/qfq/hfq |
| bars | index | `GET /api/a-share-index/prices/historical` | none |
| bars | etf | `GET /api/fund/market/historical` | qfq（上游固定前复权） |
| bars | contract | `GET /api/futures/prices/daily` | none |
| bars | 三类期权 | `GET /api/options/prices/daily` | none |
| quotes | stock | `GET /api/a-share/prices/snapshot` | — |
| quotes | index | `GET /api/a-share-index/prices/snapshot` | — |
| quotes | etf | `GET /api/fund/market/snapshot` | — |
| quotes | contract | `GET /api/futures/prices/intraday` | — |
| quotes | 三类期权 | `GET /api/options/prices/intraday` | — |

bars 仅 P1D，标准字段 open/high/low/close/volume/amount；quotes 为 timestamp/last_price/volume/amount。历史覆盖声明以 `configs/providers/ths.yaml` 为准。

## 标的代码映射

标准代码转 thscode，后缀只接受白名单：

| asset_type | exchange → 后缀 |
| --- | --- |
| stock/index | SSE→SH、SZSE→SZ、BSE→BJ |
| etf | SSE→SH、SZSE→SZ |
| contract | SHFE→SHF、CZCE→CZC、DCE→DCE、INE→INE、GFEX→GFE、CFFEX→CFE |
| commodity-option | SHFE→SHF、INE→INE、DCE→DCE、CZCE→CZC、GFEX→GFE |
| index-option | CFFEX→CFE |
| etf-option | SSE→SH、SZSE→SZ |

CZCE 期货统一四位年月转上游三位：`CN-CZCE-MA2701` → `MA701.CZC`。期权原生码式：SHFE/INE 无连字符，DCE/GFEX/CFFEX 插入连字符，CZCE 四位转三位；例如 `CN-DCE-M2701C3500` → `M2701-C-3500.DCE`，`CN-CFFEX-IO2612C4000` → `IO2612-C-4000.CFE`。白名单外直接 `UNSUPPORTED_CAPABILITY`。

## 参数、时间与单位

- 股票/指数/ETF historical 显式传 `interval=1d` 和毫秒 start/end；股票 `none/qfq/hfq` → `none/forward/backward`。
- 期货/期权显式传 `time_period=day_1`，不传 adjust。
- 股票/指数快照使用 `thscodes`，ETF 使用 `thscode`；期货/期权显式传 `session=intraday&trade_date=0`。
- 上游毫秒 Unix 统一转北京时间；标准化后按闭区间复核、升序分页。
- A 股 volume=股、turnover→amount=元；ETF/期货/期权单位未明示时原值透出，不编造换算。

## 上游行为

- 业务结果通常 HTTP 200，以信封 `code` 表达：0 成功，4001→`UPSTREAM_RATE_LIMITED`，其他非零→`UPSTREAM_ERROR`（携截断 upstream_code/message）。非 2xx、非 JSON、data/item 形态错误同样 loud 失败。
- bars 行兼容 `date_ms` 和 `timestamp` 时间键；缺时间字段为契约违背，合法 `item=[]` 返回空批。
- A 股个股窗口跨度限制 10 年；指数/ETF 声明最近约 5 年滚动窗口。已摘牌合约可能返回 3001，期权单点/暂时性数据缺口可能返回 5003，均不吞错。
- 快照 timestamp 是上游响应组装时刻，盘后可为请求时刻，不冒充最后成交时间。
- 期货/期权快照取分时有效时间升序后的末点 price；volume/amount 为分时全点求和。任一点对应字段缺失则该累计字段为 null；存在无时间戳跳点时两者都为 null，部分和不冒充累计。
- HTTP 客户端超时与应用层总超时同为 `TAPEHUB_UPSTREAM_TIMEOUT_SECONDS`（默认 30 秒）；不跟随重定向，响应上限 16 MiB，超限显式报错而非按非 JSON 处理；连接复用，停机关闭空闲连接。

## extensions 与路由

股票/指数/ETF 快照白名单：`open_price`、`high_price`、`low_price`、`prev_price`、`price_change`、`price_change_ratio_pct`，三类快照统一使用 `price_amplitude_ratio_pct`、`turnover_ratio_pct`；缺失不透出。期货/期权快照和 bars 无扩展字段。

auto 参与范围与回退顺序统一见 [运维文档的内置回退链](../operations.md#内置回退链)，执行失败不换源。THS ETF `adjust=none` 不匹配，不进入该请求候选。
