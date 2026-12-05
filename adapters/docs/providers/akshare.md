# AkShare adapter 运行说明

服务入口为 `tapehub_adapter_akshare.app:app`，容器单 worker，仅实现 `/internal/v1/bars`。`TAPEHUB_AKSHARE_MAX_INFLIGHT` 默认 4；无上游凭据。同步 SDK 调用在有界线程池中执行，客户端取消不会强杀已开始的上游调用。设置 `TAPEHUB_GATEWAY_URL` 后按 [../protocol.md](../protocol.md) 注册和续租；adapter 可独立上下线，TapeHub 无需配置静态 URL。

代码、复权、单位、时区和全量拉取接口的详细行为以 gateway 的 `docs/providers/akshare.md` 为公共说明，以本服务 `request_mapper.py`/`response_mapper.py` 为实现。依赖精确锁定 `akshare==1.20.70`，operation 名即 SDK 函数名；启动自检在进入服务前确认已解析 operation 同名的 SDK 函数在顶层存在，缺失或 SDK 未安装时记 ERROR 日志并启动失败，运行时缺失仍返回 `PROVIDER_NOT_IMPLEMENTED`，未知标的映射返回 `UNSUPPORTED_CAPABILITY`。SDK 主动抛出的 `InvalidParameterError`（起止日期、无效代码等参数校验）映射 422 `INVALID_REQUEST`，其余 SDK 异常映射 `UPSTREAM_ERROR`。

东财熔断识别 SDK 公开 `RateLimitError`（含 `Push2RateLimitError`）和明确 HTTP 429，确认后立即返回 429；连接类传输故障达到 `TAPEHUB_AKSHARE_EASTMONEY_FAILURE_THRESHOLD`（默认 3）后触发保护性冷却但保持 502。`TAPEHUB_AKSHARE_EASTMONEY_COOLDOWN_SECONDS` 默认 300，`TAPEHUB_AKSHARE_EASTMONEY_REPEAT_COOLDOWN_SECONDS` 默认 2400。冷却到期使用单 half-open 探针，`TAPEHUB_AKSHARE_EASTMONEY_HALF_OPEN_TIMEOUT_SECONDS` 默认 30；租约到期重开冷却，只有当前探针的成功才能复位，迟到结果被忽略。`retry_after` 不承诺上游恢复，租约也不强杀 SDK 线程。熔断状态仅存在当前进程，新浪/腾讯不经过该状态机。打开或重开冷却时以 WARNING 记录原因、连续冷却次数和时长，half-open 与成功关闭以 INFO 记录；普通成功和冷却期重复拒绝不增加状态日志，迟到结果不记录恢复。公共错误日志的 reason 只接受 `tapehub_adapter_common.reasons` 统一注册的运营标识，`retry_after` 只接受有限非负数值。
