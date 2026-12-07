# Baostock adapter 运行说明

服务入口为 `tapehub_adapter_baostock.app:app`，容器单 worker，仅实现 `/internal/v1/bars`，`TAPEHUB_BAOSTOCK_MAX_INFLIGHT` 默认 4，无上游凭据。会话超时、空闲重登录、错误映射与截断口径以 gateway 的 `docs/providers/baostock.md` 为准，注册与续租见 [../protocol.md](../protocol.md)。会话锁与 socket 是进程内状态，不要以多 worker 或多 replica 方式运行。

以下实现细节由真实 SDK 的行为决定，改动前需对照理解。SDK 的 `send_msg` 以裸 `except` 吞掉包括 socket 超时在内的全部异常，再由调用方转成错误码 `10002007`，因此超时不会作为异常冒出 SDK，adapter 按“重登后仍为 `10002xxx`”识别超时。翻页时 SDK 的 `next()` 取下一页失败（收发被截断或应答报错）只返回 False 且不更新当前页，与“没有下一页”无法区分；adapter 以“调用后仍握着已读完的满页”识别失败，连接或登录态不可靠时作废会话并返回 `UPSTREAM_TIMEOUT` 504，显式的上游错误按错误码分类，不把截断的结果当成功返回。看门狗必须先 `shutdown` 再 `close`：另一线程正阻塞在 `recv` 上时，仅 `close` 不会唤醒它，内核里的读等待仍在继续。
