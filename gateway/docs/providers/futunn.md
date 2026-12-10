# 富途 OpenAPI（futunn）

Go 标准库 HTTP 直连 `https://webapi.futunn.com`，无需 FutuOpenD。支持 CN 股票/指数/ETF、HK/US 股票/ETF 的多周期历史 K 线和同范围快照；纯 REST，不支持 SSE。variant/default_variant 均为 `futunn`。

## 凭据与签名

需要 `TAPEHUB_FUTUNN_APP_KEY` 和 `TAPEHUB_FUTUNN_PRIVATE_KEY_PATH`。私钥是与控制台上传公钥配对的未加密 PEM，支持 Ed25519、PKCS#1/PKCS#8 RSA，进程内只解析一次。

每请求签名原文为以下五段以 `\n` 连接：

1. 毫秒 Unix timestamp；
2. 大写 HTTP method；
3. request path；
4. 与实际请求逐字节一致的 query string（无为空）；
5. 请求体 SHA256 小写 hex（无 body 为空）。

Ed25519 直接签原文，RSA 使用 SHA256 + PKCS#1 v1.5。Base64 签名通过 `X-Api-Key`、`Authorization`（无 Bearer）、`X-Timestamp`、`X-Nonce` 四头发送；nonce 为安全随机字符，长度见事实表。时钟偏差超过上游容忍窗口会鉴权失败，依赖宿主机校时。

Docker 私钥路径为 `/run/secrets/futunn_private_key.pem`，只读挂载，不进入镜像或日志。

## 能力声明

下表由 `tools/docgen` 从 `configs/providers/futunn.yaml` 生成；`—` 表示该维度对此能力无意义。历史 K 线调用 `GET /api/v1.0/quote/{code}/history-kline`，快照调用 `POST /api/v1.0/quote/stock-quote`。

<!-- BEGIN GENERATED: futunn-capabilities -->
| data_type | market | asset_type | variant | interval | adjust | delivery | exchanges | operation | 标准字段 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| bars | CN | stock | futunn | PT1M、PT5M、PT15M、PT30M、PT1H、P1D、P1W、P1M | none、qfq、hfq | rest |  | history_kline | open、high、low、close、volume、amount |
| bars | CN | index | futunn | PT1M、PT5M、PT15M、PT30M、PT1H、P1D、P1W、P1M | none | rest |  | history_kline | open、high、low、close、volume、amount |
| bars | CN | etf | futunn | PT1M、PT5M、PT15M、PT30M、PT1H、P1D、P1W、P1M | none、qfq、hfq | rest |  | history_kline | open、high、low、close、volume、amount |
| bars | HK | stock | futunn | PT1M、PT5M、PT15M、PT30M、PT1H、P1D、P1W、P1M | none、qfq、hfq | rest |  | history_kline | open、high、low、close、volume、amount |
| bars | HK | etf | futunn | PT1M、PT5M、PT15M、PT30M、PT1H、P1D、P1W、P1M | none、qfq、hfq | rest |  | history_kline | open、high、low、close、volume、amount |
| bars | US | stock | futunn | PT1M、PT5M、PT15M、PT30M、PT1H、P1D、P1W、P1M | none、qfq、hfq | rest | US：NYSE、NASDAQ | history_kline | open、high、low、close、volume、amount |
| bars | US | etf | futunn | PT1M、PT5M、PT15M、PT30M、PT1H、P1D、P1W、P1M | none、qfq、hfq | rest | US：NYSE、NASDAQ | history_kline | open、high、low、close、volume、amount |
| quotes | CN | stock | futunn | — | — | rest |  | stock_quote | timestamp、last_price、volume、amount |
| quotes | CN | index | futunn | — | — | rest |  | stock_quote | timestamp、last_price、volume、amount |
| quotes | CN | etf | futunn | — | — | rest |  | stock_quote | timestamp、last_price、volume、amount |
| quotes | HK | stock | futunn | — | — | rest |  | stock_quote | timestamp、last_price、volume、amount |
| quotes | HK | etf | futunn | — | — | rest |  | stock_quote | timestamp、last_price、volume、amount |
| quotes | US | stock | futunn | — | — | rest | US：NYSE、NASDAQ | stock_quote | timestamp、last_price、volume、amount |
| quotes | US | etf | futunn | — | — | rest | US：NYSE、NASDAQ | stock_quote | timestamp、last_price、volume、amount |
<!-- END GENERATED: futunn-capabilities -->

历史覆盖：

<!-- BEGIN GENERATED: futunn-history -->
| data_type | market | asset_type | variant | 历史覆盖 |
| --- | --- | --- | --- | --- |
| bars | CN | stock | futunn | PT1M、PT5M、PT15M、PT30M、PT1H → 2014-01-01 起；P1D、P1W、P1M → 1991-01-01 起 |
| bars | CN | index | futunn | PT1M、PT5M、PT15M、PT30M、PT1H → 2015-05-01 起；P1D、P1W、P1M → 1990-12-19 起 |
| bars | CN | etf | futunn | PT1M、PT5M、PT15M、PT30M、PT1H → 2015-07-01 起；P1D、P1W、P1M → 2005-02-23 起 |
| bars | HK | stock | futunn | PT1M、PT5M、PT15M、PT30M、PT1H → 2010-09-01 起；P1D、P1W、P1M → 2000-01-01 起 |
| bars | HK | etf | futunn | PT1M、PT5M、PT15M、PT30M、PT1H → 2015-04-01 起；P1D、P1W、P1M → 2000-01-01 起 |
| bars | US | stock | futunn | PT1M、PT5M、PT15M、PT30M、PT1H → 2015-05-01 起；P1D、P1W、P1M → 2000-01-01 起 |
| bars | US | etf | futunn | PT1M、PT5M、PT15M、PT30M、PT1H → 2015-04-01 起；P1D、P1W、P1M → 2000-01-01 起 |
| quotes | CN | stock | futunn | — |
| quotes | CN | index | futunn | — |
| quotes | CN | etf | futunn | — |
| quotes | HK | stock | futunn | — |
| quotes | HK | etf | futunn | — |
| quotes | US | stock | futunn | — |
| quotes | US | etf | futunn | — |
<!-- END GENERATED: futunn-history -->

## 标的代码映射

CN 资产类型的代码前缀见[实现事实表](#实现事实)：CN stock/index 支持 SH/SZ/BJ，CN ETF 仅 SH/SZ，CN/HK symbol 必须为纯数字；HK 数字代码补零五位；US 仅 NYSE/NASDAQ，前缀统一 US。美股 class-share 使用点记法直通，如 `US-NYSE-BRK.A` → `US.BRK.A`；含 `/` 拒绝。HK/US 指数、AMEX/OTC/IEX 和其他资产类型不声明。

## 分页、时间与单位

- ktype 与 autype 取事实表中的代码，均显式传参。
- start/end 按标的市场时区日历日期传递：CN/HK 为 UTC+8，US 为 America/New_York。
- 分钟族上游 end 不含当日，适配器 end +1 天；日/周/月不补偿。标准化后按原闭区间复核。
- time_key/data_time 为毫秒 Unix，统一北京时间；周/月线键位是上游周首/月首口径。
- 请求显式传每页行数（见事实表），保留 page_token 防御续页，翻页不超过事实表中的页数上限；仍有续页或行数达到观测上限以下一行时标 partial。上游单次响应的行数受该观测上限约束且可能不返回续页标记，因此不按请求窗口推断完整性；窗口恰好达到上限但内容完整时也可能标记 partial。
- `volume_precision=n` 时逐行 volume 除以 10^n；turnover→amount，各市场原币不换算。缺失/NaN/Inf 为 null。

## 上游行为

- 信封兼容 `ret_code/ret_msg` 与 `code/message` 两种形态。0 成功；-11 或 HTTP 429→`UPSTREAM_RATE_LIMITED`（-11 保留 Retry-After）；其他非零、HTTP≥400、非 JSON、结构畸形→`UPSTREAM_ERROR`。
- 历史 K 线首次成功可能占用独立标的额度；续页必须使用 page_token。行情权限/额度错误不吞掉。
- 合法 `kline_list=[]` 返回空批；行缺 time_key 是契约违背。
- 快照 body 为紧凑 JSON `{"code_list":["..."]}`，上游可能静默丢弃非法 code；匹配行缺失、data_time≤0 或 last_price 缺失均 loud 失败。
- 无盘口五档；盘前/盘后数据不透出。
- HTTP 客户端超时与应用层总超时同为 `TAPEHUB_UPSTREAM_TIMEOUT_SECONDS`；不跟随重定向，响应体上限见事实表，超限显式报错。

## 实现事实

下表由 `tools/docgen` 直接读适配器里的声明生成：分页上限、响应体上限、周期与复权代码、CN 代码前缀、快照的 extensions 白名单与 nonce 长度；bars 无扩展字段。快照的布尔字段原样透出上游标记。

<!-- BEGIN GENERATED: futunn-facts -->
| 项目 | 取值 |
| --- | --- |
| 每页请求行数 | 370 行 |
| 最多翻页数 | 15 页 |
| 观测到的上游单次响应行数上限 | 1000 行 |
| 响应体上限 | 32 MiB |
| 周期 → ktype | `P1D` → 2、`P1M` → 4、`P1W` → 3、`PT15M` → 7、`PT1H` → 9、`PT1M` → 1、`PT30M` → 8、`PT5M` → 6 |
| 复权 → autype | `hfq` → 2、`none` → 0、`qfq` → 1 |
| CN 资产类型的代码前缀 | `etf` → {`SSE` → `SH`、`SZSE` → `SZ`}、`index` → {`BSE` → `BJ`、`SSE` → `SH`、`SZSE` → `SZ`}、`stock` → {`BSE` → `BJ`、`SSE` → `SH`、`SZSE` → `SZ`} |
| quotes 数值 extensions 白名单 | `open_price`、`high_price`、`low_price`、`prev_close_price`、`turnover_rate`、`amplitude` |
| quotes 布尔 extensions 白名单 | `suspension` |
| nonce 长度 | 32 字符 |
<!-- END GENERATED: futunn-facts -->

## 路由

auto 参与范围与回退顺序统一见 [运维文档的内置回退链](../operations.md#内置回退链)，执行失败不换源。
