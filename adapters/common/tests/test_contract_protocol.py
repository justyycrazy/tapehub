"""adapter_v1 线上编码：产出的样本由 gateway 的严格解码对照，并固定为夹具。"""

import json
from datetime import datetime
from pathlib import Path
from types import SimpleNamespace

import contract_fixtures
import pytest
from contract_fixtures import load, store
from fastapi.testclient import TestClient

from tapehub_adapter_common.app import _error_body, create_app
from tapehub_adapter_common.base import BaseAdapter
from tapehub_adapter_common.errors import (
    ConcurrencyLimitError,
    InvalidRequestError,
    ProviderDisabledError,
    ProviderNotImplementedError,
    QuoteNotReadyError,
    UnsupportedCapabilityError,
    UpstreamError,
    UpstreamRateLimitedError,
    UpstreamTimeoutError,
)
from tapehub_adapter_common.models import (
    ADAPTER_PROTOCOL_VERSION,
    BarsResult,
    HeartbeatFrame,
    Quote,
    QuoteFrame,
    QuoteResult,
    StatusFrame,
)
from tapehub_adapter_common.registration import RegistrationResponse
from tapehub_adapter_common.stream import encode_frame

PROTOCOL = load("protocol")
ERROR_TYPES = {
    "INVALID_REQUEST": InvalidRequestError,
    "UNSUPPORTED_CAPABILITY": UnsupportedCapabilityError,
    "PROVIDER_DISABLED": ProviderDisabledError,
    "PROVIDER_NOT_IMPLEMENTED": ProviderNotImplementedError,
    "QUOTE_NOT_READY": QuoteNotReadyError,
    "UPSTREAM_RATE_LIMITED": UpstreamRateLimitedError,
    "CONCURRENCY_LIMIT": ConcurrencyLimitError,
    "UPSTREAM_TIMEOUT": UpstreamTimeoutError,
    "UPSTREAM_ERROR": UpstreamError,
}


def frame_data(frame) -> dict:
    lines = encode_frame(frame).decode().splitlines()
    return {
        "event": lines[0].removeprefix("event: "),
        "data": json.loads(lines[1].removeprefix("data: ")),
    }


def protocol_result(session: dict) -> dict:
    """按协议样本构造注册、数据、错误与流帧的线上编码。"""
    go_registration = RegistrationResponse.model_validate(session)
    with TestClient(create_app("tapehub-akshare-adapter", BaseAdapter("akshare"))) as client:
        health = client.get("/health").json()
    errors = []
    for item in PROTOCOL["errors"]:
        error = ERROR_TYPES[item["code"]](
            "synthetic contract error",
            details={"provider": "akshare", "symbol": "CN-SSE-600000", "raw": "hidden"},
        )
        request = SimpleNamespace(state=SimpleNamespace(request_id="req_contract"))
        errors.append(
            {
                "status": error.status,
                "body": _error_body(request, error.code, error.message, error.details),
            }
        )
    quote = Quote.model_validate(PROTOCOL["quote"]["quote"])
    frames = []
    for item in PROTOCOL["frames"]:
        if item["event"] == "heartbeat":
            frames.append(frame_data(HeartbeatFrame.model_validate(item["data"])))
        else:
            frames.append(frame_data(StatusFrame.model_validate(item["data"])))
        if item["data"].get("status") == "subscribed":
            frames.append(frame_data(QuoteFrame(quote=quote)))
    return {
        "protocol_version": ADAPTER_PROTOCOL_VERSION,
        "health": health,
        "registration_request": PROTOCOL["registration"],
        "registration": RegistrationResponse.model_validate(
            PROTOCOL["registration_response"]
        ).model_dump(mode="json"),
        "go_registration_accepted": go_registration.registration_id == "reg_go_contract",
        "bars": BarsResult.model_validate(PROTOCOL["bars"]).model_dump(mode="json"),
        "quote": QuoteResult(quote=quote).model_dump(mode="json"),
        "errors": errors,
        "frames": frames,
    }


def test_protocol_result_matches_fixture() -> None:
    session = load("registration_session")["adapter_session"]
    actual = protocol_result(session)
    store("protocol_result", actual)
    expected = load("protocol_result")
    # /health 的 timestamp 取自响应时刻，只要求带时区。
    for document in (actual, expected):
        stamp = datetime.fromisoformat(document["health"].pop("timestamp"))
        assert stamp.tzinfo is not None
    assert actual == expected
    assert actual["go_registration_accepted"] is True


def test_store_refuses_update_in_ci(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    """CI 中残留的 UPDATE_GOLDEN 不能把夹具比较变成回写。"""
    monkeypatch.setattr(contract_fixtures, "GOLDEN", tmp_path)
    monkeypatch.setenv("UPDATE_GOLDEN", "1")
    monkeypatch.setenv("CI", "true")
    with pytest.raises(AssertionError, match="CI"):
        store("never_written", {"ok": True})
    assert list(tmp_path.iterdir()) == []
