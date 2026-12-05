# 富途 OpenAPI（futunn）

Go 标准库 HTTP 直连 `https://webapi.futunn.com`，无需 FutuOpenD。支持 CN 股票/指数/ETF、HK/US 股票/ETF 的 8 核心周期历史 K 线和同范围快照；纯 REST，不支持 SSE。variant/default_variant 均为 `futunn`。

## 凭据与签名

需要 `TAPEHUB_FUTUNN_APP_KEY` 和 `TAPEHUB_FUTUNN_PRIVATE_KEY_PATH`。私钥是与控制台上传公钥配对的未加密 PEM，支持 Ed25519、PKCS#1/PKCS#8 RSA，进程内只解析一次。

每请求签名原文为以下五段以 `\n` 连接：

1. 毫秒 Unix timestamp；
2. 大写 HTTP method；
3. request path；
4. 与实际请求逐字节一致的 query string（无为空）；
5. 请求体 SHA256 小写 hex（无 body 为空）。

Ed25519 直接签原文，RSA 使用 SHA256 + PKCS#1 v1.5。Base64 签名通过 `X-Api-Key`、`Authorization`（无 Bearer）、`X-Timestamp`、`X-Nonce` 四头发送；nonce 为 32 位安全随机字符。时钟偏差超过上游容忍窗口会鉴权失败，依赖宿主机校时。

Docker 私钥路径为 `/run/secrets/futunn_private_key.pem`，只读挂载，不进入镜像或日志。

## 能力与映射

历史端点 `GET /api/v1.0/quote/{code}/history-kline`，快照端点 `POST /api/v1.0/quote/stock-quote`。

| 市场 × asset_type | 周期 | adjust |
| --- | --- | --- |
| CN stock | PT1M/PT5M/PT15M/PT30M/PT1H/P1D/P1W/P1M | none/qfq/hfq |
| CN index | 同上 | none |
| CN/HK/US etf | 同上 | none/qfq/hfq |
| HK/US stock | 同上 | none/qfq/hfq |

ktype：PT1M→1、PT5M→6、PT15M→7、PT30M→8、PT1H→9、P1D→2、P1W→3、P1M→4；autype：none→0、qfq→1、hfq→2。均显式传参。

标准代码映射：CN stock/index 支持 SH/SZ/BJ，CN ETF 仅 SH/SZ；HK 数字代码补零五位；US 仅 NYSE/NASDAQ，前缀统一 US。美股 class-share 使用点记法直通，如 `US-NYSE-BRK.A` → `US.BRK.A`；含 `/` 拒绝。HK/US 指数、AMEX/OTC/IEX 和其他资产类型不声明。

## 时间、分页与单位

- start/end 按标的市场时区日历日期传递：CN/HK 为 UTC+8，US 为 America/New_York。
- 分钟族上游 end 不含当日，适配器 end +1 天；日/周/月不补偿。标准化后按原闭区间复核。
- time_key/data_time 为毫秒 Unix，统一北京时间；周/月线键位是上游周首/月首口径。
- 请求显式 `num=370`，保留 page_token 防御续页，最多 15 页；达到 5550 行时标 partial。实测日/周/分钟族上游会在 999/1000 行停止且不返回续页标记；所有周期达到该区间即保守标记 `partial=true`，不再根据 start/end 或节假日容忍度猜测完整性。窗口恰好达到上限但内容完整时也可能标记 partial，属于为避免静默截断而接受的保守取舍。
- `volume_precision=n` 时逐行 volume 除以 10^n；turnover→amount，各市场原币不换算。缺失/NaN/Inf 为 null。

## 上游行为定案

- 新旧信封兼容 `ret_code/ret_msg` 与 `code/message`。0 成功；-11→`UPSTREAM_RATE_LIMITED`（保留 Retry-After）；其他非零、HTTP≥400、非 JSON、结构畸形→`UPSTREAM_ERROR`。
- 历史 K 线首次成功可能占用独立标的额度；续页必须使用 page_token。行情权限/额度错误不吞掉。
- 合法 `kline_list=[]` 返回空批；行缺 time_key 是契约违背。
- 快照 body 为紧凑 JSON `{"code_list":["..."]}`，上游可能静默丢弃非法 code；匹配行缺失、data_time≤0 或 last_price 缺失均 loud 失败。
- 无盘口五档；盘前/盘后数据不透出。
- HTTP 客户端超时 20 秒，应用层默认 30 秒兜底；不跟随重定向，响应上限 32 MiB，超限显式报错。

## extensions 与路由

快照白名单：`open_price`、`high_price`、`low_price`、`prev_close_price`、`turnover_rate`、`amplitude`、`suspension`；bars 无扩展字段。

auto 参与范围与回退顺序统一见[运维文档的内置回退链](../operations.md#内置回退链)，执行失败后不会改投其他 Provider。
