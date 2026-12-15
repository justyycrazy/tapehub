"""TqSdk 单线程共享 Runtime：历史取数、订阅快照与代际回收。"""

from __future__ import annotations

import asyncio
import concurrent.futures
import logging
import math
import queue
import re
import threading
import time
from collections.abc import Callable, Coroutine
from datetime import datetime, timedelta
from enum import StrEnum
from typing import Literal, Protocol, Unpack, cast, final

from tapehub_adapter_common.config import declared_default
from tapehub_adapter_common.errors import (
    AdapterError,
    ConcurrencyLimitError,
    InvalidRequestError,
    UpstreamError,
    UpstreamTimeoutError,
)
from tapehub_adapter_common.models import CN_TIMEZONE
from tapehub_adapter_common.reasons import Reason
from tapehub_adapter_tqsdk.environment import (
    CONSTRUCT_TIMEOUT,
    FETCH_TIMEOUT,
    KLINE_SERIES_LIMIT,
    MAX_INFLIGHT_FETCH,
    SUBSCRIPTION_LIMIT,
    SUBSCRIPTION_LINGER_SECONDS,
)
from tapehub_adapter_tqsdk.request_mapper import KlineKwargs

_WATCHDOG_STREAK_LIMIT = 3
_REBUILD_BACKOFF_SECONDS = 2.0
_CONSTRUCT_BACKOFF_CAP_SECONDS = 60.0
_CONSTRUCT_ATTEMPT_LIMIT = 3
_SUBSCRIBE_ATTEMPT_LIMIT = 3
_KLINE_RECYCLE_MIN_INTERVAL_SECONDS = 60.0
_NON_EXISTENT_INSTRUMENT_RE = re.compile(r"contains non-existent instrument:\s*([A-Za-z0-9_@.\-]+)")
_MARKET_PERMISSION_RE = re.compile(r"您的账户不支持查看\s*([A-Za-z0-9_@.*-]+?)\s*的行情数据")
_NONEXISTENT_CACHE_TTL_SECONDS = 24 * 60 * 60
_NONEXISTENT_CACHE_LIMIT = 1024
_NONEXISTENT_BACKOFF_INITIAL_SECONDS = 2.0
_NONEXISTENT_BACKOFF_CAP_SECONDS = 16.0
_NONEXISTENT_STABLE_RESET_SECONDS = 60.0
_RETRY_AFTER_BUILD_MARGIN_SECONDS = 1.0
_PERMISSION_LOG_INTERVAL_SECONDS = 60.0
_DAILY_RECYCLE_HOUR = 4
_DAILY_RECYCLE_REASON = f"cross-trading-day recycle (CN {_DAILY_RECYCLE_HOUR:02d}:00)"
SUBSCRIPTION_FAILED = "subscription_failed"
logger = logging.getLogger("tapehub_adapter_tqsdk.runtime")


def _scrub(text: str, values: tuple[str, ...]) -> str:
    for value in values:
        if value:
            text = text.replace(value, "***")
    return text


def _is_permission_error(exc: Exception) -> bool:
    return isinstance(exc, PermissionError) or _MARKET_PERMISSION_RE.search(str(exc)) is not None


def _permission_error(symbol: str) -> UpstreamError:
    return UpstreamError(
        "tqsdk market data permission denied.",
        details={
            "provider": "tqsdk",
            "symbol": symbol,
            "reason": Reason.PERMISSION_DENIED,
        },
    )


is_permission_error = _is_permission_error
permission_error = _permission_error


def _permission_scope_matches(scope: str, requested: object) -> bool:
    symbols = cast(list[object], requested) if isinstance(requested, list) else [requested]
    for symbol in symbols:
        if not isinstance(symbol, str):
            continue
        if symbol == scope or scope.endswith(".*") and symbol.startswith(scope[:-1]):
            return True
    return False


@final
class _GenerationReset(Exception):
    def __init__(self, reason: str) -> None:
        super().__init__(reason)
        self.reason = reason


class RuntimeStatus(StrEnum):
    IDLE = "idle"
    STARTING = "starting"
    READY = "ready"
    RECYCLING = "recycling"
    FATAL = "fatal"
    CLOSED = "closed"


StreamListener = Callable[[str, str, dict[str, object] | None], None]


class _RecordsFrame(Protocol):
    def to_dict(self, orient: Literal["records"]) -> list[dict[str, object]]: ...


class _Auth(Protocol):
    _has_md_grants: Callable[[str | list[str]], object] | None


class _TqSdkApi(Protocol):
    _pending_peek: bool
    _requests: object
    _auth: _Auth | None
    _ensure_symbol_async: Callable[[str | list[str]], Coroutine[object, object, None]] | None

    def wait_update(self, *, deadline: float) -> bool: ...
    def create_task(self, coro: Coroutine[object, object, None], /) -> asyncio.Task[None]: ...
    async def get_quote(self, symbol: str) -> dict[str, object]: ...
    def is_changing(self, quote: dict[str, object]) -> bool: ...
    def get_kline_serial(
        self, **kwargs: Unpack[KlineKwargs]
    ) -> Coroutine[object, object, _RecordsFrame]: ...
    def close(self) -> None: ...


class _StopSignal:
    pass


@final
class _Subscribe:
    def __init__(self, symbol: str) -> None:
        self.symbol = symbol


@final
class TqSdkRuntime:
    def __init__(
        self,
        *,
        auth_user: str,
        auth_password: str,
        max_inflight: int | None = None,
        construct_timeout: float | None = None,
        fetch_timeout: float | None = None,
        subscription_limit: int | None = None,
        kline_series_limit: int | None = None,
        subscription_linger: float | None = None,
    ) -> None:
        self._auth_user = auth_user
        self._auth_password = auth_password
        self._scrub_values = (auth_user, auth_password)
        self._max_inflight = declared_default(max_inflight, MAX_INFLIGHT_FETCH)
        fetch_timeout = declared_default(fetch_timeout, FETCH_TIMEOUT)
        if fetch_timeout <= 0:
            raise ValueError("fetch_timeout must be positive")
        self._construct_timeout = declared_default(construct_timeout, CONSTRUCT_TIMEOUT)
        self._fetch_timeout = fetch_timeout
        self._subscription_limit = declared_default(subscription_limit, SUBSCRIPTION_LIMIT)
        self._kline_series_limit = declared_default(kline_series_limit, KLINE_SERIES_LIMIT)
        self._subscription_linger = declared_default(
            subscription_linger, SUBSCRIPTION_LINGER_SECONDS
        )
        self._jobs: queue.Queue[
            tuple[KlineKwargs, concurrent.futures.Future[list[dict[str, object]]]]
            | _StopSignal
            | _Subscribe
        ] = queue.Queue()
        self._thread: threading.Thread | None = None
        self._lock = threading.Lock()
        self._ready = threading.Event()
        self._stop_requested = False
        self._status = RuntimeStatus.IDLE
        self._non_ready_since: float | None = None
        self._finalized = False
        self._last_error: Exception | None = None
        self._inflight = 0
        self._pending: set[concurrent.futures.Future[list[dict[str, object]]]] = set()
        self._generation = 0
        self._attempt: int = 0
        self._peek_attr_missing_logged = False
        self._sub_refs: dict[str, int] = {}
        self._live_quotes: dict[str, dict[str, object]] = {}
        self._dormant_quotes: dict[str, dict[str, object]] = {}
        self._pending_quotes: set[str] = set()
        self._started_quotes: set[str] = set()
        self._linger_deadlines: dict[str, float] = {}
        self._snapshots: dict[str, dict[str, object]] = {}
        self._stream_listeners: dict[str, set[StreamListener]] = {}
        # 软断连后缓存尚未被自身有效快照重新确认的订阅（含休眠），确认前不回放缓存
        self._recovering_streams: set[str] = set()
        self._kline_series_keys: set[tuple[object, ...]] = set()
        self._recycle_pending = False
        self._last_recycle_at = time.monotonic()
        self._fetch_symbols: dict[concurrent.futures.Future[list[dict[str, object]]], object] = {}
        self._nonexistent_symbols: dict[str, float] = {}
        self._permission_errors: dict[str, AdapterError] = {}
        self._permission_log_not_before = 0.0
        self._permission_log_suppressed = 0
        self._nonexistent_reset_streak: int = 0
        self._generation_active = False
        self._generation_ready_at: float | None = None
        self._retry_not_before = 0.0
        self._fast_fail_backoff = False

    @property
    def status(self) -> RuntimeStatus:
        with self._lock:
            return self._status

    @property
    def generation(self) -> int:
        with self._lock:
            return self._generation

    def _mark_generation_ready(self) -> int:
        with self._lock:
            now = time.monotonic()
            self._generation += 1
            self._generation_active = True
            self._generation_ready_at = now
            self._retry_not_before = 0.0
            self._fast_fail_backoff = False
            self._set_status_locked(RuntimeStatus.READY)
            self._last_error = None
            self._attempt = 0
            return self._generation

    def _begin_recycling(self, retry_after: float = 0.0, reason: str = "") -> None:
        with self._lock:
            self._generation_active = False
            self._fast_fail_backoff = reason.startswith("non-existent instrument query:")
            margin = _RETRY_AFTER_BUILD_MARGIN_SECONDS if self._fast_fail_backoff else 0.0
            self._retry_not_before = time.monotonic() + retry_after + margin
            self._set_status_locked(RuntimeStatus.RECYCLING)

    def _set_status_locked(self, status: RuntimeStatus) -> None:
        now = time.monotonic()
        if status is RuntimeStatus.FATAL and self._status is not RuntimeStatus.FATAL:
            reason = str(self._last_error) if self._last_error else "unknown"
            logger.error("tqsdk runtime became fatal: %s", _scrub(reason, self._scrub_values))
        if status is RuntimeStatus.READY:
            self._non_ready_since = None
        elif self._status is RuntimeStatus.READY or self._non_ready_since is None:
            self._non_ready_since = now
        self._status = status

    def replacement_due(self, grace_seconds: float) -> bool:
        with self._lock:
            if self._status in (RuntimeStatus.FATAL, RuntimeStatus.CLOSED):
                return True
            return (
                self._status is not RuntimeStatus.READY
                and self._non_ready_since is not None
                and time.monotonic() - self._non_ready_since > grace_seconds
            )

    def start(self) -> None:
        with self._lock:
            if self._thread is not None or self._stop_requested:
                return
            self._set_status_locked(RuntimeStatus.STARTING)
            self._thread = threading.Thread(
                target=self._thread_main, name="tqsdk-runtime", daemon=True
            )
            self._thread.start()
        if not self._ready.wait(self._construct_timeout):
            with self._lock:
                self._last_error = UpstreamError(
                    "tqsdk runtime construction timed out.",
                    details={"timeout_s": self._construct_timeout},
                )

    def _recycling_backoff_error_locked(self) -> ConcurrencyLimitError:
        reason = (
            Reason.RECYCLING_BACKOFF if self._fast_fail_backoff else Reason.GENERATION_REBUILDING
        )
        return ConcurrencyLimitError(
            "tqsdk runtime is rebuilding.",
            details={
                "provider": "tqsdk",
                "reason": reason,
                "retry_after": max(0.0, self._retry_not_before - time.monotonic()),
            },
        )

    def fetch(self, kwargs: KlineKwargs) -> concurrent.futures.Future[list[dict[str, object]]]:
        with self._lock:
            thread = self._thread
            if (
                self._status in (RuntimeStatus.READY, RuntimeStatus.RECYCLING)
                and thread is not None
                and not thread.is_alive()
            ):
                self._set_status_locked(RuntimeStatus.FATAL)
            if self._status in (RuntimeStatus.IDLE, RuntimeStatus.STARTING):
                raise UpstreamError("tqsdk runtime is not ready.")
            if self._status is RuntimeStatus.CLOSED:
                raise UpstreamError("tqsdk runtime is closed.")
            if self._status is RuntimeStatus.FATAL:
                raise UpstreamError(
                    "tqsdk runtime is in fatal state.", details={"reason": Reason.RUNTIME_FATAL}
                )
            if error := self._nonexistent_error_locked(kwargs.get("symbol")):
                raise error
            if not self._generation_active:
                raise self._recycling_backoff_error_locked()
            if self._recycle_pending:
                raise ConcurrencyLimitError(
                    "tqsdk runtime is draining before recycling.",
                    details={"provider": "tqsdk", "reason": Reason.RECYCLING_DRAIN},
                )
            if self._inflight >= self._max_inflight:
                raise ConcurrencyLimitError(
                    "tqsdk runtime inflight limit reached.",
                    details={"provider": "tqsdk", "limit": self._max_inflight},
                )
            self._inflight += 1
            cf: concurrent.futures.Future[list[dict[str, object]]] = concurrent.futures.Future()
            self._pending.add(cf)
            self._fetch_symbols[cf] = kwargs.get("symbol")
            self._jobs.put((kwargs, cf))
        return cf

    def _expire_nonexistent_locked(self, now: float) -> None:
        expired = [
            symbol
            for symbol, timestamp in self._nonexistent_symbols.items()
            if now - timestamp >= _NONEXISTENT_CACHE_TTL_SECONDS
        ]
        for symbol in expired:
            _ = self._nonexistent_symbols.pop(symbol, None)

    def _nonexistent_error_locked(self, symbol: object) -> InvalidRequestError | None:
        self._expire_nonexistent_locked(time.monotonic())
        candidates = cast(list[object], symbol) if isinstance(symbol, list) else [symbol]
        for candidate in candidates:
            if isinstance(candidate, str) and candidate in self._nonexistent_symbols:
                return InvalidRequestError(
                    "tqsdk instrument does not exist.",
                    details={
                        "provider": "tqsdk",
                        "param": "instrument",
                        "symbol": candidate,
                        "reason": Reason.INSTRUMENT_NOT_FOUND,
                    },
                )
        return None

    def _remember_nonexistent_locked(self, symbol: str) -> None:
        now = time.monotonic()
        self._expire_nonexistent_locked(now)
        if (
            symbol not in self._nonexistent_symbols
            and len(self._nonexistent_symbols) >= _NONEXISTENT_CACHE_LIMIT
        ):
            oldest = min(
                self._nonexistent_symbols, key=lambda item: self._nonexistent_symbols[item]
            )
            _ = self._nonexistent_symbols.pop(oldest, None)
        self._nonexistent_symbols[symbol] = now

    def subscription_error(self, symbol: str) -> AdapterError | None:
        with self._lock:
            if error := self._permission_errors.get(symbol):
                return error
            return self._nonexistent_error_locked(symbol)

    def _fail_nonexistent(self, symbol: str) -> None:
        error = InvalidRequestError(
            "tqsdk instrument does not exist.",
            details={
                "provider": "tqsdk",
                "param": "instrument",
                "symbol": symbol,
                "reason": Reason.INSTRUMENT_NOT_FOUND,
            },
        )
        with self._lock:
            for cf, requested in list(self._fetch_symbols.items()):
                if requested == symbol or (isinstance(requested, list) and symbol in requested):
                    if not cf.done():
                        cf.set_exception(error)

    async def fetch_async(self, kwargs: KlineKwargs) -> list[dict[str, object]]:
        deadline = time.monotonic() + self._fetch_timeout
        while True:
            try:
                return await asyncio.wrap_future(self.fetch(kwargs))
            except ConcurrencyLimitError as exc:
                if exc.details.get("reason") not in (
                    Reason.RECYCLING_DRAIN,
                    Reason.GENERATION_REBUILDING,
                ):
                    raise
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise UpstreamTimeoutError(
                        "tqsdk request timed out while waiting for runtime recycling.",
                        details={
                            "provider": "tqsdk",
                            "timeout_s": self._fetch_timeout,
                        },
                    ) from exc
                await asyncio.sleep(min(0.05, remaining))

    def subscribe(self, symbol: str) -> None:
        with self._lock:
            if self._status in (RuntimeStatus.IDLE, RuntimeStatus.STARTING):
                raise UpstreamError("tqsdk runtime is not ready.")
            if self._status in (RuntimeStatus.FATAL, RuntimeStatus.CLOSED):
                raise UpstreamError("tqsdk runtime is not available.")
            if error := self._nonexistent_error_locked(symbol):
                raise error
            if not self._generation_active:
                raise self._recycling_backoff_error_locked()
            _ = self._permission_errors.pop(symbol, None)
            refs = self._sub_refs.get(symbol, 0)
            self._sub_refs[symbol] = refs + 1
            if refs == 0:
                _ = self._linger_deadlines.pop(symbol, None)
                if symbol not in self._live_quotes:
                    self._queue_subscribe_locked(symbol)

    def _queue_subscribe_locked(self, symbol: str) -> None:
        if symbol in self._pending_quotes:
            return
        self._pending_quotes.add(symbol)
        self._jobs.put(_Subscribe(symbol))

    def unsubscribe(self, symbol: str) -> None:
        with self._lock:
            refs = self._sub_refs.get(symbol, 0)
            if refs > 1:
                self._sub_refs[symbol] = refs - 1
                return
            _ = self._sub_refs.pop(symbol, None)
            if symbol not in self._live_quotes and symbol not in self._pending_quotes:
                return
            if self._subscription_linger <= 0:
                self._dormant_subscription_locked(symbol)
            else:
                self._linger_deadlines[symbol] = time.monotonic() + self._subscription_linger

    def _drop_subscription_locked(self, symbol: str) -> int:
        refs = self._sub_refs.pop(symbol, 0)
        self._pending_quotes.discard(symbol)
        self._started_quotes.discard(symbol)
        self._recovering_streams.discard(symbol)
        _ = self._live_quotes.pop(symbol, None)
        _ = self._dormant_quotes.pop(symbol, None)
        _ = self._linger_deadlines.pop(symbol, None)
        _ = self._snapshots.pop(symbol, None)
        return refs

    def _reject_subscription(self, symbol: str) -> None:
        with self._lock:
            self._remember_nonexistent_locked(symbol)
            refs = self._drop_subscription_locked(symbol)
        if refs > 0:
            logger.warning("tqsdk subscription rejected for non-existent instrument: %s", symbol)
            self._notify_stream(symbol, SUBSCRIPTION_FAILED, None)
        self._fail_nonexistent(symbol)

    def _log_permission(self, scope: str) -> None:
        with self._lock:
            now = time.monotonic()
            if now < self._permission_log_not_before:
                self._permission_log_suppressed += 1
                return
            suppressed = self._permission_log_suppressed
            self._permission_log_suppressed = 0
            self._permission_log_not_before = now + _PERMISSION_LOG_INTERVAL_SECONDS
        logger.warning(
            "tqsdk market data permission denied: scope=%s suppressed=%d", scope, suppressed
        )

    def _reject_permission(self, scope: str) -> None:
        with self._lock:
            symbols = [
                symbol
                for symbol, refs in self._sub_refs.items()
                if refs > 0 and _permission_scope_matches(scope, symbol)
            ]
            if scope not in symbols and not scope.endswith(".*"):
                symbols.append(scope)
        for symbol in symbols:
            error = _permission_error(symbol)
            with self._lock:
                self._permission_errors[symbol] = error
                refs = self._drop_subscription_locked(symbol)
            if refs > 0:
                self._notify_stream(symbol, SUBSCRIPTION_FAILED, None)
        self._log_permission(scope)
        with self._lock:
            for cf, requested in list(self._fetch_symbols.items()):
                if _permission_scope_matches(scope, requested) and not cf.done():
                    symbol = requested if isinstance(requested, str) else scope
                    cf.set_exception(_permission_error(symbol))

    def _dormant_subscription_locked(self, symbol: str) -> None:
        _ = self._linger_deadlines.pop(symbol, None)
        quote = self._live_quotes.pop(symbol, None)
        _ = self._snapshots.pop(symbol, None)
        if quote is not None:
            self._dormant_quotes[symbol] = quote

    def _expire_linger(self) -> None:
        now = time.monotonic()
        with self._lock:
            expired = [
                symbol
                for symbol, deadline in self._linger_deadlines.items()
                if deadline <= now and self._sub_refs.get(symbol, 0) == 0
            ]
            for symbol in expired:
                self._dormant_subscription_locked(symbol)

    def latest(self, symbol: str) -> dict[str, object] | None:
        with self._lock:
            return self._snapshots.get(symbol)

    def add_stream_listener(self, symbol: str, callback: StreamListener) -> Callable[[], None]:
        with self._lock:
            self._stream_listeners.setdefault(symbol, set()).add(callback)
            # 恢复登记中的订阅缓存可能陈旧：不回放，等恢复广播的 subscribed。
            snapshot = (
                dict(self._snapshots[symbol])
                if symbol in self._snapshots and symbol not in self._recovering_streams
                else None
            )

        def remove() -> None:
            with self._lock:
                listeners = self._stream_listeners.get(symbol)
                if listeners is not None:
                    listeners.discard(callback)
                    if not listeners:
                        _ = self._stream_listeners.pop(symbol, None)

        if snapshot is not None:
            self._notify_callback(callback, symbol, "subscribed", snapshot)
        return remove

    def _notify_callback(
        self,
        callback: StreamListener,
        symbol: str,
        kind: str,
        snapshot: dict[str, object] | None,
    ) -> None:
        try:
            callback(kind, symbol, snapshot)
        except Exception as exc:
            logger.warning("tqsdk stream listener failed for %s: %r", symbol, exc)

    def _notify_stream(self, symbol: str, kind: str, snapshot: dict[str, object] | None) -> None:
        with self._lock:
            callbacks = list(self._stream_listeners.get(symbol, ()))
        for callback in callbacks:
            self._notify_callback(callback, symbol, kind, snapshot)

    def _notify_all_streams(self, kind: str) -> None:
        with self._lock:
            items = self._stream_listener_items_locked()
        for symbol, callback in items:
            self._notify_callback(callback, symbol, kind, None)

    def _notify_streams_disconnected(self) -> None:
        """广播软断连并登记恢复屏障：现存缓存须待自身有效快照以 subscribed 恢复。"""
        with self._lock:
            items = self._stream_listener_items_locked()
            self._recovering_streams.update(self._live_quotes)
            self._recovering_streams.update(self._dormant_quotes)
        for symbol, callback in items:
            self._notify_callback(callback, symbol, "upstream_disconnected", None)

    def _stream_listener_items_locked(self) -> list[tuple[str, StreamListener]]:
        return [
            (symbol, callback)
            for symbol, listeners in self._stream_listeners.items()
            for callback in listeners
        ]

    def shutdown(self, timeout: float = 10.0) -> None:
        with self._lock:
            first_stop = not self._stop_requested
            self._stop_requested = True
            self._generation_active = False
            self._set_status_locked(RuntimeStatus.CLOSED)
        if first_stop:
            self._jobs.put(_StopSignal())
        self._finalize("tqsdk runtime stopped")
        thread = self._thread
        if thread is not None and thread.is_alive() and thread is not threading.current_thread():
            thread.join(timeout)

    def _finalize(self, reason: str) -> None:
        with self._lock:
            if self._finalized:
                return
            self._finalized = True
        self._ready.set()
        self._notify_all_streams("upstream_disconnected")
        self._fail_inflight(reason)

    def _thread_main(self) -> None:
        reason = "tqsdk runtime stopped"
        try:
            self._thread_main_inner()
        except Exception as exc:
            with self._lock:
                self._generation_active = False
                self._last_error = exc
                self._set_status_locked(RuntimeStatus.FATAL)
            scrubbed = _scrub(repr(exc), self._scrub_values)
            reason = f"tqsdk runtime thread died: {scrubbed}"
            logger.error("tqsdk runtime thread died: %s", scrubbed)
        finally:
            with self._lock:
                if self._status is not RuntimeStatus.FATAL:
                    self._set_status_locked(RuntimeStatus.CLOSED)
            self._finalize(reason)

    def _thread_main_inner(self) -> None:
        from tqsdk import TqApi, TqAuth

        backoff = 0.0
        while not self._stop_requested:
            if backoff:
                self._sleep_interruptible(backoff)
                backoff = 0.0
                continue
            with self._lock:
                self._set_status_locked(RuntimeStatus.RECYCLING)
            gen_loop = asyncio.SelectorEventLoop()
            asyncio.set_event_loop(gen_loop)
            try:
                api = cast(
                    _TqSdkApi,
                    cast(
                        object,
                        TqApi(
                            auth=TqAuth(self._auth_user, self._auth_password),
                            disable_print=True,
                            loop=gen_loop,
                        ),
                    ),
                )
            except Exception as exc:
                gen_loop.close()
                asyncio.set_event_loop(None)
                with self._lock:
                    self._last_error = exc
                    self._attempt += 1
                    attempt = self._attempt
                if attempt >= _CONSTRUCT_ATTEMPT_LIMIT:
                    self._ready.set()
                    self._fail_inflight("tqsdk runtime construction failed")
                    with self._lock:
                        self._set_status_locked(RuntimeStatus.FATAL)
                    logger.error(
                        "tqsdk runtime construction failed permanently after %d attempts: %s",
                        attempt,
                        _scrub(repr(exc), self._scrub_values),
                    )
                    return
                backoff = min(
                    _REBUILD_BACKOFF_SECONDS * math.pow(2, min(attempt - 1, 5)),
                    _CONSTRUCT_BACKOFF_CAP_SECONDS,
                )
                self._begin_recycling(backoff)
                self._fail_inflight("tqsdk runtime construction failed")
                self._ready.set()
                logger.warning(
                    "tqsdk runtime construction failed (attempt %d): %s; retrying in %.1fs",
                    attempt,
                    _scrub(repr(exc), self._scrub_values),
                    backoff,
                )
                continue
            if self._stop_requested:
                self._close_api(api)
                asyncio.set_event_loop(None)
                if not gen_loop.is_closed():
                    gen_loop.close()
                return
            generation = self._mark_generation_ready()
            logger.info("tqsdk runtime generation %d ready", generation)
            self._ready.set()
            self._on_generation_ready()
            try:
                self._tick_loop(api, self._next_recycle_ts())
                self._close_api(api)
                asyncio.set_event_loop(None)
                if not gen_loop.is_closed():
                    gen_loop.close()
                return
            except _GenerationReset as exc:
                reason = exc.reason
            except Exception as exc:
                reason = f"unexpected tick-loop error: {_scrub(repr(exc), self._scrub_values)}"
                with self._lock:
                    self._last_error = exc
            backoff = self._reset_backoff(reason)
            self._begin_recycling(backoff, reason)
            self._notify_all_streams("recycling")
            self._fail_inflight(f"tqsdk runtime recycling: {reason}")
            self._close_api(api)
            if not gen_loop.is_closed():
                gen_loop.close()
            asyncio.set_event_loop(None)

    def _tick_loop(self, api: _TqSdkApi, next_recycle: float) -> None:
        wait_exc_streak = 0
        silent_ticks = 0
        disconnected = False
        while not self._stop_requested:
            self._drain_jobs(api)
            self._expire_linger()
            if time.time() >= next_recycle:
                raise _GenerationReset(_DAILY_RECYCLE_REASON)
            if self._dormant_subscription_recycle_due():
                raise _GenerationReset("dormant subscription recycle")
            if self._kline_series_recycle_due(api):
                raise _GenerationReset("kline series cache recycle")
            # SDK 的推送节流依赖该内部标志。
            if hasattr(api, "_pending_peek"):
                api._pending_peek = False  # pyright: ignore[reportPrivateUsage]
            elif not self._peek_attr_missing_logged:
                self._peek_attr_missing_logged = True
                logger.error("tqsdk _pending_peek attribute missing; quote pushes may stall")
            with self._lock:
                busy = self._inflight > 0 or not self._jobs.empty() or bool(self._live_quotes)
            tick = 0.05 if busy else (0.5 if silent_ticks < 3 else 2.0)
            try:
                got_data = api.wait_update(deadline=time.time() + tick)
                wait_exc_streak = 0
                disconnected = False
                silent_ticks = 0 if got_data else min(silent_ticks + 1, 4)
                if got_data:
                    self._publish_changed_snapshots(api)
            except Exception as exc:
                with self._lock:
                    wait_exc_streak += 1
                    self._last_error = exc
                permission = _MARKET_PERMISSION_RE.search(str(exc))
                if permission is not None:
                    wait_exc_streak = 0
                    self._reject_permission(permission.group(1))
                    continue
                logger.warning(
                    "tqsdk wait_update failed: %s", _scrub(repr(exc), self._scrub_values)
                )
                matched = _NON_EXISTENT_INSTRUMENT_RE.search(str(exc))
                if matched is not None:
                    symbol = matched.group(1)
                    self._reject_subscription(symbol)
                    raise _GenerationReset(f"non-existent instrument query: {symbol}") from exc
                if not disconnected:
                    self._notify_streams_disconnected()
                    disconnected = True
                if wait_exc_streak >= _WATCHDOG_STREAK_LIMIT:
                    raise _GenerationReset("watchdog: consecutive wait_update failures") from exc

    def _drain_jobs(self, api: _TqSdkApi) -> None:
        while True:
            try:
                item = self._jobs.get_nowait()
            except queue.Empty:
                return
            if isinstance(item, _StopSignal):
                self._jobs.put(item)
                return
            if isinstance(item, _Subscribe):
                self._handle_subscribe(api, item.symbol)
                continue
            kwargs, cf = item
            _ = api.create_task(self._fetch_coro(api, kwargs, cf))

    def _handle_subscribe(self, api: _TqSdkApi, symbol: str) -> None:
        wakeup = None
        with self._lock:
            if symbol in self._live_quotes:
                self._pending_quotes.discard(symbol)
                return
            quote = self._dormant_quotes.pop(symbol, None)
            refs = self._sub_refs.get(symbol, 0)
            if quote is not None:
                self._pending_quotes.discard(symbol)
                if refs > 0:
                    self._live_quotes[symbol] = quote
                    self._snapshots[symbol] = self._stamp_snapshot(quote)
                    # 断连后尚未获自身有效快照确认的缓存不回放，等确认以 subscribed 恢复。
                    if symbol not in self._recovering_streams:
                        wakeup = dict(self._snapshots[symbol])
                else:
                    self._dormant_quotes[symbol] = quote
            elif refs <= 0:
                if symbol not in self._started_quotes:
                    self._pending_quotes.discard(symbol)
                return
        if wakeup is not None:
            self._notify_stream(symbol, "subscribed", wakeup)
        if quote is not None:
            return
        with self._lock:
            if symbol in self._started_quotes:
                return
            self._started_quotes.add(symbol)
        _ = api.create_task(self._subscribe_coro(api, symbol))

    async def _subscribe_coro(self, api: _TqSdkApi, symbol: str) -> None:
        quote = None
        for attempt in range(1, _SUBSCRIBE_ATTEMPT_LIMIT + 1):
            try:
                quote = await api.get_quote(symbol)
                break
            except Exception as exc:
                if _is_permission_error(exc):
                    self._reject_permission(symbol)
                    return
                logger.warning(
                    "tqsdk quote subscribe failed for %s (attempt %d): %s",
                    symbol,
                    attempt,
                    _scrub(repr(exc), self._scrub_values),
                )
                with self._lock:
                    self._last_error = exc
                    refs = self._sub_refs.get(symbol, 0)
                if attempt < _SUBSCRIBE_ATTEMPT_LIMIT and refs > 0:
                    await asyncio.sleep(0.1 * attempt)
                    continue
                with self._lock:
                    self._pending_quotes.discard(symbol)
                    self._started_quotes.discard(symbol)
                if refs > 0:
                    self._notify_stream(symbol, SUBSCRIPTION_FAILED, None)
                return
        if quote is None:
            return
        snapshot = None
        with self._lock:
            self._pending_quotes.discard(symbol)
            self._started_quotes.discard(symbol)
            refs = self._sub_refs.get(symbol, 0)
            lingering = self._linger_deadlines.get(symbol, 0) > time.monotonic()
            if refs > 0 or lingering:
                self._live_quotes[symbol] = quote
                self._snapshots[symbol] = self._stamp_snapshot(quote)
                if refs > 0:
                    snapshot = dict(self._snapshots[symbol])
            else:
                self._dormant_quotes[symbol] = quote
        if snapshot is not None:
            self._notify_stream(symbol, "subscribed", snapshot)

    def _publish_changed_snapshots(self, api: _TqSdkApi) -> None:
        with self._lock:
            live = list(self._live_quotes.items())
        changed: dict[str, dict[str, object]] = {}
        recoveries: list[tuple[str, list[StreamListener], dict[str, object]]] = []
        for symbol, quote in live:
            try:
                if not api.is_changing(quote):
                    continue
                snapshot = self._stamp_snapshot(quote)
            except Exception as exc:
                logger.warning(
                    "tqsdk is_changing failed for %s: %s",
                    symbol,
                    _scrub(repr(exc), self._scrub_values),
                )
                continue
            with self._lock:
                if symbol in self._live_quotes:
                    self._snapshots[symbol] = snapshot
                    if symbol in self._recovering_streams:
                        # 恢复确认只发给此刻已登记的监听；之后登记者自行回放已更新的快照，避免重复。
                        self._recovering_streams.discard(symbol)
                        recoveries.append(
                            (symbol, list(self._stream_listeners.get(symbol, ())), snapshot)
                        )
                    else:
                        changed[symbol] = snapshot
        for symbol, callbacks, snapshot in recoveries:
            # 软断连后的首个有效快照以 subscribed 恢复，与代际重订一致。
            for callback in callbacks:
                self._notify_callback(callback, symbol, "subscribed", snapshot)
        for symbol, snapshot in changed.items():
            self._notify_stream(symbol, "quote", snapshot)

    def _on_generation_ready(self) -> None:
        with self._lock:
            active = [symbol for symbol, refs in self._sub_refs.items() if refs > 0]
            self._live_quotes.clear()
            self._dormant_quotes.clear()
            self._pending_quotes.clear()
            self._started_quotes.clear()
            self._linger_deadlines.clear()
            self._snapshots.clear()
            self._kline_series_keys.clear()
            self._recovering_streams.clear()
            self._recycle_pending = False
            self._last_recycle_at = time.monotonic()
            for symbol in active:
                self._queue_subscribe_locked(symbol)

    def _dormant_subscription_recycle_due(self) -> bool:
        if self._subscription_limit <= 0:
            return False
        with self._lock:
            return len(self._dormant_quotes) >= self._subscription_limit

    def _kline_series_recycle_due(self, api: _TqSdkApi) -> bool:
        if self._kline_series_limit <= 0:
            return False
        requests_value = getattr(api, "_requests", None)
        requests = (
            cast(dict[str, object], requests_value) if isinstance(requests_value, dict) else None
        )
        klines = requests.get("klines") if requests is not None else None
        with self._lock:
            count = (
                len(cast(dict[object, object], klines))
                if isinstance(klines, dict)
                else len(self._kline_series_keys)
            )
            if count < self._kline_series_limit:
                return False
            now = time.monotonic()
            if now - self._last_recycle_at < _KLINE_RECYCLE_MIN_INTERVAL_SECONDS:
                return False
            if self._inflight == 0 and self._jobs.empty():
                return True
            self._recycle_pending = True
            return False

    async def _fetch_coro(
        self,
        api: _TqSdkApi,
        kwargs: KlineKwargs,
        cf: concurrent.futures.Future[list[dict[str, object]]],
    ) -> None:
        def release() -> None:
            with self._lock:
                if cf in self._pending:
                    self._inflight = max(0, self._inflight - 1)
                    self._pending.discard(cf)
                _ = self._fetch_symbols.pop(cf, None)

        async def request_rows() -> list[dict[str, object]]:
            symbol = kwargs.get("symbol")
            ensure_symbol = getattr(api, "_ensure_symbol_async", None)
            if ensure_symbol is not None:
                await ensure_symbol(symbol)
            auth = getattr(api, "_auth", None)
            has_grants = cast(
                Callable[[str | list[str]], object] | None,
                getattr(auth, "_has_md_grants", None),
            )
            if has_grants is not None:
                _ = has_grants(symbol)
            frame = await api.get_kline_serial(**kwargs)
            rows = frame.to_dict("records")
            series_symbol = tuple(symbol) if isinstance(symbol, list) else symbol
            key = (
                series_symbol,
                kwargs.get("duration_seconds"),
                kwargs.get("data_length"),
                kwargs.get("adj_type"),
            )
            with self._lock:
                self._kline_series_keys.add(key)
            return rows

        try:
            if cf.done():
                return
            try:
                rows = await asyncio.wait_for(request_rows(), timeout=self._fetch_timeout)
                release()
                if not cf.done():
                    cf.set_result(rows)
            except TimeoutError:
                release()
                if not cf.done():
                    cf.set_exception(
                        UpstreamTimeoutError(
                            "tqsdk kline request timed out.",
                            details={
                                "provider": "tqsdk",
                                "timeout_s": self._fetch_timeout,
                            },
                        )
                    )
            except Exception as exc:
                release()
                if not cf.done():
                    cf.set_exception(exc)
        finally:
            release()

    def _fail_inflight(self, reason: str) -> None:
        nonexistent = "non-existent instrument query:" in reason
        with self._lock:
            self._inflight = 0
            pending = list(self._pending)
            self._pending.clear()
            self._fetch_symbols.clear()
            retry_after = max(0.0, self._retry_not_before - time.monotonic())

        def failure() -> Exception:
            if nonexistent:
                return ConcurrencyLimitError(
                    "tqsdk runtime is rebuilding after a non-existent instrument query.",
                    details={
                        "provider": "tqsdk",
                        "reason": Reason.RECYCLING_BACKOFF,
                        "retry_after": retry_after,
                    },
                )
            return UpstreamError(reason)

        for cf in pending:
            if not cf.done():
                cf.set_exception(failure())
        while True:
            try:
                item = self._jobs.get_nowait()
            except queue.Empty:
                return
            if isinstance(item, _StopSignal):
                self._jobs.put(item)
                return
            if isinstance(item, _Subscribe):
                continue
            _, cf = item
            if not cf.done():
                cf.set_exception(failure())

    def _stamp_snapshot(self, raw: dict[str, object]) -> dict[str, object]:
        snapshot = dict(raw)
        snapshot["_arrival"] = time.time()
        return snapshot

    def _sleep_interruptible(self, seconds: float) -> None:
        remaining = seconds
        while remaining > 0 and not self._stop_requested:
            chunk = min(remaining, 0.5)
            time.sleep(chunk)
            remaining -= chunk

    def _close_api(self, api: _TqSdkApi) -> None:
        try:
            api.close()
        except Exception as exc:
            with self._lock:
                self._last_error = exc
            logger.warning("tqsdk close failed: %s", type(exc).__name__)

    def _reset_backoff(self, reason: str) -> float:
        if reason == _DAILY_RECYCLE_REASON:
            with self._lock:
                self._nonexistent_symbols.clear()
        if not reason.startswith("non-existent instrument query:"):
            return _REBUILD_BACKOFF_SECONDS
        now = time.monotonic()
        with self._lock:
            if (
                self._generation_ready_at is not None
                and now - self._generation_ready_at >= _NONEXISTENT_STABLE_RESET_SECONDS
            ):
                self._nonexistent_reset_streak = 0
            self._nonexistent_reset_streak += 1
            return min(
                _NONEXISTENT_BACKOFF_INITIAL_SECONDS
                * math.pow(2, self._nonexistent_reset_streak - 1),
                _NONEXISTENT_BACKOFF_CAP_SECONDS,
            )

    def _next_recycle_ts(self) -> float:
        now = datetime.now(CN_TIMEZONE)
        target = now.replace(hour=_DAILY_RECYCLE_HOUR, minute=0, second=0, microsecond=0)
        if target <= now:
            target += timedelta(days=1)
        return target.timestamp()
