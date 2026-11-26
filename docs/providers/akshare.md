# AkShare（akshare）

AkShare 是 Python 公开数据聚合库，由 sibling 项目的 `tapehub-akshare-adapter` 单进程容器承载。TapeHub 不导入 Python SDK；Go `remote.Adapter` 调用内部 REST，Python 完成上游代码、字段、单位和时区转换，Go 再做闭区间复核、排序分页与公共响应。

## 启用与交付

- adapter 向 TapeHub 注册且心跳租约有效时启用；Compose 同时启用 `akshare` profile 和配置共享注册令牌，不再需要 TapeHub 配置 adapter URL。
- 无上游凭据，服务只有一个 Uvicorn worker，`TAPEHUB_AKSHARE_MAX_INFLIGHT` 默认 4。
- 只声明 bars，不支持 quotes/SSE。variant 为 `eastmoney`、`sina`、`tencent`；stock/index/etf 默认 eastmoney，contract/continuous 默认 sina。
- 能力与全部六维 operation match 以 `configs/providers/akshare.yaml` 为准；上游事实继承旧 Python 分支已验证映射，SDK 升级后需离线契约回归，必要时另行真实探针复验。

## 能力与调用

| 市场/资产 | variant | 上游接口 | 周期 | adjust |
| --- | --- | --- | --- | --- |
| CN stock | eastmoney | `stock_zh_a_hist` | P1D/P1W/P1M | none/qfq/hfq |
| CN stock | sina | `stock_zh_a_daily` | P1D | none/qfq/hfq |
| CN stock | tencent | `stock_zh_a_hist_tx` | P1D | none/qfq/hfq |
| CN index | eastmoney | `index_zh_a_hist` | P1D/P1W/P1M | none |
| CN index | sina/tencent | `stock_zh_index_daily` / `stock_zh_index_daily_tx` | P1D | none |
| CN etf | eastmoney | `fund_etf_hist_em` | P1D/P1W/P1M | none/qfq/hfq |
| HK stock | eastmoney | `stock_hk_hist` | P1D/P1W/P1M | none/qfq/hfq |
| US stock | eastmoney | `stock_us_hist` | P1D/P1W/P1M | none/qfq/hfq |
| CN contract/continuous | sina | `futures_zh_daily_sina` | P1D | none |

所有上游参数显式传递；东财周期为 daily/weekly/monthly，复权 `none→""`、`qfq→qfq`、`hfq→hfq`。新浪/腾讯个股与指数、新浪期货只声明日线。

## 标的、时间与单位

- 东财 CN 个股/ETF/指数使用纯六位代码，支持已验证的 SSE/SZSE/BSE；新浪个股支持 `sh/sz/bj` 前缀，腾讯个股只支持 SSE/SZSE。
- 指数新浪/腾讯使用 `sh/sz` 前缀；东财指数使用纯代码，由上游映射表判定市场。
- 港股数字代码补零至五位；美股 NASDAQ→`105.`、NYSE→`106.`，manifest 的 US `exchanges` 也只声明这两所，其他交易所在 operation 解析阶段拒绝。
- 新浪主连为品种代码加 `0`；单一合约原样传递。
- CN/HK 日线为交易日北京时间零点；美股日线为美东零点，再转北京时间，因此夏令时/冬令时分别为 12:00/13:00。
- 东财 CN 个股与 ETF volume 从手换算为股（×100）；新浪/腾讯个股及港美股为股。指数 volume 保持上游口径；期货 amount 不存在时为 null。

## 截断、错误与成本

部分接口无有效服务端时间过滤：新浪指数、新浪期货以及东财港美股可能全量拉取，由 Python 先过滤窗口、Go 再复核。请求成本与查询窗口无关，且公开聚合接口无 SLA，因此 AkShare 仅在 CN 个股/指数/ETF auto 路由中居尾位；期货与港美股只可显式指定。执行失败不重试、不换源。

SDK 缺失映射 `PROVIDER_NOT_IMPLEMENTED`，参数/标的不支持映射 `UNSUPPORTED_CAPABILITY`，其余 SDK 异常映射 `UPSTREAM_ERROR`。缺失/NaN/Inf 为 null，不用 0 冒充。

extensions 白名单：东财 K 线族 `amplitude/pct_change/change/turnover_rate`；新浪个股 `outstanding_share/turnover`；腾讯个股 `turnover`；新浪期货 `hold/settle`；新浪/腾讯指数无扩展字段。其他原始列不透出。
