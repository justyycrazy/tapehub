import asyncio
import logging
import threading
from typing import Any

import pytest
from fastapi import Request
from fastapi.testclient import TestClient

from tapehub_adapter_common.app import _safe_log_reason, _safe_retry_after, create_app
from tapehub_adapter_common.base import BaseAdapter
from tapehub_adapter_common.errors import (
    AdapterError,
    ConcurrencyLimitError,
    InvalidRequestError,
    ProviderDisabledError,
    QuoteNotReadyError,
    UpstreamError,
)
from tapehub_adapter_common.models import BarQuery
from tapehub_adapter_common.reasons import Reason


class ErrorAdapter(BaseAdapter):
    def __init__(self, error: AdapterError) -> None:
        super().__init__("akshare", max_inflight=1)
        self.error = error

    async def fetch_bars(self, query: BarQuery, cancel_event: Any = None) -> Any:
        raise self.error


def payload() -> dict[str, Any]:
    return BarQuery(
        operation="stock_zh_a_hist_em",
        asset_type="stock",
        instrument="CN-SSE-600000",
        interval="P1D",
        start="2026-01-01T00:00:00+08:00",
        end="2026-01-10T00:00:00+08:00",
        adjust="none",
        variant="eastmoney",
    ).model_dump(mode="json")


@pytest.mark.parametrize(
    ("error", "status", "level"),
    [
        (InvalidRequestError("invalid"), 422, logging.INFO),
        (ConcurrencyLimitError("retry"), 429, logging.INFO),
        (
            UpstreamError(
                "permission denied",
                details={"provider": "tqsdk", "reason": Reason.PERMISSION_DENIED},
            ),
            502,
            logging.INFO,
        ),
        (ProviderDisabledError("disabled"), 409, logging.WARNING),
        (QuoteNotReadyError("not ready"), 408, logging.WARNING),
        (UpstreamError("upstream failed"), 502, logging.WARNING),
    ],
)
def test_adapter_error_log_levels_preserve_response(
    caplog: pytest.LogCaptureFixture, error: AdapterError, status: int, level: int
) -> None:
    caplog.set_level(logging.INFO, logger="tapehub_adapter")
    with TestClient(create_app("tapehub-akshare-adapter", ErrorAdapter(error))) as client:
        response = client.post("/internal/v1/bars", json=payload())
    assert response.status_code == status
    assert response.json()["error"]["code"] == error.code
    records = [
        record
        for record in caplog.records
        if record.getMessage().startswith("adapter request failed")
    ]
    assert len(records) == 1
    assert records[0].levelno == level


def test_adapter_error_log_includes_safe_retry_metadata(
    caplog: pytest.LogCaptureFixture,
) -> None:
    caplog.set_level(logging.INFO, logger="tapehub_adapter")
    error = ConcurrencyLimitError(
        "retry",
        details={"reason": "recycling_backoff", "retry_after": 2.5},
    )
    with TestClient(create_app("tapehub-akshare-adapter", ErrorAdapter(error))) as client:
        response = client.post("/internal/v1/bars", json=payload())
    assert response.status_code == 429
    assert "reason=recycling_backoff" in caplog.text
    assert "retry_after=2.500" in caplog.text


def test_adapter_error_log_drops_unsafe_reason_and_retry_after(
    caplog: pytest.LogCaptureFixture,
) -> None:
    caplog.set_level(logging.INFO, logger="tapehub_adapter")
    error = UpstreamError(
        "upstream failed",
        details={"reason": "token=secret", "retry_after": -1.0},
    )
    with TestClient(create_app("tapehub-akshare-adapter", ErrorAdapter(error))) as client:
        response = client.post("/internal/v1/bars", json=payload())
    assert response.status_code == 502
    assert "token=secret" not in caplog.text
    assert "retry_after=-1.000" not in caplog.text
    assert _safe_retry_after(float("nan")) == ""
    assert _safe_retry_after(float("inf")) == ""
    assert _safe_retry_after("not-a-time") == ""
    assert _safe_log_reason("adapter_not_registered") == ""
    assert _safe_log_reason("request schema validation failed") == ""
    assert (
        _safe_log_reason(Reason.REQUEST_SCHEMA_VALIDATION_FAILED)
        == "request_schema_validation_failed"
    )
    assert _safe_log_reason(Reason.RUNTIME_FATAL) == "runtime_fatal"
    assert _safe_log_reason(Reason.UPSTREAM_TIMEOUT) == "upstream_timeout"


class UnexpectedAdapter(BaseAdapter):
    def __init__(self) -> None:
        super().__init__("akshare", max_inflight=1)
        self.cancel_event: Any = None
        self.cancelled = threading.Event()

    async def fetch_bars(self, query: BarQuery, cancel_event: Any = None) -> Any:
        raise RuntimeError("https://upstream.invalid/path?api_key=must-not-leak")

    async def fetch_quote(self, query: Any, cancel_event: Any = None) -> Any:
        self.cancel_event = cancel_event
        try:
            await asyncio.sleep(60)
        except asyncio.CancelledError:
            self.cancelled.set()
            raise UpstreamError("quote request cancelled", details={"provider": "tqsdk"}) from None
        raise AssertionError("quote task was not cancelled")


def test_unexpected_error_is_not_reraised_or_logged_with_traceback(
    caplog: pytest.LogCaptureFixture,
) -> None:
    caplog.set_level(logging.INFO)
    with TestClient(create_app("tapehub-akshare-adapter", UnexpectedAdapter())) as client:
        response = client.post("/internal/v1/bars", json=payload())
    assert response.status_code == 502
    assert response.json()["error"]["code"] == "UPSTREAM_ERROR"
    assert "RuntimeError" in caplog.text
    assert "must-not-leak" not in caplog.text
    assert "Traceback" not in caplog.text


def test_validation_reason_is_a_registered_machine_identifier() -> None:
    with TestClient(create_app("tapehub-akshare-adapter", UnexpectedAdapter())) as client:
        response = client.post("/internal/v1/bars", json={})
    assert response.status_code == 422
    assert response.json()["error"]["details"]["reason"] == "request_schema_validation_failed"


def test_quotes_disconnect_cancels_adapter_task(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    async def disconnected(_: Any) -> bool:
        return True

    monkeypatch.setattr(Request, "is_disconnected", disconnected)
    adapter = UnexpectedAdapter()
    quote_payload = {
        "operation": "get_quote",
        "asset_type": "contract",
        "instrument": "CN-SHFE-CU2701",
        "variant": "tqsdk",
    }
    with TestClient(create_app("tapehub-tqsdk-adapter", adapter)) as client:
        response = client.post("/internal/v1/quotes", json=quote_payload)
    assert response.status_code == 502
    assert adapter.cancelled.is_set()
    assert adapter.cancel_event is not None and adapter.cancel_event.is_set()
