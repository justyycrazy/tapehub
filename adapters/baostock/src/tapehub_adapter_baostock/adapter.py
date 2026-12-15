"""Baostock 全局会话与历史 K 线调用。"""

import asyncio
import logging
import socket
import threading
import time
from collections.abc import Callable
from typing import Protocol, TypeVar, cast, final, override

from tapehub_adapter_baostock.environment import (
    CALL_TIMEOUT_SECONDS,
    IDLE_RELOGIN_SECONDS,
    MAX_INFLIGHT,
    SOCKET_TIMEOUT_SECONDS,
)
from tapehub_adapter_baostock.request_mapper import build_request
from tapehub_adapter_baostock.response_mapper import to_standard_bars
from tapehub_adapter_common.base import BaseAdapter
from tapehub_adapter_common.config import declared_default
from tapehub_adapter_common.errors import (
    AdapterError,
    InvalidRequestError,
    ProviderNotImplementedError,
    UpstreamError,
    UpstreamTimeoutError,
)
from tapehub_adapter_common.models import BarQuery, BarsResult
from tapehub_adapter_common.reasons import Reason

logger = logging.getLogger(__name__)
_UPSTREAM_ROW_LIMIT = 5000
_NO_LOGIN_ERROR_CODE = "10001001"
_NETWORK_ERROR_CODE_PREFIX = "10002"
# SDK 的每页行数（baostock.common.contants.BAOSTOCK_PER_PAGE_COUNT），SDK 不可导入时的退路。
_SDK_PAGE_SIZE = 2000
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


class _ErrorResult(Protocol):
    error_code: object


class _Result(_ErrorResult, Protocol):
    data: list[object]
    fields: list[str]
    cur_row_num: int

    def next(self) -> bool: ...
    def get_row_data(self) -> list[object]: ...


class _Socket(Protocol):
    def shutdown(self, how: int) -> None: ...
    def close(self) -> None: ...
    def settimeout(self, value: float | None) -> None: ...


class _Sdk(Protocol):
    def login(self) -> _ErrorResult: ...
    def query_history_k_data_plus(self, **kwargs: str) -> _Result: ...


_T = TypeVar("_T")


def _import_sdk() -> _Sdk:
    try:
        import baostock as bs
    except ImportError as exc:
        raise ProviderNotImplementedError(
            "Provider SDK 'baostock' is not installed.",
            details={"provider": "baostock", "sdk": "baostock"},
        ) from exc
    module: object = bs
    # SDK 模块在运行时提供该结构，静态包声明无法证明。
    return cast(_Sdk, module)  # pyright: ignore[reportInvalidCast]


def _error_code(result: _ErrorResult) -> str:
    return str(result.error_code or "")


def _upstream_error(message: str, result: _ErrorResult) -> AdapterError:
    code = _error_code(result)
    logger.warning("baostock upstream error: error_code=%s", code)
    # SDK 的 error_msg 是上游报文原文，会经网关直达公共响应，不放入 details。
    details: dict[str, object] = {"provider": "baostock", "upstream_error_code": code}
    if reason := _REQUEST_ERROR_REASONS.get(code):
        details["reason"] = reason
        return InvalidRequestError(message, details=details)
    if reason := _ACCOUNT_ERROR_REASONS.get(code):
        details["reason"] = reason
    return UpstreamError(message, details=details)


class _Stalled(Exception):
    """上游未在时限内应答：socket 超时、被看门狗关闭或 SDK 返回网络类错误码。"""


@final
class _Session:
    """进程内唯一的上游会话：登录态、空闲重登、socket 超时与一次请求的总时限。

    socket 超时、看门狗与空闲重登所对应的上游 socket 行为见 adapters/docs/providers/baostock.md。
    """

    def __init__(
        self,
        *,
        socket_timeout: float | None = None,
        call_timeout: float | None = None,
        idle_relogin: float | None = None,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        socket_timeout = declared_default(socket_timeout, SOCKET_TIMEOUT_SECONDS)
        call_timeout = declared_default(call_timeout, CALL_TIMEOUT_SECONDS)
        idle_relogin = declared_default(idle_relogin, IDLE_RELOGIN_SECONDS)
        if not socket_timeout < call_timeout:
            raise ValueError("socket_timeout must be less than call_timeout")
        if idle_relogin < 0:
            raise ValueError("idle_relogin must not be negative")
        self.socket_timeout = socket_timeout
        self.call_timeout = call_timeout
        self.idle_relogin = idle_relogin
        self._clock = clock
        self.logged_in = False
        self.owner: _Sdk | None = None
        self._last_active: float | None = None
        # lock 在整个请求期间被工作线程持有；_state_lock 只保护看门狗要读的登记信息。
        self.lock = threading.Lock()
        self._state_lock = threading.Lock()
        self._deadline: float | None = None
        self._expired_logged = False
        self._upstream_touched = False

    @staticmethod
    def _socket() -> _Socket | None:
        """SDK 当前会话 socket；SDK 未安装或尚无会话时为 None。"""
        try:
            from baostock.common import context
        except ImportError:
            return None
        return cast(_Socket | None, getattr(context, "default_socket", None))

    @staticmethod
    def _close(sock: _Socket | None) -> None:
        """先 shutdown 再 close（原因见 adapters/docs/providers/baostock.md）。

        尚未连上时 shutdown 报 ENOTCONN，属预期，随后的 close 同样生效。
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

    def close_current_socket(self) -> None:
        """由看门狗关闭当前登记的 SDK socket。"""
        self._close(self._socket())

    @staticmethod
    def _call(func: Callable[..., _T], *args: object, **kwargs: object) -> _T:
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
        self._last_active = None

    def abandon(self) -> None:
        """请求中途连接或登录态失效：关闭 socket 并作废会话，下一次请求重新登录。"""
        self._close(self._socket())
        self.invalidate()

    def _idle_for(self) -> float:
        return 0.0 if self._last_active is None else max(0.0, self._clock() - self._last_active)

    def ensure_login(self, bs: _Sdk) -> None:
        if self.logged_in and self.owner is bs:
            idle = self._idle_for()
            if not self.idle_relogin or idle < self.idle_relogin:
                return
            # 连接空闲过久，上游可能已不再应答它：先关闭再重登录，避免两条连接并存。
            logger.info("baostock session idle for %.0fs; relogging in", idle)
            self.force_relogin(bs)
            return
        self._mark_upstream()
        result = self._call(bs.login)
        if _error_code(result) != "0":
            self.logged_in = False
            self.owner = None
            self._last_active = None
            # 登录失败时 SDK 仍可能留下已创建的 socket，关闭以免泄漏。
            self._close(self._socket())
            if _recoverable(_error_code(result)):
                # 登录没能在时限内得到应答：按超时处理，而不是账号类错误。
                raise _Stalled(f"login error_code={_error_code(result)}")
            raise _upstream_error("baostock login failed.", result)
        self.logged_in = True
        self.owner = bs
        self._last_active = self._clock()
        sock = self._socket()
        if sock is not None:
            sock.settimeout(self.socket_timeout)

    def force_relogin(self, bs: _Sdk) -> None:
        self.logged_in = False
        self.owner = None
        self._last_active = None
        self._close(self._socket())
        self.ensure_login(bs)

    def begin(self) -> None:
        """进入一次请求的持锁区间，登记总时限；看门狗线程是进程级单例。"""
        with self._state_lock:
            self._deadline = time.monotonic() + self.call_timeout
            self._expired_logged = False
            self._upstream_touched = False

    def _mark_upstream(self) -> None:
        with self._state_lock:
            self._upstream_touched = True

    def end(self) -> None:
        """注销总时限；只有实际调用过上游且会话仍有效时才刷新空闲计时。"""
        with self._state_lock:
            self._deadline = None
            touched = self._upstream_touched
        if self.logged_in and touched:
            self._last_active = self._clock()

    def run(self, func: Callable[..., _T], *args: object, **kwargs: object) -> _T:
        """执行一次 SDK 调用；SDK 未吞掉的 socket 异常转成 _Stalled。"""
        self._mark_upstream()
        return self._call(func, *args, **kwargs)


_WATCHDOG_LOCK = threading.Lock()
_watchdog_started = False


def _watchdog() -> None:
    """进程内唯一的看门狗：请求超过总时限后关闭 SDK 当前的会话 socket。

    关闭目标以 SDK 的全局状态为准而不是事先登记的引用：登录过程中卡住时新 socket 已在
    context 里，但登记要等 login() 返回才更新。登记也不在这里清除：线程在到期后可能换到
    新 socket 重试，只要它还没走出请求，每一轮循环都会把当前 socket 再关一次；登记由持锁
    线程在 end() 里清除。
    """
    while True:
        session = _SESSION
        if not session.expired():
            time.sleep(0.05)
            continue
        session.note_expired()
        session.close_current_socket()
        # 会话 socket 已被关闭，这个会话不能再被后续请求复用。
        session.invalidate()


def _ensure_watchdog() -> None:
    global _watchdog_started
    with _WATCHDOG_LOCK:
        if not _watchdog_started:
            _watchdog_started = True
            threading.Thread(target=_watchdog, name="baostock-watchdog", daemon=True).start()


def _recoverable(code: str) -> bool:
    return code == _NO_LOGIN_ERROR_CODE or code.startswith(_NETWORK_ERROR_CODE_PREFIX)


def _page_size() -> int:
    """SDK 的每页行数：只有恰好满页时 SDK 才会向服务器取下一页。"""
    try:
        from baostock.common import contants
    except ImportError:
        return _SDK_PAGE_SIZE
    return cast(int, getattr(contants, "BAOSTOCK_PER_PAGE_COUNT", _SDK_PAGE_SIZE))


def _page_fetch_failed(result: _Result, page: list[object]) -> bool:
    """SDK 的 next() 取下一页失败时只返回 False 且不更新当前页，按“仍握着已读完的满页”识别。

    正常结束不会呈现这个状态：最后一页不足一页时不取下一页；下一页应答成功但没有数据时，
    data 已被换成新的空列表。
    """
    if result.data is not page:
        return False
    return len(page) == _page_size() and result.cur_row_num >= len(page)


def _configure_timeouts(socket_timeout: float, call_timeout: float, idle_relogin: float) -> None:
    """按 adapter 构造参数更新会话时限与空闲重登阈值。

    超时值变了，既有会话不再可信，下次请求重新登录。
    """
    if not socket_timeout < call_timeout:
        raise ValueError("socket_timeout must be less than call_timeout")
    if idle_relogin < 0:
        raise ValueError("idle_relogin must not be negative")
    _SESSION.socket_timeout = socket_timeout
    _SESSION.call_timeout = call_timeout
    _SESSION.idle_relogin = idle_relogin
    _SESSION.logged_in = False
    _SESSION.owner = None


# 进程内唯一的上游会话：SDK 的会话 socket 是模块级全局量，不能按 adapter 实例隔离。
_SESSION = _Session()
# 会话锁的模块级别名：请求全程持有；替换会话对象时随之替换。
_SESSION_LOCK = _SESSION.lock


def _raise_if_cancelled(cancel_event: threading.Event | None) -> None:
    if cancel_event is not None and cancel_event.is_set():
        raise asyncio.CancelledError


def _stalled_error(exc: _Stalled) -> UpstreamTimeoutError:
    logger.warning("baostock upstream did not answer in time: %s", exc)
    return UpstreamTimeoutError(
        "baostock upstream did not answer in time.",
        details={"provider": "baostock", "reason": Reason.UPSTREAM_TIMEOUT},
    )


def _raise_page_fetch_error(result: _ErrorResult) -> None:
    """取下一页失败：显式的上游错误按错误码分类，其余按未在时限内应答处理并作废会话。"""
    code = _error_code(result)
    if code and code != "0" and not _recoverable(code):
        raise _upstream_error("baostock query failed.", result)
    _SESSION.abandon()
    raise _Stalled(f"page fetch failed error_code={code}")


@final
class BaostockAdapter(BaseAdapter):
    def __init__(
        self,
        *,
        max_inflight: int | None = None,
        socket_timeout: float | None = None,
        call_timeout: float | None = None,
        idle_relogin: float | None = None,
    ) -> None:
        super().__init__("baostock", max_inflight=declared_default(max_inflight, MAX_INFLIGHT))
        _configure_timeouts(
            declared_default(socket_timeout, SOCKET_TIMEOUT_SECONDS),
            declared_default(call_timeout, CALL_TIMEOUT_SECONDS),
            declared_default(idle_relogin, IDLE_RELOGIN_SECONDS),
        )

    @override
    async def fetch_bars(
        self, query: BarQuery, cancel_event: threading.Event | None = None
    ) -> BarsResult:
        return await self.call_in_thread(self._fetch_sync, query, cancel_event)

    def _fetch_sync(
        self, query: BarQuery, cancel_event: threading.Event | None = None
    ) -> BarsResult:
        _raise_if_cancelled(cancel_event)
        kwargs = build_request(query.operation, query)
        bs = _import_sdk()
        with _SESSION_LOCK:
            # 等锁期间可能被取消。这次检查必须在 begin() 之前：没到达上游的请求不刷新空闲计时。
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
        self, bs: _Sdk, kwargs: dict[str, str], cancel_event: threading.Event | None = None
    ) -> _Result:
        _raise_if_cancelled(cancel_event)
        try:
            result = _SESSION.run(bs.query_history_k_data_plus, **kwargs)
        except _Stalled:
            result = None
        if result is not None and _error_code(result) == "0":
            return result
        if result is not None and not _recoverable(_error_code(result)):
            raise _upstream_error("baostock query failed.", result)
        # 会话恢复与总时限规则见 gateway/docs/providers/baostock.md。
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

    def _collect_rows(
        self, result: _Result, cancel_event: threading.Event | None = None
    ) -> list[dict[str, object]]:
        fields = list(result.fields)
        rows: list[dict[str, object]] = []
        # SDK 翻页失败识别见 adapters/docs/providers/baostock.md。
        while True:
            page = cast(object, getattr(result, "data", None))
            if not _SESSION.run(result.next):
                if isinstance(page, list) and _page_fetch_failed(result, cast(list[object], page)):
                    _raise_page_fetch_error(result)
                break
            _raise_if_cancelled(cancel_event)
            values = result.get_row_data()
            if len(fields) != len(values):
                raise UpstreamError(
                    "baostock response row does not match its fields.",
                    details={"provider": "baostock", "field": "fields"},
                )
            rows.append(dict(zip(fields, values, strict=True)))
        return rows
