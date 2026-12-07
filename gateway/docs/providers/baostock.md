# Baostock（baostock）

Baostock 官方 Python SDK 由 `tapehub-baostock-adapter` 单进程容器承载。内部 REST 只接收标准查询和 operation，公共能力、路由、分页与响应仍由 TapeHub 管理。

## 启用与能力

- adapter 向 TapeHub 注册且心跳租约有效时启用；Compose 同时启用 `baostock` profile 和配置共享注册令牌，TapeHub 不配置 adapter URL。
- 免费上游无需凭据；单 variant `baostock`。只支持 bars，不支持 quotes/SSE。
- CN stock/etf：P1D/P1W/P1M 与 PT5M/PT15M/PT30M/PT1H，none/qfq/hfq；CN index：仅日/周/月与 none。ETF 日/周/月线数据自 2005-02-23 起，分钟线数据自 2026-01-01 起，更早的范围上游不返回数据。
- 所有组合调用 `query_history_k_data_plus`，完整声明见 `configs/providers/baostock.yaml`。`exchanges` 仅声明 SSE/SZSE，BSE 在选源和显式 operation 解析阶段即被拒绝，不会进入 auto 执行链；指数分钟线不声明。

## 参数、时间与数值

- `CN-SSE-600000 → sh.600000`，`CN-SZSE-000001 → sz.000001`。
- 周期映射为 `d/w/m/5/15/30/60`；PT1H 对应上游 60 分钟线，不与 PT60M 混用。
- 复权 `none→3`、`qfq→2`、`hfq→1`，始终显式传递。Baostock 使用自身涨跌幅复权口径，跨 Provider 复权序列不保证一致。
- fields 按资产与周期族显式写全；分钟线只请求 date/time、OHLC 与量额。
- 日/周/月线为交易日北京时间零点；分钟线使用 `date + time`，time 为 bar 终点并保留毫秒。
- volume 已为股，amount 为元；空串、NaN、Inf → null，真实 0 保留。

## 会话与截断

SDK 的 login/query 使用模块级全局 socket 且非线程安全。adapter 以全局锁串行化登录、查询与行收集，懒登录并在进程内复用，空闲超过阈值时重登录；遇到未登录 `10001001` 或网络类 `10002xxx` 时重登一次并重试一次。SDK 明确的参数、日期、代码、指标及支持范围错误（`10004005`–`10004015` 中已分类项、`10004018`）映射 `INVALID_REQUEST` 422；`10001005` 登录数上限和认证、权限、黑名单错误因恢复语义不明确保持 `UPSTREAM_ERROR` 502，以受控 `details.reason` 区分，不伪造 `retry_after`。不主动并发创建多个会话，不支持多 replica 共享状态。

上游单次达 5000 行时 `partial=true`，该判断基于过滤/分页前原始行数。宽分钟窗口可能超过 30 秒；需要时将 TapeHub `TAPEHUB_UPSTREAM_TIMEOUT_SECONDS` 调至 120，并同步调大 `TAPEHUB_BAOSTOCK_CALL_TIMEOUT_SECONDS`。common 路由监听客户端断开，已放弃且仍在等待全局锁的请求在登录和查询前退出，不发起上游调用；已经进入第三方同步 SDK 的调用不能强杀线程，服务以有界并发防止无限堆积。

SDK 的会话 socket 自身没有超时：上游不应答时 `recv` 永久阻塞，对端关闭连接时 `recv` 空转，两者都不产生错误码。adapter 在登录后给 socket 设读写超时（`TAPEHUB_BAOSTOCK_SOCKET_TIMEOUT_SECONDS`，默认 20 秒；它只约束单次读写，正常查询一次读的等待最长约 7 秒，不约束整次多页查询），并以看门狗在单次请求超过 `TAPEHUB_BAOSTOCK_CALL_TIMEOUT_SECONDS`（默认 30 秒）后 `shutdown` 并关闭会话 socket；超时按网络类错误重登一次并重试一次，仍不通则返回 `UPSTREAM_TIMEOUT` 504；翻页途中被截断或上游报错同样返回错误（`UPSTREAM_TIMEOUT` 504 或对应的上游错误），不会把不完整的数据当成功结果。总时限默认与网关的 `TAPEHUB_UPSTREAM_TIMEOUT_SECONDS` 相同，网关先对客户端超时，adapter 随即回收线程与并发名额，Provider 不会因一次不应答而持续拒绝服务。把 `TAPEHUB_UPSTREAM_TIMEOUT_SECONDS` 调到 120 以容纳宽分钟窗口时，`TAPEHUB_BAOSTOCK_CALL_TIMEOUT_SECONDS` 需同步调大并保持不小于该值，否则 adapter 会先于网关中断正常的宽分钟查询；socket 超时只在单次读写的等待明显变长时才需要调大。

上游在会话空闲数分钟后不再应答该连接，也不返回任何错误：空闲 180 秒后的请求仍正常，空闲 300 秒后的请求得不到应答。adapter 以会话最近一次经过上游的时间计算空闲，达到 `TAPEHUB_BAOSTOCK_IDLE_RELOGIN_SECONDS`（默认 180 秒，0 表示关闭）后，下一次请求先关闭旧 socket 再重登录，而不是把请求发到可能已失效的连接上等满 socket 超时。先关后登是为了避免两条连接短暂并存，上游禁止并发连接；重登录处于同一总时限之内，卡住时同样返回 `UPSTREAM_TIMEOUT` 504。

extensions 白名单：

- 个股日线：`prev_close/turnover_rate/pct_change/trade_status/is_st/pe_ttm/pb_mrq/ps_ttm/pcf_ncf_ttm`；
- 指数与 ETF 日线：`prev_close/pct_change`；
- 周月线：`turnover_rate/pct_change`；
- 分钟线：无。
