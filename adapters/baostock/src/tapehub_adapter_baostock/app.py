"""Baostock 适配器 HTTP 入口。"""

from tapehub_adapter_baostock.adapter import BaostockAdapter
from tapehub_adapter_common.app import create_app as create_adapter_app
from tapehub_adapter_common.config import env_float, env_int
from tapehub_adapter_common.registration import registration_from_env


def create_app() -> object:
    adapter = BaostockAdapter(
        max_inflight=env_int("TAPEHUB_BAOSTOCK_MAX_INFLIGHT", 4),
        socket_timeout=env_float("TAPEHUB_BAOSTOCK_SOCKET_TIMEOUT_SECONDS", 20.0),
        call_timeout=env_float("TAPEHUB_BAOSTOCK_CALL_TIMEOUT_SECONDS", 30.0),
        idle_relogin=env_float("TAPEHUB_BAOSTOCK_IDLE_RELOGIN_SECONDS", 180.0, minimum=0.0),
    )
    return create_adapter_app(
        "tapehub-baostock-adapter", adapter, registration=registration_from_env("baostock")
    )


app = create_app()
