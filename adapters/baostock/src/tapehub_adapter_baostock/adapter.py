"""Baostock 全局会话与历史 K 线调用。"""

import logging
import socket
import threading
import time
from typing import Any

from tapehub_adapter_baostock.request_mapper import build_request
from tapehub_adapter_baostock.response_mapper import to_standard_bars
from tapehub_adapter_common.base import BaseAdapter
from tapehub_adapter_common.errors import (
    AdapterError,
    InvalidRequestError,
    ProviderNotImplementedError,
    UpstreamError,
    UpstreamTimeoutError,
    truncate_message,
)
from tapehub_adapter_common.models import BarQuery, BarsResult
from tapehub_adapter_common.reasons import Reason

logger = logging.getLogger(__name__)
_UPSTREAM_ROW_LIMIT = 5000
_NO_LOGIN_ERROR_CODE = "10001001"
_NETWORK_ERROR_CODE_PREFIX = "10002"
_REQUEST_ERROR_REASONS = {
    "10004005": Reason.MISSING_PARAMETER,
    "10004006": Reason.INVALID_PARAMETER,
    "10004007": Reason.INVALID_START_DATE,
    "10004008": Reason.INVALID_END_DATE,
    "10004009": Reason.INVALID_DATE_RANGE,
    "10004010": Reason.INVALID_DATE,
    "10004011": Reason.INVALID_INSTRUMENT,
    "10004012": Reason.INVALID_INDICATOR,
    "10004013": Reason.UNSUPPORTED_DATE_RANGE,
    "10004014": Reason.UNSUPPORTED_MIXED_INSTRUMENTS,
    "10004015": Reason.UNSUPPORTED_INSTRUMENT_TYPE,
    "10004018": Reason.DUPLICATE_INDICATOR,
}
_ACCOUNT_ERROR_REASONS = {
    "10001002": Reason.AUTHENTICATION_FAILED,
    "10001005": Reason.LOGIN_COUNT_LIMIT,
    "10001006": Reason.PERMISSION_DENIED,
    "10001011": Reason.BLACKLISTED,
}


def _import_sdk() -> Any:
    try:
        import baostock as bs
    except ImportError as exc:
        raise ProviderNotImplementedError(
            "Provider SDK 'baostock' is not installed.",
            details={"provider": "baostock", "sdk": "baostock"},
        ) from exc
    return bs


def _error_code(result: Any) -> str:
    return str(getattr(result, "error_code", "") or "")


def _error_msg(result: Any) -> str:
    return str(getattr(result, "error_msg", "") or "")


def _upstream_error(message: str, result: Any) -> AdapterError:
    code = _error_code(result)
    logger.warning("baostock upstream error: error_code=%s", code)
    details = {
        "provider": "baostock",
        "upstream_error_code": code,
        "upstream_error_msg": truncate_message(_error_msg(result)),
    }
    if reason := _REQUEST_ERROR_REASONS.get(code):
        details["reason"] = reason
        return InvalidRequestError(message, details=details)
    if reason := _ACCOUNT_ERROR_REASONS.get(code):
        details["reason"] = reason
    return UpstreamError(message, details=details)


class _Stalled(Exception):
    """上游未在时限内应答：socket 超时、被看门狗关闭或 SDK 返回网络类错误码。"""


class _Session:
    """进程内唯一的上游会话：登录态、socket 超时与一次请求的总时限。

    SDK 的会话 socket 没有任何超时：连接被黑洞时 recv 永久阻塞，对端关闭时 recv 立即
    返回空字节而空转。这里给 socket 设读写超时覆盖前者，用看门狗在总时限到期时关闭
    socket 覆盖后者。SDK 的 send_msg 会吞掉这两者引发的 socket 异常并返回 None，上层
    转成错误码 10002007，由调用方按“未在时限内应答”处理。
    """

    def __init__(self, *, socket_timeout: float, call_timeout: float) -> None:
        if not socket_timeout < call_timeout:
            raise ValueError("socket_timeout must be less than call_timeout")
        self.socket_timeout = socket_timeout
        self.call_timeout = call_timeout
        self.logged_in = False
        self.owner: Any = None
        # lock 在整个请求期间被工作线程持有；_state_lock 只保护看门狗要读的登记信息。
        self.lock = threading.Lock()
        self._state_lock = threading.Lock()
        self._deadline: float | None = None
        self._expired_logged = False

    @staticmethod
    def _socket() -> Any:
        """SDK 当前会话 socket；SDK 未安装或尚无会话时为 None。"""
        try:
            from baostock.common import context
        except ImportError:
            return None
        return getattr(context, "default_socket", None)

    @staticmethod
    def _close(sock: Any) -> None:
        """先 shutdown 再 close。

        另一线程正阻塞在 recv 上时，仅 close 不会唤醒它：fd 释放了，内核里那次读等待仍在。
        shutdown(SHUT_RDWR) 才会打断阻塞中的 connect/recv，让它返回；尚未连上时 shutdown
        报 ENOTCONN，属预期，随后的 close 同样生效。
        """
        if sock is None:
            return
        try:
            sock.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        try:
            sock.close()
        except OSError:
            pass

    @staticmethod
    def _call(func: Any, *args: Any, **kwargs: Any) -> Any:
        """执行一次 SDK 调用；socket 异常（SDK 未吞掉时）按未应答处理。"""
        try:
            return func(*args, **kwargs)
        except (TimeoutError, OSError) as exc:
            raise _Stalled(f"socket {type(exc).__name__}") from exc

    def expired(self) -> bool:
        """当前登记的请求是否已超过总时限。"""
        with self._state_lock:
            deadline = self._deadline
        return deadline is not None and deadline <= time.monotonic()

    def note_expired(self) -> None:
        """看门狗第一次处理这次到期时记一条告警；之后的重复关闭不再刷日志。"""
        with self._state_lock:
            first = not self._expired_logged
            self._expired_logged = True
        if first:
            logger.warning(
                "baostock request exceeded %.0fs; closing the session socket", self.call_timeout
            )

    def invalidate(self) -> None:
        """会话 socket 已不可用；持锁线程只在自己的登记区间内读写登录态。"""
        self.logged_in = False
        self.owner = None

    def ensure_login(self, bs: Any) -> None:
        if self.logged_in and self.owner is bs:
            return
        result = self._call(bs.login)
        if _error_code(result) != "0":
            self.logged_in = False
            self.owner = None
            # 登录失败时 SDK 仍可能留下已创建的 socket，关闭以免泄漏。
            self._close(self._socket())
            if _recoverable(_error_code(result)):
                # 真实 SDK 把 socket 超时与连接中断都吞成 10002007，不会抛异常：
                # 登录没能在时限内得到应答，按超时处理而不是账号类错误。
                raise _Stalled(f"login error_code={_error_code(result)}")
            raise _upstream_error("baostock login failed.", result)
        self.logged_in = True
        self.owner = bs
        sock = self._socket()
        if sock is not None:
            sock.settimeout(self.socket_timeout)

    def force_relogin(self, bs: Any) -> None:
        self.logged_in = False
        self.owner = None
        self._close(self._socket())
        self.ensure_login(bs)

    def begin(self) -> None:
        """进入一次请求的持锁区间，登记总时限；看门狗线程是进程级单例。"""
        with self._state_lock:
            self._deadline = time.monotonic() + self.call_timeout
            self._expired_logged = False

    def end(self) -> None:
        """持锁线程走出请求：注销登记，看门狗不再关闭任何 socket。"""
        with self._state_lock:
            self._deadline = None

    def run(self, func: Any, *args: Any, **kwargs: Any) -> Any:
        """执行一次 SDK 调用；SDK 未吞掉的 socket 异常转成 _Stalled。"""
        return self._call(func, *args, **kwargs)


_WATCHDOG_LOCK = threading.Lock()
_WATCHDOG_STARTED = False


def _watchdog() -> None:
    """进程内唯一的看门狗：请求超过总时限后关闭 SDK 当前的会话 socket。

    关闭目标以 SDK 的全局状态为准而不是事先登记的引用：登录过程中卡住时新 socket 已在
    context 里，但登记要等 login() 返回才更新。持锁线程此刻仍在 SDK 里，_close 先
    shutdown 再 close 才能打断其中的 connect/recv。

    登记不会在这里清除：线程在到期后可能换到新 socket 重试，只要它还没走出请求，
    每一轮循环都会把当前 socket 再关一次。登记由持锁线程在 end() 里清除。
    """
    while True:
        session = _SESSION
        if not session.expired():
            time.sleep(0.05)
            continue
        session.note_expired()
        session._close(session._socket())
        # 会话 socket 已被关闭，这个会话不能再被后续请求复用。
        session.invalidate()


def _ensure_watchdog() -> None:
    global _WATCHDOG_STARTED
    with _WATCHDOG_LOCK:
        if not _WATCHDOG_STARTED:
            _WATCHDOG_STARTED = True
            threading.Thread(target=_watchdog, name="baostock-watchdog", daemon=True).start()


def _recoverable(code: str) -> bool:
    return code == _NO_LOGIN_ERROR_CODE or code.startswith(_NETWORK_ERROR_CODE_PREFIX)


def _configure_timeouts(socket_timeout: float, call_timeout: float) -> None:
    """按 adapter 构造参数更新会话时限；超时值变了，既有会话不再可信，下次请求重新登录。"""
    if not socket_timeout < call_timeout:
        raise ValueError("socket_timeout must be less than call_timeout")
    _SESSION.socket_timeout = socket_timeout
    _SESSION.call_timeout = call_timeout
    _SESSION.logged_in = False
    _SESSION.owner = None


# 进程内唯一的上游会话：SDK 的会话 socket 是模块级全局量，不能按 adapter 实例隔离。
_SESSION = _Session(socket_timeout=90.0, call_timeout=100.0)
# 兼容既有测试与外部引用：会话锁一直是模块级名字。
_SESSION_LOCK = _SESSION.lock


def _raise_if_cancelled(cancel_event: Any) -> None:
    if cancel_event is not None and cancel_event.is_set():
        raise UpstreamError("baostock request was cancelled before upstream execution.")


def _stalled_error(exc: _Stalled) -> UpstreamTimeoutError:
    logger.warning("baostock upstream did not answer in time: %s", exc)
    return UpstreamTimeoutError(
        "baostock upstream did not answer in time.",
        details={"provider": "baostock", "reason": "upstream_timeout"},
    )


class BaostockAdapter(BaseAdapter):
    def __init__(
        self,
        *,
        max_inflight: int = 4,
        socket_timeout: float = 90.0,
        call_timeout: float = 100.0,
    ) -> None:
        super().__init__("baostock", max_inflight=max_inflight)
        _configure_timeouts(socket_timeout, call_timeout)

    async def fetch_bars(self, query: BarQuery, cancel_event: Any = None) -> BarsResult:
        return await self.call_in_thread(self._fetch_sync, query, cancel_event)

    def _fetch_sync(self, query: BarQuery, cancel_event: Any = None) -> BarsResult:
        _raise_if_cancelled(cancel_event)
        kwargs = build_request(query.operation, query)
        bs = _import_sdk()
        with _SESSION_LOCK:
            _raise_if_cancelled(cancel_event)
            _ensure_watchdog()
            _SESSION.begin()
            # _Stalled 的转换覆盖整个持锁区间：登录、查询与翻页都可能在 SDK 里卡住。
            try:
                _raise_if_cancelled(cancel_event)
                _SESSION.ensure_login(bs)
                _raise_if_cancelled(cancel_event)
                result = self._query_with_recovery(bs, kwargs, cancel_event)
                rows = self._collect_rows(result, cancel_event)
            except _Stalled as exc:
                raise _stalled_error(exc) from exc
            finally:
                _SESSION.end()

        bars = to_standard_bars(query.asset_type, query.interval, rows)
        window = [bar for bar in bars if query.contains_bar(bar.timestamp)]
        return BarsResult(bars=window, partial=len(rows) >= _UPSTREAM_ROW_LIMIT)

    def _query_with_recovery(
        self, bs: Any, kwargs: dict[str, str], cancel_event: Any = None
    ) -> Any:
        _raise_if_cancelled(cancel_event)
        try:
            result = _SESSION.run(bs.query_history_k_data_plus, **kwargs)
        except _Stalled:
            result = None
        if result is not None and _error_code(result) == "0":
            return result
        if result is not None and not _recoverable(_error_code(result)):
            raise _upstream_error("baostock query failed.", result)
        # socket 超时或网络类错误码：作废会话，重登录后重试一次。
        # 总时限已到期时不再重试——看门狗刚关闭了会话，重登录只会再卡一次。
        _raise_if_cancelled(cancel_event)
        if _SESSION.expired():
            raise _Stalled("call timeout exceeded before retry")
        _SESSION.force_relogin(bs)
        _raise_if_cancelled(cancel_event)
        result = _SESSION.run(bs.query_history_k_data_plus, **kwargs)
        if _error_code(result) == "0":
            return result
        if _recoverable(_error_code(result)):
            # 重登录后仍是网络类错误：上游没能在时限内应答。
            raise _Stalled(f"retry after relogin error_code={_error_code(result)}")
        raise _upstream_error("baostock query failed.", result)

    def _collect_rows(self, result: Any, cancel_event: Any = None) -> list[dict[str, Any]]:
        fields = list(getattr(result, "fields", None) or [])
        rows: list[dict[str, Any]] = []
        # next() 在数据满页时会向服务器请求下一页，同样受 socket 超时与看门狗保护。
        while _SESSION.run(result.next):
            _raise_if_cancelled(cancel_event)
            values = result.get_row_data()
            if len(fields) != len(values):
                raise UpstreamError(
                    "baostock response row does not match its fields.",
                    details={"provider": "baostock", "field": "fields"},
                )
            rows.append(dict(zip(fields, values, strict=True)))
        return rows
