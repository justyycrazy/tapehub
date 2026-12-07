# AkShare adapter 运行说明

服务入口为 `tapehub_adapter_akshare.app:app`，容器单 worker，仅实现 `/internal/v1/bars`，`TAPEHUB_AKSHARE_MAX_INFLIGHT` 默认 4，无上游凭据。同步 SDK 调用在有界线程池中执行，客户端取消不会强杀已开始的上游调用。注册与续租见 [../protocol.md](../protocol.md)。

能力、代码与字段映射、SDK 异常映射、启动自检与东财熔断以 gateway 的 `docs/providers/akshare.md` 为准，本服务以 `request_mapper.py`/`response_mapper.py` 实现。运行时 SDK 缺少已解析的 operation 返回 `PROVIDER_NOT_IMPLEMENTED`，未知标的映射返回 `UNSUPPORTED_CAPABILITY`。
