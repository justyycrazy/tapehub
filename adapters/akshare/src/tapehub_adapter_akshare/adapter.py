"""AkShare SDK 调用与结果标准化。"""

import threading
import time
from collections.abc import Callable
from typing import Literal, Protocol, cast, final, override

import requests

from tapehub_adapter_akshare.circuit import EastmoneyCircuit
from tapehub_adapter_akshare.environment import (
    EASTMONEY_COOLDOWN_SECONDS,
    EASTMONEY_FAILURE_THRESHOLD,
    EASTMONEY_HALF_OPEN_TIMEOUT_SECONDS,
    EASTMONEY_REPEAT_COOLDOWN_SECONDS,
    MAX_INFLIGHT,
)
from tapehub_adapter_akshare.request_mapper import build_request
from tapehub_adapter_akshare.response_mapper import to_standard_bars
from tapehub_adapter_common.base import BaseAdapter
from tapehub_adapter_common.config import declared_default
from tapehub_adapter_common.errors import (
    AdapterError,
    InvalidRequestError,
    ProviderNotImplementedError,
    UpstreamError,
)
from tapehub_adapter_common.models import BarQuery, BarsResult


class _RecordsFrame(Protocol):
    def to_dict(self, orient: Literal["records"]) -> list[dict[str, object]]: ...


@final
class AkshareAdapter(BaseAdapter):
    def __init__(
        self,
        *,
        max_inflight: int | None = None,
        failure_threshold: int | None = None,
        cooldown_seconds: float | None = None,
        repeat_cooldown_seconds: float | None = None,
        half_open_timeout_seconds: float | None = None,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        super().__init__("akshare", max_inflight=declared_default(max_inflight, MAX_INFLIGHT))
        self._circuit = EastmoneyCircuit(
            failure_threshold=declared_default(failure_threshold, EASTMONEY_FAILURE_THRESHOLD),
            cooldown_seconds=declared_default(cooldown_seconds, EASTMONEY_COOLDOWN_SECONDS),
            repeat_cooldown_seconds=declared_default(
                repeat_cooldown_seconds, EASTMONEY_REPEAT_COOLDOWN_SECONDS
            ),
            half_open_timeout_seconds=declared_default(
                half_open_timeout_seconds, EASTMONEY_HALF_OPEN_TIMEOUT_SECONDS
            ),
            clock=clock,
        )

    @override
    async def fetch_bars(
        self, query: BarQuery, cancel_event: threading.Event | None = None
    ) -> BarsResult:
        return await self.call_in_thread(self._fetch_sync, query)

    def _fetch_sync(self, query: BarQuery) -> BarsResult:
        kwargs = build_request(query.operation, query)
        try:
            import akshare as ak
        except ImportError as exc:
            raise ProviderNotImplementedError(
                "Provider SDK 'akshare' is not installed.",
                details={"provider": "akshare", "sdk": "akshare"},
            ) from exc
        func = getattr(ak, query.operation, None)
        if func is None:
            raise ProviderNotImplementedError(
                "Resolved AkShare operation is unavailable in the installed SDK.",
                details={"provider": "akshare"},
            )
        attempt = 0
        if query.variant == "eastmoney":
            attempt = self._circuit.before_request()
        try:
            frame = cast(Callable[..., _RecordsFrame | None], func)(**kwargs)
        except Exception as exc:
            raise self._upstream_error(query.variant, exc, attempt) from exc
        if query.variant == "eastmoney":
            self._circuit.record_success(attempt)
        rows = self._to_rows(frame)
        bars = to_standard_bars(query.operation, rows)
        window = [bar for bar in bars if query.contains_bar(bar.timestamp)]
        return BarsResult(bars=window, partial=False)

    def _upstream_error(self, variant: str, exc: Exception, attempt: int) -> AdapterError:
        # SDK 异常的分类与熔断计数口径见 gateway/docs/providers/akshare.md。
        try:
            from akshare.exceptions import InvalidParameterError, NetworkError, RateLimitError
        except ImportError:
            InvalidParameterError = NetworkError = RateLimitError = None
        if InvalidParameterError is not None and isinstance(exc, InvalidParameterError):
            if variant == "eastmoney" and attempt != 0:
                self._circuit.record_unclassified_failure(attempt)
            return InvalidRequestError(
                "akshare rejected the request parameters.",
                details={"provider": "akshare", "variant": variant},
            )
        if variant == "eastmoney":
            if RateLimitError is not None and isinstance(exc, RateLimitError):
                return self._circuit.record_rate_limited(attempt)
            response = cast(requests.Response | None, getattr(exc, "response", None))
            if (
                isinstance(exc, requests.exceptions.HTTPError)
                and response is not None
                and response.status_code == 429
            ):
                return self._circuit.record_rate_limited(attempt)
            transport = (
                requests.exceptions.ConnectionError,
                requests.exceptions.Timeout,
                requests.exceptions.ChunkedEncodingError,
            ) + ((NetworkError,) if NetworkError is not None else ())
            if isinstance(exc, transport) and getattr(exc, "response", None) is None:
                if error := self._circuit.record_transport_failure(attempt):
                    return error
            else:
                self._circuit.record_unclassified_failure(attempt)
        return UpstreamError(
            "akshare upstream request failed.",
            details={"provider": "akshare", "variant": variant},
        )

    def _to_rows(self, frame: _RecordsFrame | None) -> list[dict[str, object]]:
        return [] if frame is None else list(frame.to_dict("records"))
