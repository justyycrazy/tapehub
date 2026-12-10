import json
from typing import Any

from fastapi.testclient import TestClient

from tapehub_adapter_common.app import create_app
from tapehub_adapter_common.base import BaseAdapter
from tapehub_adapter_common.models import BarQuery, BarsResult


class RecordingAdapter(BaseAdapter):
    def __init__(self) -> None:
        super().__init__("akshare", max_inflight=1)
        self.calls = 0

    async def fetch_bars(self, query: BarQuery, cancel_event: Any = None) -> BarsResult:
        self.calls += 1
        return BarsResult(bars=[])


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


def assert_body_rejected(response: Any, adapter: RecordingAdapter) -> None:
    assert response.status_code == 422
    error = response.json()["error"]
    assert error["code"] == "INVALID_REQUEST"
    assert error["details"]["reason"] == "request_body_too_large"
    assert error["details"]["limit"] == 64 * 1024
    assert error["request_id"] and response.headers["x-request-id"] == error["request_id"]
    assert adapter.calls == 0


def test_request_body_limit_allows_normal_request() -> None:
    adapter = RecordingAdapter()
    with TestClient(create_app("tapehub-akshare-adapter", adapter)) as client:
        response = client.post("/internal/v1/bars", json=payload())
    assert response.status_code == 200
    assert response.json()["bars"] == []
    assert adapter.calls == 1


def test_request_body_limit_rejects_declared_content_length() -> None:
    adapter = RecordingAdapter()
    body = json.dumps(payload()).encode() + b" " * (64 * 1024)
    with TestClient(create_app("tapehub-akshare-adapter", adapter)) as client:
        response = client.post(
            "/internal/v1/bars",
            content=body,
            headers={"Content-Type": "application/json"},
        )
    assert_body_rejected(response, adapter)


def test_request_body_limit_rejects_chunked_body() -> None:
    adapter = RecordingAdapter()

    def body() -> Any:
        yield json.dumps(payload()).encode()
        yield b" " * (64 * 1024)

    with TestClient(create_app("tapehub-akshare-adapter", adapter)) as client:
        response = client.post(
            "/internal/v1/bars",
            content=body(),
            headers={"Content-Type": "application/json"},
        )
    assert response.request.headers.get("content-length") is None
    assert_body_rejected(response, adapter)
