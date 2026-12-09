"""adapter_v1 线上编码：产出的样本由 gateway 的严格解码对照，并固定为夹具。"""

import inspect
import json
from datetime import datetime
from pathlib import Path
from types import SimpleNamespace
from typing import Any

import contract_fixtures
import pytest
from contract_fixtures import load, load_vocabulary, store
from fastapi.testclient import TestClient

from tapehub_adapter_common import app as adapter_app
from tapehub_adapter_common import registration, server
from tapehub_adapter_common.app import _error_body, create_app
from tapehub_adapter_common.base import BaseAdapter
from tapehub_adapter_common.errors import AdapterError
from tapehub_adapter_common.models import (
    ADAPTER_PROTOCOL_VERSION,
    CN_TIMEZONE,
    BarsResult,
    HeartbeatFrame,
    Quote,
    QuoteFrame,
    QuoteResult,
    StatusFrame,
    StreamStatus,
)
from tapehub_adapter_common.registration import RegistrationResponse, RegistrationSupervisor
from tapehub_adapter_common.stream import encode_frame
from tapehub_adapter_tqsdk.environment import STREAM_HEARTBEAT_SECONDS

PROTOCOL = load("protocol")
VOCABULARY = load_vocabulary()
# 按继承关系收集全部受控错误：新增异常类不必在这里登记，也逃不过与词表的比对。
ERROR_TYPES = {cls.code: cls for cls in AdapterError.__subclasses__()}


def frame_data(frame) -> dict:
    lines = encode_frame(frame).decode().splitlines()
    return {
        "event": lines[0].removeprefix("event: "),
        "data": json.loads(lines[1].removeprefix("data: ")),
    }


def protocol_result(session: dict) -> dict:
    """按协议样本构造注册、数据、错误与流帧的线上编码。"""
    go_registration = RegistrationResponse.model_validate(session)
    with TestClient(
        create_app("tapehub-akshare-adapter", BaseAdapter("akshare", max_inflight=1))
    ) as client:
        health = client.get("/health").json()
    # 健康时刻使用合成值，避免夹具随生成时间变化。
    health["timestamp"] = datetime(2026, 1, 1, tzinfo=CN_TIMEZONE).isoformat()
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


def test_controlled_errors_match_vocabulary() -> None:
    """adapter 能抛出的错误与网关接受的受控错误码是同一个集合，HTTP 状态也一致。"""
    declared = {item["code"]: item["status"] for item in VOCABULARY["errors"]}

    assert {cls.code: cls.status for cls in ERROR_TYPES.values()} == declared


def test_stream_frames_match_vocabulary() -> None:
    """帧的事件名与 data 字段、status 帧的状态取值都同词表一致。"""
    quote = Quote.model_validate(PROTOCOL["quote"]["quote"])
    samples = (
        StatusFrame(status=StreamStatus.SUBSCRIBED),
        QuoteFrame(quote=quote),
        HeartbeatFrame(ts=datetime.now(CN_TIMEZONE)),
    )
    emitted = {}
    for sample in samples:
        frame = frame_data(sample)
        emitted[frame["event"]] = set(frame["data"])
    declared = {item["event"]: set(item["data_fields"]) for item in VOCABULARY["stream_events"]}

    assert emitted == declared
    status_event = next(item for item in VOCABULARY["stream_events"] if item.get("statuses"))
    assert {status.value for status in StreamStatus} == {
        item["status"] for item in status_event["statuses"]
    }


def adapter_parameters() -> dict[str, Any]:
    """adapter 一侧实现的协议参数：取值直接读实现，不另抄一份。"""
    backoff = inspect.signature(RegistrationSupervisor.__init__).parameters
    return {
        "request_body_max": adapter_app._MAX_REQUEST_BODY_BYTES,
        "registration_backoff": backoff["initial_backoff"].default,
        "registration_backoff_max": backoff["max_backoff"].default,
        "registration_response_max": registration._MAX_RESPONSE_BYTES,
        "shutdown_prepare": adapter_app._PREPARE_SHUTDOWN_TIMEOUT,
        "shutdown_drain": server._GRACEFUL_SHUTDOWN_SECONDS,
    }


def test_protocol_parameters_match_vocabulary() -> None:
    """adapter 一侧实现的时限与上限同词表一致：词表列出的 adapter 参数一个不多、一个不少。"""
    declared = {
        item["name"]: item["value"]
        for item in VOCABULARY["parameters"]
        if item["side"] == "adapter"
    }

    assert adapter_parameters() == declared


def test_stream_heartbeat_stays_below_gateway_watchdog() -> None:
    """内部心跳间隔的允许上限必须小于网关的读看门狗，否则正常保活会被判为静默。"""
    watchdog = next(
        item["value"] for item in VOCABULARY["parameters"] if item["name"] == "stream_read_watchdog"
    )

    assert STREAM_HEARTBEAT_SECONDS.maximum < watchdog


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
