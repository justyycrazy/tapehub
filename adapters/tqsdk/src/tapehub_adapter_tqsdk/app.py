"""TqSdk 适配器 HTTP 入口。"""

import os

from tapehub_adapter_common.app import create_app as create_adapter_app
from tapehub_adapter_common.config import env_float, env_int
from tapehub_adapter_common.registration import registration_from_env
from tapehub_adapter_tqsdk.adapter import TqsdkAdapter


def create_app() -> object:
    adapter = TqsdkAdapter(
        auth_user=os.getenv("TAPEHUB_TQSDK_AUTH_USER", ""),
        auth_password=os.getenv("TAPEHUB_TQSDK_AUTH_PASSWORD", ""),
        conn_mode=os.getenv("TAPEHUB_TQSDK_CONN_MODE", "shared").strip() or "shared",
        max_inflight=env_int("TAPEHUB_TQSDK_MAX_INFLIGHT_FETCH", 16),
        first_snapshot_timeout=env_float("TAPEHUB_TQSDK_FIRST_SNAPSHOT_TIMEOUT", 5.0),
        subscription_limit=env_int("TAPEHUB_TQSDK_SUBSCRIPTION_LIMIT", 64),
        construct_timeout=env_float("TAPEHUB_TQSDK_CONSTRUCT_TIMEOUT", 30.0),
        fetch_timeout=env_float("TAPEHUB_TQSDK_FETCH_TIMEOUT", 25.0),
        kline_series_limit=env_int("TAPEHUB_TQSDK_KLINE_SERIES_LIMIT", 64),
        subscription_linger=env_float("TAPEHUB_TQSDK_SUBSCRIPTION_LINGER_SECONDS", 60.0),
        stream_queue_size=env_int("TAPEHUB_TQSDK_STREAM_QUEUE_SIZE", 64),
    )
    return create_adapter_app(
        "tapehub-tqsdk-adapter",
        adapter,
        quote_stream_heartbeat=env_float(
            "TAPEHUB_TQSDK_STREAM_HEARTBEAT_SECONDS",
            15.0,
            minimum=0.1,
            maximum=30.0,
        ),
        registration=registration_from_env("tqsdk"),
    )


app = create_app()
