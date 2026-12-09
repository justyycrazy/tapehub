"""TqSdk 适配器的环境变量声明；默认值与说明只在这里声明一次。"""

from typing import Any, overload

from tapehub_adapter_common.config import FloatSetting, IntSetting, Setting, TextSetting

AUTH_USER = TextSetting("TAPEHUB_TQSDK_AUTH_USER", "", "快期账户，只在本服务使用", strip=False)
AUTH_PASSWORD = TextSetting(
    "TAPEHUB_TQSDK_AUTH_PASSWORD", "", "快期密码，只在本服务使用", strip=False
)
CONN_MODE = TextSetting(
    "TAPEHUB_TQSDK_CONN_MODE", "shared", "共享 Runtime；可选 `per_request` 备用模式"
)
MAX_INFLIGHT_FETCH = IntSetting("TAPEHUB_TQSDK_MAX_INFLIGHT_FETCH", 16, "在飞 K 线上限")
FIRST_SNAPSHOT_TIMEOUT = FloatSetting("TAPEHUB_TQSDK_FIRST_SNAPSHOT_TIMEOUT", 5.0, "快照首包秒数")
SUBSCRIPTION_LIMIT = IntSetting("TAPEHUB_TQSDK_SUBSCRIPTION_LIMIT", 64, "休眠订阅回收阈值")
CONSTRUCT_TIMEOUT = FloatSetting(
    "TAPEHUB_TQSDK_CONSTRUCT_TIMEOUT", 30.0, "单次 Runtime 构造等待秒数"
)
FETCH_TIMEOUT = FloatSetting(
    "TAPEHUB_TQSDK_FETCH_TIMEOUT", 25.0, "单次 K 线标的校验与序列初始化总超时"
)
KLINE_SERIES_LIMIT = IntSetting("TAPEHUB_TQSDK_KLINE_SERIES_LIMIT", 64, "常驻 K 线序列组合回收阈值")
SUBSCRIPTION_LINGER_SECONDS = FloatSetting(
    "TAPEHUB_TQSDK_SUBSCRIPTION_LINGER_SECONDS", 60.0, "引用归零后转休眠前的保留时间"
)
STREAM_QUEUE_SIZE = IntSetting(
    "TAPEHUB_TQSDK_STREAM_QUEUE_SIZE", 64, "每内部 SSE 客户端 quote 缓冲长度"
)
STREAM_HEARTBEAT_SECONDS = FloatSetting(
    "TAPEHUB_TQSDK_STREAM_HEARTBEAT_SECONDS",
    15.0,
    "内部 SSE 保活间隔，允许 0.1～30 秒；所有浮点配置拒绝 NaN/Inf",
    minimum=0.1,
    maximum=30.0,
)

SETTINGS = (
    AUTH_USER,
    AUTH_PASSWORD,
    CONN_MODE,
    MAX_INFLIGHT_FETCH,
    FIRST_SNAPSHOT_TIMEOUT,
    SUBSCRIPTION_LIMIT,
    CONSTRUCT_TIMEOUT,
    FETCH_TIMEOUT,
    KLINE_SERIES_LIMIT,
    SUBSCRIPTION_LINGER_SECONDS,
    STREAM_QUEUE_SIZE,
    STREAM_HEARTBEAT_SECONDS,
)


@overload
def declared_default(value: int | None, setting: IntSetting) -> int: ...


@overload
def declared_default(value: float | None, setting: FloatSetting) -> float: ...


@overload
def declared_default(value: str | None, setting: TextSetting) -> str: ...


def declared_default(value: Any, setting: Setting) -> Any:
    """未显式给出的参数回落到声明的默认值；构造函数与 Runtime 不另存一份默认值。"""
    return setting.default if value is None else value
