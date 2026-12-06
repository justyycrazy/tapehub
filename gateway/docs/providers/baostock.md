# Baostock（baostock）

Baostock 官方 Python SDK 由 `tapehub-baostock-adapter` 单进程容器承载。内部 REST 只接收标准查询和 operation，公共能力、路由、分页与响应仍由 TapeHub 管理。

## 启用与能力

- adapter 向 TapeHub 注册且心跳租约有效时启用；Compose 同时启用 `baostock` profile 和配置共享注册令牌，TapeHub 不配置 adapter URL。
- 免费上游无需凭据；单 variant `baostock`。只支持 bars，不支持 quotes/SSE。
- CN stock/etf：P1D/P1W/P1M 与 PT5M/PT15M/PT30M/PT1H，none/qfq/hfq；CN index：仅日/周/月与 none。
- 所有组合调用 `query_history_k_data_plus`，完整声明见 `configs/providers/baostock.yaml`。`exchanges` 仅声明 SSE/SZSE，BSE 在选源和显式 operation 解析阶段即被拒绝，不会进入 auto 执行链；指数分钟线不声明。

## 参数、时间与数值

- `CN-SSE-600000 → sh.600000`，`CN-SZSE-000001 → sz.000001`。
- 周期映射为 `d/w/m/5/15/30/60`；PT1H 对应上游 60 分钟线，不与 PT60M 混用。
- 复权 `none→3`、`qfq→2`、`hfq→1`，始终显式传递。Baostock 使用自身涨跌幅复权口径，跨 Provider 复权序列不保证一致。
- fields 按资产与周期族显式写全；分钟线只请求 date/time、OHLC 与量额。
- 日/周/月线为交易日北京时间零点；分钟线使用 `date + time`，time 为 bar 终点并保留毫秒。
- volume 已为股，amount 为元；空串、NaN、Inf → null，真实 0 保留。

## 会话与截断

SDK 的 login/query 使用模块级全局 socket 且非线程安全。adapter 以全局锁串行化登录、查询与行收集，懒登录并在进程内复用；遇到未登录 `10001001` 或网络类 `10002xxx` 时重登一次并重试一次。SDK 明确的参数、日期、代码、指标及支持范围错误（`10004005`–`10004015` 中已分类项、`10004018`）映射 `INVALID_REQUEST` 422；`10001005` 登录数上限和认证、权限、黑名单错误因恢复语义不明确保持 `UPSTREAM_ERROR` 502，以受控 `details.reason` 区分，不伪造 `retry_after`。不主动并发创建多个会话，不支持多 replica 共享状态。

上游单次达 5000 行时 `partial=true`，该判断基于过滤/分页前原始行数。宽分钟窗口可能超过 30 秒；需要时将 TapeHub `TAPEHUB_UPSTREAM_TIMEOUT_SECONDS` 调至 120。common 路由监听客户端断开，已放弃且仍在等待全局锁的请求在登录和查询前退出，不发起上游调用；已经进入第三方同步 SDK 的调用不能强杀线程，服务以有界并发防止无限堆积。

SDK 的会话 socket 自身没有超时：上游不应答时 `recv` 永久阻塞，对端关闭连接时 `recv` 空转，两者都不产生错误码。adapter 在登录后给 socket 设读写超时（`TAPEHUB_BAOSTOCK_SOCKET_TIMEOUT_SECONDS`，默认 90 秒），并以看门狗在单次请求超过 `TAPEHUB_BAOSTOCK_CALL_TIMEOUT_SECONDS`（默认 100 秒）后 `shutdown` 并关闭会话 socket；超时按网络类错误重登一次并重试一次，仍不通则返回 `UPSTREAM_TIMEOUT` 504。默认配置下网关先对客户端超时（30 秒），adapter 随后回收线程与并发名额，Provider 不会因一次不应答而持续拒绝服务。把 `TAPEHUB_UPSTREAM_TIMEOUT_SECONDS` 调到 120 时，adapter 的两个时限需同步调大并保持大于该值，否则 adapter 会先于网关中断正常的宽分钟查询。

extensions 白名单：

- 个股日线：`prev_close/turnover_rate/pct_change/trade_status/is_st/pe_ttm/pb_mrq/ps_ttm/pcf_ncf_ttm`；
- 指数与 ETF 日线：`prev_close/pct_change`；
- 周月线：`turnover_rate/pct_change`；
- 分钟线：无。
