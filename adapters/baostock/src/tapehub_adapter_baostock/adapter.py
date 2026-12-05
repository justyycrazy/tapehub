"""Baostock 全局会话与历史 K 线调用。"""

import logging
import threading
from typing import Any

from tapehub_adapter_baostock.request_mapper import build_request
from tapehub_adapter_baostock.response_mapper import to_standard_bars
from tapehub_adapter_common.base import BaseAdapter
from tapehub_adapter_common.errors import (
    AdapterError,
    InvalidRequestError,
    ProviderNotImplementedError,
    UpstreamError,
    truncate_message,
)
from tapehub_adapter_common.models import BarQuery, BarsResult
from tapehub_adapter_common.reasons import Reason

logger = logging.getLogger(__name__)
_UPSTREAM_ROW_LIMIT = 5000
_SESSION_LOCK = threading.Lock()
_SESSION_LOGGED_IN = False
_SESSION_OWNER: Any = None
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


def _ensure_session(bs: Any) -> None:
    global _SESSION_LOGGED_IN, _SESSION_OWNER
    if _SESSION_LOGGED_IN and _SESSION_OWNER is bs:
        return
    result = bs.login()
    if _error_code(result) != "0":
        _SESSION_LOGGED_IN = False
        _SESSION_OWNER = None
        raise _upstream_error("baostock login failed.", result)
    _SESSION_LOGGED_IN = True
    _SESSION_OWNER = bs


def _force_relogin(bs: Any) -> None:
    global _SESSION_LOGGED_IN
    _SESSION_LOGGED_IN = False
    _ensure_session(bs)


def _recoverable(code: str) -> bool:
    return code == _NO_LOGIN_ERROR_CODE or code.startswith(_NETWORK_ERROR_CODE_PREFIX)


def _raise_if_cancelled(cancel_event: Any) -> None:
    if cancel_event is not None and cancel_event.is_set():
        raise UpstreamError("baostock request was cancelled before upstream execution.")


class BaostockAdapter(BaseAdapter):
    def __init__(self, *, max_inflight: int = 4) -> None:
        super().__init__("baostock", max_inflight=max_inflight)

    async def fetch_bars(self, query: BarQuery, cancel_event: Any = None) -> BarsResult:
        return await self.call_in_thread(self._fetch_sync, query, cancel_event)

    def _fetch_sync(self, query: BarQuery, cancel_event: Any = None) -> BarsResult:
        _raise_if_cancelled(cancel_event)
        kwargs = build_request(query.operation, query)
        bs = _import_sdk()
        with _SESSION_LOCK:
            _raise_if_cancelled(cancel_event)
            _ensure_session(bs)
            _raise_if_cancelled(cancel_event)
            result = self._query_with_recovery(bs, kwargs, cancel_event)
            rows = self._collect_rows(result, cancel_event)
        bars = to_standard_bars(query.asset_type, query.interval, rows)
        window = [bar for bar in bars if query.contains_bar(bar.timestamp)]
        return BarsResult(bars=window, partial=len(rows) >= _UPSTREAM_ROW_LIMIT)

    def _query_with_recovery(
        self, bs: Any, kwargs: dict[str, str], cancel_event: Any = None
    ) -> Any:
        _raise_if_cancelled(cancel_event)
        result = bs.query_history_k_data_plus(**kwargs)
        code = _error_code(result)
        if code == "0":
            return result
        if _recoverable(code):
            _raise_if_cancelled(cancel_event)
            _force_relogin(bs)
            _raise_if_cancelled(cancel_event)
            result = bs.query_history_k_data_plus(**kwargs)
            code = _error_code(result)
            if code == "0":
                return result
        raise _upstream_error("baostock query failed.", result)

    def _collect_rows(self, result: Any, cancel_event: Any = None) -> list[dict[str, Any]]:
        fields = list(getattr(result, "fields", None) or [])
        rows: list[dict[str, Any]] = []
        while result.next():
            _raise_if_cancelled(cancel_event)
            values = result.get_row_data()
            if len(fields) != len(values):
                raise UpstreamError(
                    "baostock response row does not match its fields.",
                    details={"provider": "baostock", "field": "fields"},
                )
            rows.append(dict(zip(fields, values, strict=True)))
        return rows
