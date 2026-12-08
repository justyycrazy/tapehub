# Baostock adapter 运行说明

服务入口为 `tapehub_adapter_baostock.app:app`，容器单 worker，仅实现 `/internal/v1/bars`，无上游凭据。会话超时、空闲重登录、错误映射与截断口径以 gateway 的 `docs/providers/baostock.md` 为准，注册与续租见 [../protocol.md](../protocol.md)。会话锁与 socket 是进程内状态，不要以多 worker 或多 replica 方式运行。

环境变量在 `environment.py` 声明，默认值与说明见下表；表内区块由 `tools/docgen.py` 生成。

<!-- BEGIN GENERATED: baostock-environment -->
| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `TAPEHUB_BAOSTOCK_MAX_INFLIGHT` | `4` | 有界并发上限；实际会话操作仍由全局锁串行化 |
| `TAPEHUB_BAOSTOCK_SOCKET_TIMEOUT_SECONDS` | `20` | 会话 socket 单次读写超时秒数 |
| `TAPEHUB_BAOSTOCK_CALL_TIMEOUT_SECONDS` | `30` | 单次请求的总时限秒数（含登录与翻页），必须大于 socket 超时；调大 TapeHub 上游超时时同步调大 |
| `TAPEHUB_BAOSTOCK_IDLE_RELOGIN_SECONDS` | `180` | 会话空闲达到该秒数后，下一次请求先关闭旧连接再重新登录；0 表示关闭 |
<!-- END GENERATED: baostock-environment -->

以下实现细节由真实 SDK 的行为决定，改动前需对照理解。SDK 的 `send_msg` 以裸 `except` 吞掉包括 socket 超时在内的全部异常，再由调用方转成错误码 `10002007`，因此超时不会作为异常冒出 SDK，adapter 按“重登后仍为 `10002xxx`”识别超时。翻页时 SDK 的 `next()` 取下一页失败（收发被截断或应答报错）只返回 False 且不更新当前页，与“没有下一页”无法区分；adapter 以“调用后仍握着已读完的满页”识别失败，连接或登录态不可靠时作废会话并返回 `UPSTREAM_TIMEOUT` 504，显式的上游错误按错误码分类，不把截断的结果当成功返回。看门狗必须先 `shutdown` 再 `close`：另一线程正阻塞在 `recv` 上时，仅 `close` 不会唤醒它，内核里的读等待仍在继续。
