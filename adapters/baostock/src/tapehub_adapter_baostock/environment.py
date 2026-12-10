"""Baostock 适配器的环境变量声明；默认值与说明只在这里声明一次。"""

from tapehub_adapter_common.config import FloatSetting, IntSetting

MAX_INFLIGHT = IntSetting(
    "TAPEHUB_BAOSTOCK_MAX_INFLIGHT", 4, "有界并发上限；实际会话操作仍由全局锁串行化"
)
SOCKET_TIMEOUT_SECONDS = FloatSetting(
    "TAPEHUB_BAOSTOCK_SOCKET_TIMEOUT_SECONDS", 20.0, "会话 socket 单次读写超时秒数"
)
CALL_TIMEOUT_SECONDS = FloatSetting(
    "TAPEHUB_BAOSTOCK_CALL_TIMEOUT_SECONDS",
    30.0,
    "单次请求的总时限秒数（含登录与翻页），必须大于 socket 超时；调大 TapeHub 上游超时时同步调大",
)
IDLE_RELOGIN_SECONDS = FloatSetting(
    "TAPEHUB_BAOSTOCK_IDLE_RELOGIN_SECONDS",
    180.0,
    "会话空闲达到该秒数后，下一次请求先关闭旧连接再重新登录；0 表示关闭",
    minimum=0.0,
)

SETTINGS = (MAX_INFLIGHT, SOCKET_TIMEOUT_SECONDS, CALL_TIMEOUT_SECONDS, IDLE_RELOGIN_SECONDS)
