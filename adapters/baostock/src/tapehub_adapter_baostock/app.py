"""Baostock 适配器 HTTP 入口。"""

from tapehub_adapter_baostock.adapter import BaostockAdapter
from tapehub_adapter_baostock.environment import (
    CALL_TIMEOUT_SECONDS,
    IDLE_RELOGIN_SECONDS,
    MAX_INFLIGHT,
    SOCKET_TIMEOUT_SECONDS,
)
from tapehub_adapter_common.app import create_app as create_adapter_app
from tapehub_adapter_common.registration import registration_from_env


def create_app() -> object:
    adapter = BaostockAdapter(
        max_inflight=MAX_INFLIGHT.read(),
        socket_timeout=SOCKET_TIMEOUT_SECONDS.read(),
        call_timeout=CALL_TIMEOUT_SECONDS.read(),
        idle_relogin=IDLE_RELOGIN_SECONDS.read(),
    )
    return create_adapter_app(
        "tapehub-baostock-adapter", adapter, registration=registration_from_env("baostock")
    )


app = create_app()
