# AkShare（akshare）

AkShare 是 Python 公开数据聚合库，由 sibling 项目的 `tapehub-akshare-adapter` 单进程容器承载。TapeHub 不导入 Python SDK；Go `remote.Adapter` 调用内部 REST，Python 完成上游代码、字段、单位和时区转换，Go 再做闭区间复核、排序分页与公共响应。

## 启用与交付

- adapter 向 TapeHub 注册且心跳租约有效时启用；Compose 同时启用 `akshare` profile 和配置共享注册令牌，不再需要 TapeHub 配置 adapter URL。
- 无上游凭据，服务只有一个 Uvicorn worker，`TAPEHUB_AKSHARE_MAX_INFLIGHT` 默认 4。
- 只声明 bars，不支持 quotes/SSE。variant 为 `eastmoney`、`sina`、`tencent`；stock/index/etf 默认 eastmoney，contract/continuous 默认 sina。
- 能力与全部六维 operation match 以 `configs/providers/akshare.yaml` 为准；上游事实按已验证的 akshare 1.20.70 编写（依赖精确锁定 `akshare==1.20.70`），operation 名即 SDK 函数名，SDK 升级后需离线契约回归，必要时另行真实探针复验。
- adapter 启动自检：进入服务前逐一确认已解析 operation 同名的 SDK 函数在顶层存在，缺失或 SDK 未安装时记 ERROR 日志并启动失败；避免出现容器健康、目录 `enabled=true` 但请求全部 `PROVIDER_NOT_IMPLEMENTED` 的状态。

## 能力与调用

| 市场/资产 | variant | 上游接口 | 周期 | adjust |
| --- | --- | --- | --- | --- |
| CN stock | eastmoney | `stock_zh_a_hist_em` | P1D/P1W/P1M | none/qfq/hfq |
| CN stock | sina | `stock_zh_a_hist_sina` | P1D | none/qfq/hfq |
| CN stock | tencent | `stock_zh_a_hist_tx` | P1D | none/qfq/hfq |
| CN index | eastmoney | `index_zh_hist_em` | P1D/P1W/P1M | none |
| CN index | sina/tencent | `index_zh_daily_sina` / `index_zh_daily_tx` | P1D | none |
| CN etf | eastmoney | `fund_etf_hist_em` | P1D/P1W/P1M | none/qfq/hfq |
| HK stock | eastmoney | `stock_hk_hist_em` | P1D/P1W/P1M | none/qfq/hfq |
| US stock | eastmoney | `stock_us_hist_em` | P1D/P1W/P1M | none/qfq/hfq |
| CN contract/continuous | sina | `futures_zh_daily_sina` | P1D | none |

akshare 1.20 系列对一批函数改名，1.20.70 起生效的对应关系：`stock_zh_a_hist→stock_zh_a_hist_em`、`stock_zh_a_daily→stock_zh_a_hist_sina`（函数被重写并新增 `period` 参数，本服务仍只声明日线）、`index_zh_a_hist→index_zh_hist_em`、`stock_zh_index_daily→index_zh_daily_sina`、`stock_zh_index_daily_tx→index_zh_daily_tx`、`stock_hk_hist→stock_hk_hist_em`、`stock_us_hist→stock_us_hist_em`。`stock_zh_a_hist_tx`、`fund_etf_hist_em`、`futures_zh_daily_sina` 名称未变，但腾讯两个接口的返回列与单位有变化，见下文单位说明。

所有上游参数显式传递；东财周期为 daily/weekly/monthly，复权 `none→""`、`qfq→qfq`、`hfq→hfq`。新浪/腾讯个股与指数、新浪期货只声明日线；新浪个股的 `period` 由 adapter 按周期推导，manifest 未声明的周期在参数推导阶段拒绝。

## 标的、时间与单位

- 东财 CN 个股/ETF/指数使用纯六位代码，支持已验证的 SSE/SZSE/BSE；新浪个股支持 `sh/sz/bj` 前缀，腾讯个股只支持 SSE/SZSE。
- 指数新浪/腾讯使用 `sh/sz` 前缀；东财指数使用纯代码，由上游映射表判定市场。
- 港股数字代码补零至五位；美股 NASDAQ→`105.`、NYSE→`106.`，manifest 的 US `exchanges` 也只声明这两所，其他交易所在 operation 解析阶段拒绝。
- 新浪主连为品种代码加 `0`；单一合约原样传递。
- CN/HK 日线为交易日北京时间零点；美股日线先按美东零点确定交易日，公共证券日/周/月线周期键最终统一为该日北京时间 00:00。
- 东财 CN 个股与 ETF volume 从手换算为股（×100）；新浪/腾讯个股及港美股为股。东财指数 volume 同样从手换算为股（×100），与新浪/腾讯口径一致；腾讯指数 volume 为新 SDK 已换算的股（原始手 ×100），换手率为小数、成交额为元，但本服务仅透出 volume。期货 amount 不存在时为 null。

## 截断、错误与成本

部分接口无有效服务端时间过滤：新浪指数、新浪期货以及东财港美股可能全量拉取，由 Python 先过滤窗口、Go 再复核。请求成本与查询窗口无关，且公开聚合接口无 SLA，因此 AkShare 仅在 CN 个股/指数/ETF auto 路由中居尾位；期货与港美股只可显式指定。执行失败不重试、不换源。

SDK 缺失映射 `PROVIDER_NOT_IMPLEMENTED`，参数/标的不支持映射 `UNSUPPORTED_CAPABILITY`。1.20.70 起部分函数主动抛出异常：SDK 参数校验（起止日期顺序、无效代码等 `InvalidParameterError`，各 variant 都可能出现）映射 422 `INVALID_REQUEST`；`APIError`、`DataParsingError` 与 `NetworkError`、requests 传输异常等其余 SDK 异常映射 `UPSTREAM_ERROR`。缺失/NaN/Inf 为 null，不用 0 冒充。

东财 variant 使用进程内熔断：SDK 公开 `RateLimitError`（含 `Push2RateLimitError`）或明确 HTTP 429 立即返回 `UPSTREAM_RATE_LIMITED` 并开启冷却；无响应的连接错误、超时或分块传输中断连续达到 `TAPEHUB_AKSHARE_EASTMONEY_FAILURE_THRESHOLD`（默认 3）后开启保护性冷却，但仍返回 `UPSTREAM_ERROR`，不把普通异常冒充限流。首次冷却由 `TAPEHUB_AKSHARE_EASTMONEY_COOLDOWN_SECONDS` 控制（默认 300 秒），连续冷却周期再次失败使用 `TAPEHUB_AKSHARE_EASTMONEY_REPEAT_COOLDOWN_SECONDS`（默认 2400 秒）。到期仅允许一个 half-open 调用，其他请求快速失败；`TAPEHUB_AKSHARE_EASTMONEY_HALF_OPEN_TIMEOUT_SECONDS`（默认 30 秒）限制探针租约，到期重开冷却，迟到结果不得改变后续状态，成功后复位。`retry_after` 在冷却和 half-open 等待期间均有意义，但只表示本地最早重试时间，不保证上游解封，也不强杀 SDK 线程。JSON/字段映射、参数错误和空结果不进入失败计数，新浪/腾讯不受影响。状态不跨进程或 replica 共享，不新增全局调用间隔。

日志只记录状态转换：打开或重开冷却时以 WARNING 输出原因、连续冷却次数和冷却秒数，开始 half-open 与成功关闭时以 INFO 记录；普通成功请求和冷却期重复拒绝不增加状态日志，迟到探针结果不产生恢复日志。公共请求错误日志仅输出 `tapehub_adapter_common.reasons` 统一注册的 reason 和有限、非负的 `retry_after`，未知 reason、异常正文、URL、行情响应和凭据不进入日志。

extensions 白名单：东财 K 线族 `amplitude/pct_change/change/turnover_rate`；新浪个股 `outstanding_share/turnover`；腾讯个股 `turnover`；新浪期货 `hold/settle`；新浪/腾讯指数无扩展字段。其他原始列不透出。
