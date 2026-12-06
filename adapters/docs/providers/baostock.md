# Baostock adapter 运行说明

服务入口为 `tapehub_adapter_baostock.app:app`，容器单 worker，仅实现 `/internal/v1/bars`。`TAPEHUB_BAOSTOCK_MAX_INFLIGHT` 默认 4，无上游凭据。设置 `TAPEHUB_GATEWAY_URL` 后按 [../protocol.md](../protocol.md) 注册和续租；adapter 可独立上下线，TapeHub 无需配置静态 URL。

SDK 全局 socket 非线程安全，服务使用模块级锁串行化登录、查询和行收集；会话懒登录并复用，未登录/网络类错误重登一次、重试一次。不要以多 worker 或多 replica 方式共享该状态。明确的请求侧 SDK 错误返回 `INVALID_REQUEST` 422，账号登录数、认证、权限和黑名单错误保持 `UPSTREAM_ERROR` 502 并带受控 reason。达 5000 原始行时 `partial=true`。宽分钟查询超时由 TapeHub 总超时控制。

SDK 的会话 socket 自身没有超时，连接被黑洞时 `recv` 永久阻塞，对端关闭连接时 `recv` 立即返回空字节而空转，两种情况都不会返回错误码，重登逻辑因此无法触发。adapter 以两层保护兜底：每次登录后给会话 socket 设读写超时 `TAPEHUB_BAOSTOCK_SOCKET_TIMEOUT_SECONDS`（默认 90 秒），超时按网络类错误重登一次并重试；进程级看门狗在单次请求超过 `TAPEHUB_BAOSTOCK_CALL_TIMEOUT_SECONDS`（默认 100 秒，必须大于前者）后关闭会话 socket，覆盖登录阶段 `connect` 卡住、空转以及重试仍未返回的情况。两者最终都返回 `UPSTREAM_TIMEOUT` 504，持锁线程随即返回并归还并发名额，上游恢复后无需重启进程。

两处实现细节由真实 SDK 的行为决定，改动前需对照理解。SDK 的 `send_msg` 以裸 `except` 吞掉包括 socket 超时在内的全部异常，再由调用方转成错误码 `10002007`，因此超时不会作为异常冒出 SDK，adapter 按“重登后仍为 `10002xxx`”识别超时。看门狗必须先 `shutdown` 再 `close`：另一线程正阻塞在 `recv` 上时，仅 `close` 不会唤醒它，内核里的读等待仍在继续。
