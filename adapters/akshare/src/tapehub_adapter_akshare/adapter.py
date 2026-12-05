"""AkShare SDK 调用与结果标准化。"""

import time
from collections.abc import Callable
from typing import Any

import requests

from tapehub_adapter_akshare.circuit import EastmoneyCircuit
from tapehub_adapter_akshare.request_mapper import build_request
from tapehub_adapter_akshare.response_mapper import to_standard_bars
from tapehub_adapter_common.base import BaseAdapter
from tapehub_adapter_common.errors import (
    AdapterError,
    InvalidRequestError,
    ProviderNotImplementedError,
    UpstreamError,
)
from tapehub_adapter_common.models import BarQuery, BarsResult


class AkshareAdapter(BaseAdapter):
    def __init__(
        self,
        *,
        max_inflight: int = 4,
        failure_threshold: int = 3,
        cooldown_seconds: float = 300.0,
        repeat_cooldown_seconds: float = 2400.0,
        half_open_timeout_seconds: float = 30.0,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        super().__init__("akshare", max_inflight=max_inflight)
        self._circuit = EastmoneyCircuit(
            failure_threshold=failure_threshold,
            cooldown_seconds=cooldown_seconds,
            repeat_cooldown_seconds=repeat_cooldown_seconds,
            half_open_timeout_seconds=half_open_timeout_seconds,
            clock=clock,
        )

    async def fetch_bars(self, query: BarQuery, cancel_event: Any = None) -> BarsResult:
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
            frame = func(**kwargs)
        except Exception as exc:
            raise self._upstream_error(query.variant, exc, attempt) from exc
        if query.variant == "eastmoney":
            self._circuit.record_success(attempt)
        rows = [] if frame is None else list(frame.to_dict("records"))
        bars = to_standard_bars(query.operation, rows)
        window = [bar for bar in bars if query.contains_bar(bar.timestamp)]
        return BarsResult(bars=window, partial=False)

    def _upstream_error(self, variant: str, exc: Exception, attempt: int) -> AdapterError:
        # SDK 部分函数主动抛 akshare.exceptions：
        # InvalidParameterError 为参数校验，归为请求错误；NetworkError 与 requests 传输异常
        # 同属传输失败；APIError/DataParsingError 不进熔断计数，按上游错误兜底返回。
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
            response = getattr(exc, "response", None)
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

    def _to_rows(self, frame: Any) -> list[dict[str, Any]]:
        return [] if frame is None else list(frame.to_dict("records"))
