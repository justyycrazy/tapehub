"""公共 API 契约测试：探针的严格模型必须与 TapeHub 公共契约逐项一致。

只读取同仓 ``gateway/contracts/public_v1`` 的结构化请求、黄金样本与词表，不 import
TapeHub 源码，也不解析 Markdown。全部测试零外网：响应经 ``httpx.MockTransport``
由内存版 TapeHub 提供。
"""

from __future__ import annotations

import asyncio
import copy
import dataclasses
import json
import typing
from collections.abc import Callable
from datetime import datetime
from pathlib import Path
from typing import Any

import httpx
import pytest
from pydantic import ValidationError

from support import (
    FakeTapeHub,
    error_response,
    json_response,
    public_api_contract,
    public_query,
    public_request,
    public_sample,
    public_vocabulary,
    quote_payload,
)
from tapehub_probes.catalog import HealthResponse, ProviderView, load_snapshot
from tapehub_probes.executor import (
    ApiError,
    Bar,
    BarsData,
    BarsMeta,
    BarsRequest,
    BarsResponse,
    ContractViolation,
    ErrorEnvelope,
    HeartbeatFrame,
    Quote,
    QuoteData,
    QuoteFrame,
    QuoteMeta,
    QuoteRequest,
    SseDecoder,
    StatusFrame,
    StreamStatus,
    TapeHubClient,
    bars_violations,
    decode_frame,
)
from tapehub_probes.redact import SecretMasker
from tapehub_probes.schema import ASSET_TYPES, BEIJING, validate_interval

ROOT = Path(__file__).resolve().parents[2]
SAMPLE = ROOT / "tests" / "fixtures" / "catalog_sample.json"


@dataclasses.dataclass(frozen=True)
class Examples:
    health: dict[str, Any]
    bars: dict[str, Any]
    error: dict[str, Any]


@pytest.fixture(scope="module")
def contract() -> dict[str, Any]:
    return public_api_contract()


@pytest.fixture(scope="module")
def examples() -> Examples:
    return Examples(
        health=public_sample("health"),
        bars=public_sample("bars"),
        error=public_sample("error"),
    )


def contract_bars_request() -> BarsRequest:
    """公共契约请求：探针显式补充服务端可缺省的 adjust 与 variant。"""
    params = public_query("bars")
    return BarsRequest(
        provider=params["provider"],
        asset_type=params["asset_type"],
        instrument=params["instrument"],
        interval=params["interval"],
        start=datetime.fromisoformat(params["start"]),
        end=datetime.fromisoformat(params["end"]),
        adjust="qfq",
        variant="ths",
        limit=int(params["limit"]),
        offset=int(params["offset"]),
    )


def stream_request() -> QuoteRequest:
    params = public_query("stream")
    return QuoteRequest(
        provider=params["provider"],
        asset_type=params["asset_type"],
        instrument=params["instrument"],
        variant="tiingo",
    )


def call[T](
    fake: FakeTapeHub, operation: Callable[[TapeHubClient], Any], *, api_key: str | None = None
) -> T:
    """在独立事件循环中对内存版 TapeHub 执行一次操作。"""

    async def go() -> T:
        client = fake.client(api_key=api_key) if api_key else fake.client()
        try:
            return await operation(client)
        finally:
            await client.aclose()

    return asyncio.run(go())


def rejecting(status: int, code: str, message: str) -> Callable[[httpx.Request], httpx.Response]:
    def responder(request: httpx.Request) -> httpx.Response:
        return error_response(request, status, code, message)

    return responder


# ---------------------------------------------------------------------------
# 健康检查
# ---------------------------------------------------------------------------


def test_health_sample_matches_the_contract_model(examples: Examples) -> None:
    parsed = HealthResponse.model_validate(examples.health)
    assert (parsed.status, parsed.service, parsed.api_version) == ("ok", "tapehub", "v1")


def test_health_is_fetched_without_parameters_and_failure_is_not_fatal() -> None:
    fake = FakeTapeHub()
    health, note = call(fake, lambda client: client.health())
    assert health is not None and health.version and note is None
    assert [(r.method, r.url.path) for r in fake.requests] == [("GET", "/health")]

    broken = FakeTapeHub(health={"oops": True})
    health, note = call(broken, lambda client: client.health())
    assert health is None and note is not None and "CONTRACT_VIOLATION" in note


# ---------------------------------------------------------------------------
# 历史 K 线
# ---------------------------------------------------------------------------


def test_bars_sample_matches_the_strict_response_model(examples: Examples) -> None:
    parsed = BarsResponse.model_validate(examples.bars)
    assert len(parsed.data.bars) == 1
    assert set(examples.bars) == set(BarsResponse.model_fields)
    assert set(examples.bars["data"]) == set(BarsData.model_fields)
    assert set(examples.bars["meta"]) == set(BarsMeta.model_fields)
    assert set(examples.bars["data"]["bars"][0]) == set(Bar.model_fields)


def test_bars_sample_is_a_consistent_response(examples: Examples) -> None:
    """样本必须是一份自洽的响应：归属与计数校验对它不报违背。"""
    parsed = BarsResponse.model_validate(examples.bars)
    assert bars_violations(parsed, contract_bars_request()) == []


def test_bars_contract_has_no_total_field(examples: Examples) -> None:
    """公共契约不返回 total，出现即契约违背。"""
    payload = copy.deepcopy(examples.bars)
    payload["meta"]["total"] = 1000
    with pytest.raises(ValidationError):
        BarsResponse.model_validate(payload)


def test_non_finite_numbers_are_rejected_not_coerced(examples: Examples) -> None:
    """缺失、NaN、Inf 统一为 JSON null，出现 NaN 即契约违背。"""
    payload = copy.deepcopy(examples.bars)
    payload["data"]["bars"][0]["close"] = float("nan")
    text = json.dumps(payload)
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: httpx.Response(
        200,
        text=text,
        headers={"content-type": "application/json"},
        request=request,
    )
    with pytest.raises(ContractViolation):
        call(fake, lambda client: client.bars(contract_bars_request()))


def test_contract_bars_request_maps_onto_an_explicit_probe_request() -> None:
    params = public_query("bars")
    assert set(params) == {
        "provider",
        "asset_type",
        "instrument",
        "interval",
        "start",
        "end",
        "offset",
        "limit",
    }
    request = contract_bars_request()
    assert set(request.params()) == set(params) | {"adjust", "variant"}
    assert request.params()["adjust"] == "qfq" and request.params()["variant"] == "ths"


def test_contract_bars_request_round_trips_through_the_public_api() -> None:
    fake = FakeTapeHub()
    request = contract_bars_request()
    response = call(fake, lambda client: client.bars(request))
    assert response.meta.provider == response.meta.variant == "ths"
    assert fake.bars_calls() == [request.params()]


@pytest.mark.parametrize(
    "change",
    [
        {"provider": "auto"},
        {"variant": "auto"},
        {"variant": ""},
        {"start": datetime(2026, 1, 1)},
        {"start": datetime(2026, 1, 31, tzinfo=BEIJING)},
        {"limit": 0},
        {"offset": -1},
    ],
)
def test_bars_request_enforces_contract_parameter_rules(change: dict[str, Any]) -> None:
    with pytest.raises(ValueError):
        dataclasses.replace(contract_bars_request(), **change)


# ---------------------------------------------------------------------------
# 实时快照
# ---------------------------------------------------------------------------


def test_quote_request_carries_only_the_contract_parameters() -> None:
    assert set(public_query("quote")) == {"provider", "asset_type", "instrument"}
    request = QuoteRequest(
        provider="futunn", asset_type="stock", instrument="US-NASDAQ-AAPL", variant="futunn"
    )
    assert set(request.params()) == {"provider", "asset_type", "instrument", "variant"}


def test_quote_response_envelope_matches_the_contract_fields() -> None:
    assert set(QuoteData.model_fields) == {"instrument", "asset_type", "quote"}
    assert set(QuoteMeta.model_fields) == {"request_id", "provider", "variant", "received_at"}


def test_quote_missing_book_levels_are_null_not_fabricated() -> None:
    quote = Quote.model_validate(quote_payload())
    assert (quote.last_price, quote.bid_price1, quote.ask_price1) == (10.0, 9.99, 10.01)
    assert quote.bid_price5 is None and quote.ask_volume5 is None


def test_stream_quote_frame_is_isomorphic_to_the_snapshot_quote() -> None:
    frame_quote = QuoteFrame.model_fields["quote"].annotation
    snapshot_quote = QuoteData.model_fields["quote"].annotation
    assert frame_quote is snapshot_quote


# ---------------------------------------------------------------------------
# 实时快照流（SSE）
# ---------------------------------------------------------------------------


def test_contract_stream_request_reaches_the_contract_path() -> None:
    definition = public_request("stream")
    assert definition["headers"] == {"Accept": "text/event-stream"}
    params = public_query("stream")
    request = stream_request()
    fake = FakeTapeHub()

    async def collect(client: TapeHubClient) -> list[str]:
        async with client.quote_stream(request, connect_timeout=1.0) as stream:
            return [event.event async for event in stream.events()]

    assert call(fake, collect) == ["status", "quote"]
    (sent,) = fake.requests
    assert (sent.method, sent.url.path) == ("GET", definition["path"])
    assert dict(sent.url.params) == request.params()
    assert set(request.params()) == set(params) | {"variant"}
    assert sent.headers["accept"] == "text/event-stream"


def test_sse_frame_contract_matches_models(contract: dict[str, Any]) -> None:
    models: dict[str, type] = {
        "status": StatusFrame,
        "quote": QuoteFrame,
        "heartbeat": HeartbeatFrame,
    }
    definitions = contract["stream_events"]
    assert [item["event"] for item in definitions] == list(models)
    for definition in definitions:
        assert definition["fields"] == list(models[definition["event"]].model_fields)


def test_sse_status_contract_matches_stream_status() -> None:
    assert public_vocabulary()["stream_statuses"] == list(typing.get_args(StreamStatus))


def test_frame_layout_is_event_data_json_and_a_blank_line() -> None:
    decoder = SseDecoder()
    masker = SecretMasker()
    wire = (
        "event: status\n"
        'data: {"status":"subscribed","instrument":"GLOBAL-OTC-EURUSD",'
        '"asset_type":"forex","provider":"tiingo"}\n'
        "\n"
        "event: heartbeat\n"
        'data: {"type":"heartbeat","request_id":"req_1","ts":"2026-01-01T00:00:15+08:00"}\n'
        "\n"
    )
    events = []
    for line in wire.split("\n"):
        frame = decoder.feed(line)
        if frame is not None:
            events.append(decode_frame(frame[0], frame[1], masker))
    assert [(event.event, type(event.payload).__name__) for event in events] == [
        ("status", "StatusFrame"),
        ("heartbeat", "HeartbeatFrame"),
    ]


@pytest.mark.parametrize("status", list(typing.get_args(StreamStatus)))
def test_every_contract_status_value_decodes_as_a_status_frame(status: str) -> None:
    data = json.dumps(
        {
            "status": status,
            "instrument": "GLOBAL-OTC-EURUSD",
            "asset_type": "forex",
            "provider": "tiingo",
        }
    )
    event = decode_frame("status", data, SecretMasker())
    assert isinstance(event.payload, StatusFrame) and event.payload.status == status


# ---------------------------------------------------------------------------
# 错误处理
# ---------------------------------------------------------------------------


def test_error_sample_round_trips_as_an_api_error(examples: Examples) -> None:
    envelope = ErrorEnvelope.model_validate(examples.error)
    assert envelope.error.code == "UNSUPPORTED_CAPABILITY"
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: json_response(request, 422, examples.error)
    with pytest.raises(ApiError) as info:
        call(fake, lambda client: client.bars(contract_bars_request()))
    error = info.value
    assert (error.code, error.http_status, error.request_id) == (
        "UNSUPPORTED_CAPABILITY",
        422,
        examples.error["error"]["request_id"],
    )
    assert error.kind == "api" and error.details == examples.error["error"]["details"]
    assert set(error.observation()) == {
        "error_type",
        "error_code",
        "http_status",
        "message",
        "request_id",
        "details",
    }


def test_every_contract_error_code_is_handled_uniformly() -> None:
    statuses = {
        code: status
        for code, status in public_vocabulary()["error_status"].items()
        if not code.startswith("ADAPTER_")
    }
    assert len(statuses) >= 15
    for code, status in statuses.items():
        fake = FakeTapeHub()
        fake.bars_responder = rejecting(int(status), code, f"{code}（合成消息）")
        with pytest.raises(ApiError) as info:
            call(fake, lambda client: client.bars(contract_bars_request()))
        assert (info.value.code, info.value.http_status) == (code, int(status))
        assert info.value.observation()["error_type"] == "api"


def test_non_envelope_error_body_is_a_contract_violation() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: httpx.Response(
        502, text="panic: upstream crashed", request=request
    )
    with pytest.raises(ContractViolation):
        call(fake, lambda client: client.bars(contract_bars_request()))


def test_upstream_exception_text_and_credentials_do_not_pass_through() -> None:
    key = "sk-live-1234567890abcdef"
    fake = FakeTapeHub()
    fake.bars_responder = rejecting(
        502,
        "UPSTREAM_ERROR",
        f"Traceback (most recent call last): ... token=abcDEF0123456789 rejected for {key}; "
        "Authorization: Bearer qwertyuiop12345",
    )
    with pytest.raises(ApiError) as info:
        call(fake, lambda client: client.bars(contract_bars_request()), api_key=key)
    text = json.dumps(info.value.observation(), ensure_ascii=False)
    for leaked in ("abcDEF0123456789", key, "qwertyuiop12345"):
        assert leaked not in text, leaked


# ---------------------------------------------------------------------------
# 请求规范：公共契约中的 interval 示例与取值规则
# ---------------------------------------------------------------------------


def test_contract_interval_examples_are_accepted() -> None:
    examples = public_vocabulary()["interval_examples"]
    assert examples
    for code in examples:
        assert validate_interval(code) == code
    for code in ("P1Y", "P1M2D", "PT1H30M", "P2M", "P3M"):
        with pytest.raises(ValueError):
            validate_interval(code)
    assert validate_interval("PT1M") != validate_interval("P1M")
    assert validate_interval("PT1H") != validate_interval("PT60M")


# ---------------------------------------------------------------------------
# 能力目录与认证
# ---------------------------------------------------------------------------


def test_catalog_is_read_from_the_contract_endpoint_without_filters() -> None:
    filtered = public_request("capabilities_filtered")
    provider = public_request("provider_capabilities")
    assert filtered["path"] == public_request("capabilities")["path"]
    assert set(public_query("capabilities_filtered")) == {"asset_type", "interval"}
    assert provider["path"] == "/v1/providers/ths/capabilities"
    fake = FakeTapeHub()
    call(fake, lambda client: client.capabilities())
    (sent,) = fake.requests
    assert (sent.method, sent.url.path, dict(sent.url.params)) == ("GET", "/v1/capabilities", {})


def test_provider_view_exposes_the_contract_fields() -> None:
    assert set(ProviderView.model_fields) == {
        "provider",
        "enabled",
        "runtime_status",
        "contract_status",
        "default_variant",
        "capabilities",
    }


def test_sample_catalog_honours_contract_delivery_semantics() -> None:
    catalog = load_snapshot(SAMPLE)
    assert len(catalog.views) == len(catalog.ordered) > 0
    for view in catalog.ordered:
        assert set(view.default_variant) <= ASSET_TYPES, view.provider
        for capability in view.capabilities:
            if capability.data_type == "quotes":
                assert set(capability.delivery) <= {"rest", "sse"}, view.provider
                assert "sse" not in capability.delivery or "rest" in capability.delivery
            else:
                assert capability.delivery == ["rest"], view.provider


def test_api_key_travels_only_in_the_x_api_key_header() -> None:
    key = "sk-test-1234567890"
    fake = FakeTapeHub()

    async def sweep(client: TapeHubClient) -> None:
        await client.health()
        await client.capabilities()
        await client.bars(contract_bars_request())

    call(fake, sweep, api_key=key)
    assert [request.url.path for request in fake.requests] == [
        "/health",
        "/v1/capabilities",
        "/v1/market/bars",
    ]
    for request in fake.requests:
        assert request.headers["x-api-key"] == key
        assert key not in str(request.url)


def test_requests_without_api_key_carry_no_header() -> None:
    fake = FakeTapeHub()
    call(fake, lambda client: client.capabilities())
    assert "x-api-key" not in fake.requests[0].headers
