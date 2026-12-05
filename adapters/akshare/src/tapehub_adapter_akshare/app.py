"""AkShare 适配器 HTTP 入口。"""

import logging

from tapehub_adapter_akshare.adapter import AkshareAdapter
from tapehub_adapter_common.app import create_app as create_adapter_app
from tapehub_adapter_common.config import env_float, env_int
from tapehub_adapter_common.registration import registration_from_env

logger = logging.getLogger("tapehub_adapter")


def _check_sdk_operations() -> None:
    """进入服务前确认已解析 operation 在安装的 SDK 顶层存在。

    缺失时记 ERROR 并使启动失败，避免容器健康但请求全部返回 501。
    """
    try:
        import akshare as ak
    except ImportError as exc:
        logger.error("akshare SDK is not installed; the adapter cannot serve any operation.")
        raise RuntimeError("akshare SDK is not installed.") from exc
    from tapehub_adapter_akshare.response_mapper import OPERATIONS

    missing = [name for name in OPERATIONS if getattr(ak, name, None) is None]
    if missing:
        logger.error("installed akshare SDK lacks resolved operations: %s", ", ".join(missing))
        raise RuntimeError(f"installed akshare SDK lacks resolved operations: {', '.join(missing)}")


def create_app() -> object:
    _check_sdk_operations()
    adapter = AkshareAdapter(
        max_inflight=env_int("TAPEHUB_AKSHARE_MAX_INFLIGHT", 4),
        failure_threshold=env_int("TAPEHUB_AKSHARE_EASTMONEY_FAILURE_THRESHOLD", 3),
        cooldown_seconds=env_float("TAPEHUB_AKSHARE_EASTMONEY_COOLDOWN_SECONDS", 300.0),
        repeat_cooldown_seconds=env_float(
            "TAPEHUB_AKSHARE_EASTMONEY_REPEAT_COOLDOWN_SECONDS", 2400.0
        ),
        half_open_timeout_seconds=env_float(
            "TAPEHUB_AKSHARE_EASTMONEY_HALF_OPEN_TIMEOUT_SECONDS", 30.0
        ),
    )
    return create_adapter_app(
        "tapehub-akshare-adapter", adapter, registration=registration_from_env("akshare")
    )


app = create_app()
