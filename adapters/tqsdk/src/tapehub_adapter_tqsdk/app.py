"""TqSdk 适配器 HTTP 入口。"""

from tapehub_adapter_common.app import create_app as create_adapter_app
from tapehub_adapter_common.registration import registration_from_env
from tapehub_adapter_tqsdk.adapter import TqsdkAdapter
from tapehub_adapter_tqsdk.environment import (
    AUTH_PASSWORD,
    AUTH_USER,
    CONN_MODE,
    CONSTRUCT_TIMEOUT,
    FETCH_TIMEOUT,
    FIRST_SNAPSHOT_TIMEOUT,
    KLINE_SERIES_LIMIT,
    MAX_INFLIGHT_FETCH,
    STREAM_HEARTBEAT_SECONDS,
    STREAM_QUEUE_SIZE,
    SUBSCRIPTION_LIMIT,
    SUBSCRIPTION_LINGER_SECONDS,
)


def create_app() -> object:
    adapter = TqsdkAdapter(
        auth_user=AUTH_USER.read(),
        auth_password=AUTH_PASSWORD.read(),
        conn_mode=CONN_MODE.read(),
        max_inflight=MAX_INFLIGHT_FETCH.read(),
        first_snapshot_timeout=FIRST_SNAPSHOT_TIMEOUT.read(),
        subscription_limit=SUBSCRIPTION_LIMIT.read(),
        construct_timeout=CONSTRUCT_TIMEOUT.read(),
        fetch_timeout=FETCH_TIMEOUT.read(),
        kline_series_limit=KLINE_SERIES_LIMIT.read(),
        subscription_linger=SUBSCRIPTION_LINGER_SECONDS.read(),
        stream_queue_size=STREAM_QUEUE_SIZE.read(),
    )
    return create_adapter_app(
        "tapehub-tqsdk-adapter",
        adapter,
        quote_stream_heartbeat=STREAM_HEARTBEAT_SECONDS.read(),
        registration=registration_from_env("tqsdk"),
    )


app = create_app()
