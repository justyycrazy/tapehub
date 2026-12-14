"""TqSdk 历史 K 线、实时快照与快照流适配器。"""

import asyncio
import logging
import math
import threading
import time
from collections.abc import AsyncGenerator, Callable
from typing import Literal, Protocol, cast, final, override

from tapehub_adapter_common.base import BaseAdapter
from tapehub_adapter_common.config import declared_default
from tapehub_adapter_common.errors import (
    AdapterError,
    ProviderDisabledError,
    ProviderNotImplementedError,
    QuoteNotReadyError,
    UnsupportedCapabilityError,
    UpstreamError,
)
from tapehub_adapter_common.models import (
    BarQuery,
    BarsResult,
    QuoteFrame,
    QuoteQuery,
    QuoteResult,
    StatusFrame,
    StreamStatus,
)
from tapehub_adapter_common.stream import StreamBuffer
from tapehub_adapter_tqsdk.environment import (
    AUTH_PASSWORD,
    AUTH_USER,
    CONN_MODE,
    CONSTRUCT_TIMEOUT,
    FETCH_TIMEOUT,
    FIRST_SNAPSHOT_TIMEOUT,
    KLINE_SERIES_LIMIT,
    MAX_INFLIGHT_FETCH,
    STREAM_QUEUE_SIZE,
    SUBSCRIPTION_LIMIT,
    SUBSCRIPTION_LINGER_SECONDS,
)
from tapehub_adapter_tqsdk.request_mapper import (
    UPSTREAM_MAX_BARS,
    KlineKwargs,
    build_request,
    quote_symbol,
)
from tapehub_adapter_tqsdk.response_mapper import to_standard_bars, to_standard_quote
from tapehub_adapter_tqsdk.runtime import (
    SUBSCRIPTION_FAILED,
    RuntimeStatus,
    TqSdkRuntime,
    is_permission_error,
    permission_error,
)

_RUNTIME_REPLACE_GRACE_SECONDS = 120.0
_FATAL_RETRY_INITIAL_SECONDS = 2.0
_FATAL_RETRY_CAP_SECONDS = 60.0
_SNAPSHOT_POLL_INTERVAL = 0.05
logger = logging.getLogger("tapehub_adapter_tqsdk.adapter")


class _RecordsFrame(Protocol):
    def to_dict(self, orient: Literal["records"]) -> list[dict[str, object]]: ...


@final
class TqsdkAdapter(BaseAdapter):
    def __init__(
        self,
        *,
        auth_user: str | None = None,
        auth_password: str | None = None,
        conn_mode: str | None = None,
        max_inflight: int | None = None,
        first_snapshot_timeout: float | None = None,
        subscription_limit: int | None = None,
        construct_timeout: float | None = None,
        fetch_timeout: float | None = None,
        kline_series_limit: int | None = None,
        subscription_linger: float | None = None,
        stream_queue_size: int | None = None,
    ) -> None:
        max_inflight = declared_default(max_inflight, MAX_INFLIGHT_FETCH)
        super().__init__("tqsdk", max_inflight=max_inflight)
        self._conn_mode = declared_default(conn_mode, CONN_MODE)
        if self._conn_mode not in ("shared", "per_request"):
            raise ValueError("TAPEHUB_TQSDK_CONN_MODE must be shared or per_request")
        self._auth_user = declared_default(auth_user, AUTH_USER).strip()
        self._auth_password = declared_default(auth_password, AUTH_PASSWORD)
        self._max_inflight = max_inflight
        self._first_snapshot_timeout = declared_default(
            first_snapshot_timeout, FIRST_SNAPSHOT_TIMEOUT
        )
        self._subscription_limit = declared_default(subscription_limit, SUBSCRIPTION_LIMIT)
        self._construct_timeout = declared_default(construct_timeout, CONSTRUCT_TIMEOUT)
        self._fetch_timeout = declared_default(fetch_timeout, FETCH_TIMEOUT)
        self._kline_series_limit = declared_default(kline_series_limit, KLINE_SERIES_LIMIT)
        self._subscription_linger = declared_default(
            subscription_linger, SUBSCRIPTION_LINGER_SECONDS
        )
        self._stream_queue_size = declared_default(stream_queue_size, STREAM_QUEUE_SIZE)
        self._runtime: TqSdkRuntime | None = None
        self._runtime_lock = asyncio.Lock()
        self._runtime_retry_not_before: float = 0.0
        self._runtime_fatal_streak: int = 0

    @override
    async def fetch_bars(
        self, query: BarQuery, cancel_event: threading.Event | None = None
    ) -> BarsResult:
        auth = self._ensure_ready()
        kwargs = build_request(query)
        try:
            if self._conn_mode == "shared":
                runtime = await self._ensure_runtime(auth)
                rows = await runtime.fetch_async(kwargs)
            else:
                rows = await self.call_in_thread(self._fetch_rows_per_request, auth, kwargs)
            bars = to_standard_bars(rows)
        except AdapterError:
            raise
        except Exception as exc:
            if is_permission_error(exc):
                symbol = kwargs.get("symbol")
                if not isinstance(symbol, str):
                    symbol = query.instrument.code
                raise permission_error(symbol) from exc
            raise UpstreamError(
                "tqsdk kline request failed.", details={"provider": "tqsdk"}
            ) from exc
        partial = len(bars) >= UPSTREAM_MAX_BARS and (
            not bars or min(bar.timestamp for bar in bars) > query.start
        )
        window = [bar for bar in bars if query.contains_bar(bar.timestamp)]
        return BarsResult(bars=window, partial=partial)

    @override
    async def fetch_quote(
        self, query: QuoteQuery, cancel_event: threading.Event | None = None
    ) -> QuoteResult:
        auth = self._ensure_ready()
        symbol = quote_symbol(query)
        try:
            if self._conn_mode == "shared":
                runtime = await self._ensure_runtime(auth)
                runtime.subscribe(symbol)
                try:
                    snapshot = await self._await_snapshot(runtime, symbol)
                finally:
                    runtime.unsubscribe(symbol)
            else:
                snapshot = await self.call_in_thread(self._fetch_quote_per_request, auth, symbol)
            return QuoteResult(quote=to_standard_quote(snapshot))
        except AdapterError:
            raise
        except Exception as exc:
            if is_permission_error(exc):
                raise permission_error(symbol) from exc
            raise UpstreamError(
                "tqsdk quote request failed.", details={"provider": "tqsdk"}
            ) from exc

    @override
    async def open_quote_stream(
        self, query: QuoteQuery
    ) -> AsyncGenerator[StatusFrame | QuoteFrame, None]:
        """在响应头前完成受理，返回持有订阅租约的事件生成器。"""
        auth = self._ensure_ready()
        if self._conn_mode != "shared":
            raise UnsupportedCapabilityError(
                "Streaming quotes require the shared runtime connection mode.",
                details={"provider": "tqsdk"},
            )
        symbol = quote_symbol(query)
        runtime = await self._ensure_runtime(auth)
        runtime.subscribe(symbol)
        remove_listener = None
        try:
            loop = asyncio.get_running_loop()
            buffer = StreamBuffer(self._stream_queue_size)
            stream_ready = False
            established = False
            detached = False

            def detach() -> None:
                """缓冲终止后幂等注销监听并释放一个订阅引用；消费者独立排空缓冲。"""
                nonlocal detached
                if detached or remove_listener is None:
                    return
                detached = True
                remove_listener()
                runtime.unsubscribe(symbol)

            def publish(kind: str, _symbol: str, snapshot: dict[str, object] | None) -> None:
                try:
                    _ = loop.call_soon_threadsafe(deliver, kind, snapshot)
                except RuntimeError:
                    return

            def deliver(kind: str, snapshot: dict[str, object] | None) -> None:
                nonlocal stream_ready, established
                try:
                    if kind == SUBSCRIPTION_FAILED:
                        if buffer.put(StatusFrame(status=StreamStatus.SUBSCRIPTION_FAILED)):
                            buffer.close()
                        else:
                            detach()
                        return
                    if kind == "subscribed":
                        if snapshot is None:
                            raise ValueError("subscribed event has no snapshot")
                        quote = to_standard_quote(snapshot)
                        if not buffer.put(StatusFrame(status=StreamStatus.SUBSCRIBED)):
                            detach()
                            return
                        if not buffer.put(QuoteFrame(quote=quote)):
                            detach()
                            return
                        stream_ready = True
                        established = True
                        return
                    if kind == "quote":
                        if stream_ready and snapshot is not None:
                            if not buffer.put(QuoteFrame(quote=to_standard_quote(snapshot))):
                                detach()
                        return
                    status = StreamStatus(kind)
                    if not established:
                        if status is StreamStatus.UPSTREAM_DISCONNECTED and runtime.status in (
                            RuntimeStatus.FATAL,
                            RuntimeStatus.CLOSED,
                        ):
                            buffer.close()
                        return
                    # 过渡态撤销订阅确认：恢复的 subscribed 到达之前不再下发 quote。
                    stream_ready = False
                    if not buffer.put(StatusFrame(status=status)):
                        detach()
                        return
                    if status is StreamStatus.UPSTREAM_DISCONNECTED and runtime.status in (
                        RuntimeStatus.FATAL,
                        RuntimeStatus.CLOSED,
                    ):
                        buffer.close()
                except Exception as exc:
                    logger.warning("tqsdk stream mapping failed: %s", type(exc).__name__)
                    if stream_ready and not buffer.put(
                        StatusFrame(status=StreamStatus.UPSTREAM_DISCONNECTED)
                    ):
                        detach()  # 溢出时终态已由缓冲注入并关闭
                        return
                    buffer.close()

            remove_listener = runtime.add_stream_listener(symbol, publish)
        except BaseException:
            if remove_listener is not None:
                remove_listener()
            runtime.unsubscribe(symbol)
            raise
        return self._stream_events(buffer, detach)

    async def _stream_events(
        self,
        buffer: StreamBuffer,
        detach: Callable[[], None],
    ) -> AsyncGenerator[StatusFrame | QuoteFrame, None]:
        try:
            while True:
                frame = await buffer.get()
                if frame is None:
                    return
                yield frame
        finally:
            detach()
            buffer.close()

    @override
    def shutdown(self) -> None:
        if self._runtime is not None:
            self._runtime.shutdown()

    def _ensure_ready(self) -> tuple[str, str]:
        missing: list[str] = []
        if not self._auth_user:
            missing.append("TAPEHUB_TQSDK_AUTH_USER")
        if not self._auth_password.strip():
            missing.append("TAPEHUB_TQSDK_AUTH_PASSWORD")
        if missing:
            raise ProviderDisabledError(
                "TqSdk auth is not fully configured.",
                details={"provider": "tqsdk", "missing_credentials": missing},
            )
        return self._auth_user, self._auth_password

    async def _ensure_runtime(self, auth: tuple[str, str]) -> TqSdkRuntime:
        async with self._runtime_lock:
            now = time.monotonic()
            if now < self._runtime_retry_not_before:
                raise UpstreamError(
                    "tqsdk runtime is cooling down after construction failures.",
                    details={
                        "provider": "tqsdk",
                        "retry_after": max(0.0, self._runtime_retry_not_before - now),
                    },
                )
            runtime = self._runtime
            if runtime is not None and runtime.status is RuntimeStatus.READY:
                self._runtime_fatal_streak = 0
                self._runtime_retry_not_before = 0.0
            if runtime is not None:
                fatal_replacement = runtime.status is RuntimeStatus.FATAL
                delay = 0.0
                if fatal_replacement:
                    self._runtime_fatal_streak += 1
                    delay = min(
                        _FATAL_RETRY_INITIAL_SECONDS * math.pow(2, self._runtime_fatal_streak - 1),
                        _FATAL_RETRY_CAP_SECONDS,
                    )
                    self._runtime_retry_not_before = now + delay
                replace = runtime.replacement_due(_RUNTIME_REPLACE_GRACE_SECONDS)
                if replace:
                    runtime.shutdown(timeout=0)
                    runtime = None
                    self._runtime = None
                    if fatal_replacement:
                        raise UpstreamError(
                            "tqsdk runtime is cooling down after construction failures.",
                            details={"provider": "tqsdk", "retry_after": delay},
                        )
            if runtime is None:
                runtime = TqSdkRuntime(
                    auth_user=auth[0],
                    auth_password=auth[1],
                    max_inflight=self._max_inflight,
                    construct_timeout=self._construct_timeout,
                    fetch_timeout=self._fetch_timeout,
                    subscription_limit=self._subscription_limit,
                    kline_series_limit=self._kline_series_limit,
                    subscription_linger=self._subscription_linger,
                )
                try:
                    await self.call_in_thread(runtime.start, abandon_on_cancel=False)
                except BaseException:
                    runtime.shutdown(timeout=0)
                    raise
                self._runtime = runtime
            return runtime

    async def _await_snapshot(self, runtime: TqSdkRuntime, symbol: str) -> dict[str, object]:
        deadline = time.monotonic() + self._first_snapshot_timeout
        while True:
            snapshot = runtime.latest(symbol)
            if snapshot is not None:
                return snapshot
            if error := runtime.subscription_error(symbol):
                raise error
            if time.monotonic() >= deadline:
                raise QuoteNotReadyError(
                    "Quote snapshot not ready within the first-packet timeout.",
                    details={
                        "provider": "tqsdk",
                        "symbol": symbol,
                        "timeout_s": self._first_snapshot_timeout,
                    },
                )
            await asyncio.sleep(_SNAPSHOT_POLL_INTERVAL)

    def _fetch_rows_per_request(
        self, auth: tuple[str, str], kwargs: KlineKwargs
    ) -> list[dict[str, object]]:
        try:
            from tqsdk import TqApi, TqAuth
        except ImportError as exc:
            raise ProviderNotImplementedError(
                "Provider SDK 'tqsdk' is not installed.",
                details={"provider": "tqsdk", "sdk": "tqsdk"},
            ) from exc
        api = TqApi(auth=TqAuth(auth[0], auth[1]), disable_print=True)
        try:
            frame = api.get_kline_serial(**kwargs)
            # SDK 类型声明未覆盖异常返回，保留运行时防御。
            if frame is None:  # pyright: ignore[reportUnnecessaryComparison]
                return []
            return cast(_RecordsFrame, frame).to_dict("records")
        finally:
            api.close()

    def _fetch_quote_per_request(self, auth: tuple[str, str], symbol: str) -> dict[str, object]:
        try:
            from tqsdk import TqApi, TqAuth
        except ImportError as exc:
            raise ProviderNotImplementedError(
                "Provider SDK 'tqsdk' is not installed.",
                details={"provider": "tqsdk", "sdk": "tqsdk"},
            ) from exc
        api = TqApi(auth=TqAuth(auth[0], auth[1]), disable_print=True)
        try:
            return dict(api.get_quote(symbol))
        finally:
            api.close()
