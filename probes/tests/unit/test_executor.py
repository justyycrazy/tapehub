"""executor 单元测试：bars / quotes / SSE 的正常与错误路径、归属校验与请求形态。

全部经 httpx.MockTransport 走真实的 TapeHubClient 解析路径，零网络。
"""

from __future__ import annotations

import asyncio
import dataclasses
import datetime as dt
import json
from typing import Any

import httpx
import pytest

from support import (
    BASE_URL,
    DEMO_VIEW,
    HEALTH,
    HEARTBEAT,
    INSTRUMENT,
    EndlessSSE,
    at,
    bars,
    bars_payload,
    catalog_payload,
    error_payload,
    quote_frame_payload,
    quote_payload,
    quote_response_payload,
    sse_frame,
    status_frame_payload,
)
from tapehub_probes.catalog import CatalogResponse, HealthResponse
from tapehub_probes.executor import (
    MAX_SSE_FRAME_BYTES,
    ApiError,
    BarsRequest,
    BarsResponse,
    CallError,
    CallTimeout,
    ContractViolation,
    Quote,
    QuoteRequest,
    QuoteStream,
    SseDecoder,
    StreamEvent,
    TapeHubClient,
    TransportFailure,
    bars_violations,
    count_non_beijing,
    decode_frame,
    quote_field_report,
    quote_violations,
)
from tapehub_probes.redact import SecretMasker

MASKER = SecretMasker()
SSE_HEADERS = {"content-type": "text/event-stream"}
BARS = BarsRequest(
    provider="demo",
    asset_type="stock",
    instrument=INSTRUMENT,
    interval="P1D",
    start=at("2025-01-01T00:00:00+08:00"),
    end=at("2025-01-31T23:59:59.999999+08:00"),
    adjust="qfq",
    variant="demo",
    limit=500,
)
QUOTE = QuoteRequest(provider="demo", asset_type="stock", instrument=INSTRUMENT, variant="demo")
ROWS = bars(at("2025-01-02T00:00:00+08:00"), 5)


def run(coro: Any) -> Any:
    """在独立事件循环里执行协程。"""
    return asyncio.run(coro)


def recording(handler: Any) -> tuple[Any, list[httpx.Request]]:
    """包一层请求记录：返回 (新 handler, 请求列表)。"""
    seen: list[httpx.Request] = []

    def wrapper(request: httpx.Request) -> httpx.Response:
        seen.append(request)
        return handler(request)

    return wrapper, seen


def ok_bars(request: httpx.Request, **meta_changes: Any) -> httpx.Response:
    payload = bars_payload(params=request.url.params, bars=ROWS, meta=meta_changes)
    return httpx.Response(200, json=payload, request=request)


async def bars_error(handler: Any, request: BarsRequest = BARS, **client_kwargs: Any) -> CallError:
    """用给定 handler 调一次 bars，返回抛出的 CallError（没抛则让测试失败）。"""
    async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler), **client_kwargs)
    try:
        await async_client.bars(request)
    except CallError as exc:
        return exc
    finally:
        await async_client.aclose()
    raise AssertionError("期望调用抛出 CallError")


async def quotes_error(handler: Any) -> CallError:
    async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
    try:
        await async_client.quotes(QUOTE)
    except CallError as exc:
        return exc
    finally:
        await async_client.aclose()
    raise AssertionError("期望调用抛出 CallError")


def mutating_bars_handler(mutation: Any) -> Any:
    def handler(request: httpx.Request) -> httpx.Response:
        payload = bars_payload(params=request.url.params, bars=ROWS)
        mutation(payload)
        return httpx.Response(200, json=payload, request=request)

    return handler


# ---------------------------------------------------------------------------
# 请求模型
# ---------------------------------------------------------------------------


def test_bars_request_is_fully_explicit() -> None:
    params = BARS.params()
    assert (
        params["provider"] == "demo" and params["variant"] == "demo" and params["adjust"] == "qfq"
    )
    assert params["offset"] == "0" and params["limit"] == "500"
    assert params["start"] == "2025-01-01T00:00:00+08:00"
    assert params["end"] == "2025-01-31T23:59:59.999999+08:00"
    assert set(QUOTE.params()) == {"provider", "asset_type", "instrument", "variant"}


@pytest.mark.parametrize(
    "field,value", [("provider", "auto"), ("provider", ""), ("variant", "auto"), ("variant", "")]
)
def test_auto_or_empty_provider_and_variant_are_refused(field: str, value: str) -> None:
    with pytest.raises(ValueError, match="禁止 auto"):
        dataclasses.replace(BARS, **{field: value})
    with pytest.raises(ValueError, match="禁止 auto"):
        dataclasses.replace(QUOTE, **{field: value})


def test_invalid_windows_and_paging_are_refused() -> None:
    with pytest.raises(ValueError, match="时区偏移"):
        dataclasses.replace(BARS, start=dt.datetime(2025, 1, 1))
    with pytest.raises(ValueError, match="必须早于"):
        dataclasses.replace(BARS, end=BARS.start)
    with pytest.raises(ValueError):
        dataclasses.replace(BARS, limit=0)
    with pytest.raises(ValueError):
        dataclasses.replace(BARS, offset=-1)


# ---------------------------------------------------------------------------
# bars：正常路径与请求形态
# ---------------------------------------------------------------------------


def test_bars_success_parses_documented_response() -> None:
    async def scenario() -> Any:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(ok_bars))
        try:
            return await async_client.bars(BARS)
        finally:
            await async_client.aclose()

    response = run(scenario())
    assert response.meta.provider == "demo" and response.meta.variant == "demo"
    assert (
        response.meta.count == 5 and response.meta.limit == 500 and response.meta.partial is False
    )
    assert response.meta.request_id == "req_test" and response.meta.source_time is None
    assert [item.timestamp for item in response.data.bars] == [at(row["timestamp"]) for row in ROWS]
    assert response.data.bars[0].extensions is None and response.data.bars[0].close == 10.0


def test_bars_request_carries_explicit_query_and_json_accept() -> None:
    handler, seen = recording(ok_bars)

    async def scenario() -> None:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
        try:
            await async_client.bars(BARS)
        finally:
            await async_client.aclose()

    run(scenario())
    request = seen[0]
    assert request.method == "GET" and request.url.path == "/v1/market/bars"
    assert request.headers["accept"] == "application/json"
    assert dict(request.url.params) == BARS.params()


def test_api_key_travels_only_in_the_x_api_key_header() -> None:
    key = "probe-api-key-0123456789"
    handler, seen = recording(ok_bars)

    async def scenario() -> SecretMasker:
        async_client = TapeHubClient(BASE_URL, api_key=key, transport=httpx.MockTransport(handler))
        try:
            await async_client.bars(BARS)
        finally:
            await async_client.aclose()
        return async_client.masker

    masker = run(scenario())
    request = seen[0]
    assert request.headers["x-api-key"] == key
    assert key not in str(request.url) and key not in request.headers["user-agent"]
    assert masker.mask(f"leak {key} here") == "leak *** here"


def test_client_without_api_key_sends_no_header() -> None:
    handler, seen = recording(ok_bars)

    async def scenario() -> None:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
        try:
            await async_client.bars(BARS)
        finally:
            await async_client.aclose()

    run(scenario())
    assert "x-api-key" not in seen[0].headers


# ---------------------------------------------------------------------------
# bars：归属与契约校验
# ---------------------------------------------------------------------------


@pytest.mark.parametrize(
    "meta_changes,fragment",
    [
        ({"provider": "other"}, "meta.provider"),
        ({"variant": "sina"}, "meta.variant"),
        ({"offset": 1}, "meta.offset"),
        ({"limit": 100}, "meta.limit"),
        ({"count": 4}, "meta.count"),
    ],
)
def test_bars_meta_must_match_the_request(meta_changes: dict[str, Any], fragment: str) -> None:
    exc = run(bars_error(lambda request: ok_bars(request, **meta_changes)))
    assert isinstance(exc, ContractViolation) and exc.code == "CONTRACT_VIOLATION"
    assert exc.kind == "contract" and fragment in exc.message
    assert exc.request_id == "req_test"


@pytest.mark.parametrize(
    "mutation,fragment",
    [
        (lambda payload: payload["data"].update(instrument="CN-SSE-600000"), "data.instrument"),
        (lambda payload: payload["data"].update(asset_type="etf"), "data.asset_type"),
        (lambda payload: payload["data"].update(interval="P1W"), "data.interval"),
        (lambda payload: payload["data"]["bars"].reverse(), "严格升序"),
        (lambda payload: payload["data"]["bars"].append(payload["data"]["bars"][0]), "严格升序"),
        (lambda payload: payload["data"].update(extra=1), "data.extra: Extra inputs"),
        (
            lambda payload: payload["data"]["bars"][0].pop("timestamp"),
            "data.bars.0.timestamp: Field required",
        ),
    ],
)
def test_bars_body_must_match_the_contract(mutation: Any, fragment: str) -> None:
    exc = run(bars_error(mutating_bars_handler(mutation)))
    assert isinstance(exc, ContractViolation) and fragment in exc.message


def test_multiple_violations_are_all_reported() -> None:
    exc = run(bars_error(lambda request: ok_bars(request, provider="other", variant="sina")))
    assert isinstance(exc, ContractViolation)
    assert "meta.provider" in exc.message and "meta.variant" in exc.message


def test_non_finite_numbers_are_rejected_as_invalid_json() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        text = json.dumps(bars_payload(params=request.url.params, bars=ROWS)).replace(
            '"close": 10.0', '"close": NaN', 1
        )
        return httpx.Response(
            200, content=text, headers={"content-type": "application/json"}, request=request
        )

    exc = run(bars_error(handler))
    assert isinstance(exc, ContractViolation) and "不是有效 JSON" in exc.message


def test_non_beijing_timestamps_are_counted_not_rejected() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        shifted = [
            {**row, "timestamp": at(row["timestamp"]).astimezone(dt.UTC).isoformat()}
            for row in ROWS
        ]
        return httpx.Response(
            200, json=bars_payload(params=request.url.params, bars=shifted), request=request
        )

    async def scenario() -> Any:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
        try:
            return await async_client.bars(BARS)
        finally:
            await async_client.aclose()

    response = run(scenario())
    assert count_non_beijing([item.timestamp for item in response.data.bars]) == 5
    assert bars_violations(response, BARS) == []
    assert count_non_beijing([at("2025-01-01T00:00:00+08:00")]) == 0


# ---------------------------------------------------------------------------
# 统一错误处理
# ---------------------------------------------------------------------------


@pytest.mark.parametrize(
    "status,code",
    [
        (401, "UNAUTHORIZED"),
        (404, "PROVIDER_NOT_FOUND"),
        (409, "PROVIDER_DISABLED"),
        (422, "UNSUPPORTED_CAPABILITY"),
        (429, "UPSTREAM_RATE_LIMITED"),
        (504, "UPSTREAM_TIMEOUT"),
        (502, "UPSTREAM_ERROR"),
    ],
)
def test_standard_error_envelope_becomes_api_error(status: int, code: str) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        payload = error_payload(
            code, "Upstream request failed.", details={"param": "instrument", "limit": 3}
        )
        return httpx.Response(status, json=payload, request=request)

    exc = run(bars_error(handler))
    assert isinstance(exc, ApiError)
    assert exc.code == code and exc.http_status == status and exc.request_id == "req_test"
    assert exc.observation() == {
        "error_type": "api",
        "error_code": code,
        "http_status": status,
        "message": "Upstream request failed.",
        "request_id": "req_test",
        "details": {"param": "instrument", "limit": 3},
    }
    json.dumps(exc.observation(), allow_nan=False)


def test_error_details_are_redacted_and_flattened() -> None:
    secret = "sk-secret-0123456789"

    def handler(request: httpx.Request) -> httpx.Response:
        payload = error_payload(
            "UPSTREAM_ERROR",
            f"failed with token={secret}",
            details={"nested": {"a": 1}, "token": secret, "n": 1.5},
        )
        return httpx.Response(502, json=payload, request=request)

    exc = run(bars_error(handler))
    assert secret not in json.dumps(exc.observation())
    assert exc.details == {"nested": "<dict>", "token": "***", "n": 1.5}
    assert "token=***" in exc.message


@pytest.mark.parametrize(
    "status,content_type,body",
    [
        (502, "text/html", "<html>bad gateway</html>"),
        (500, "application/json", '{"error": "nope"}'),
        (404, "application/json", "[]"),
        (302, "text/plain", ""),
    ],
)
def test_non_envelope_failures_are_contract_violations(
    status: int, content_type: str, body: str
) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(
            status, content=body, headers={"content-type": content_type}, request=request
        )

    exc = run(bars_error(handler))
    assert isinstance(exc, ContractViolation) and exc.http_status == status
    assert "标准错误 envelope" in exc.message


def test_redirects_are_not_followed() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.path == "/v1/market/bars":
            return httpx.Response(
                302, headers={"location": "http://elsewhere.test/x"}, request=request
            )
        raise AssertionError(f"不应跟随重定向到 {request.url}")

    exc = run(bars_error(handler))
    assert isinstance(exc, ContractViolation) and exc.http_status == 302


def test_invalid_json_on_http_200_is_a_contract_violation() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(
            200, content="{not json", headers={"content-type": "application/json"}, request=request
        )

    exc = run(bars_error(handler))
    assert isinstance(exc, ContractViolation) and "不是有效 JSON" in exc.message


def test_timeout_maps_to_call_timeout() -> None:
    async def handler(request: httpx.Request) -> httpx.Response:
        await asyncio.sleep(0.4)
        return ok_bars(request)

    exc = run(bars_error(handler, timeout=0.05))
    assert isinstance(exc, CallTimeout) and exc.kind == "timeout" and exc.code == "TIMEOUT"


def test_transport_failure_maps_to_transport_failure() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        raise httpx.ConnectError("connection refused", request=request)

    exc = run(bars_error(handler))
    assert isinstance(exc, TransportFailure) and exc.kind == "transport"
    assert "ConnectError" in exc.message and exc.http_status is None


def test_cancellation_propagates_and_is_not_swallowed() -> None:
    started = asyncio.Event()

    async def handler(request: httpx.Request) -> httpx.Response:
        started.set()
        await asyncio.sleep(5)
        return ok_bars(request)

    async def scenario() -> None:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
        task = asyncio.create_task(async_client.bars(BARS))
        await started.wait()
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
        await async_client.aclose()

    run(scenario())


# ---------------------------------------------------------------------------
# quotes
# ---------------------------------------------------------------------------


def test_quotes_success_and_request_shape() -> None:
    handler, seen = recording(
        lambda request: httpx.Response(
            200, json=quote_response_payload(request.url.params, quote_payload()), request=request
        )
    )

    async def scenario() -> Any:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
        try:
            return await async_client.quotes(QUOTE)
        finally:
            await async_client.aclose()

    response = run(scenario())
    assert response.data.quote.last_price == 10.0 and response.data.quote.bid_price5 is None
    assert response.meta.provider == "demo" and response.meta.variant == "demo"
    assert response.meta.received_at.tzinfo is not None
    assert seen[0].url.path == "/v1/market/quotes" and dict(seen[0].url.params) == QUOTE.params()


@pytest.mark.parametrize(
    "field,value",
    [
        ("provider", "other"),
        ("variant", "tencent"),
        ("instrument", "CN-SSE-600000"),
        ("asset_type", "etf"),
    ],
)
def test_quote_attribution_must_match_the_request(field: str, value: str) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        payload = quote_response_payload(request.url.params, quote_payload())
        section = payload["meta"] if field in ("provider", "variant") else payload["data"]
        section[field] = value
        return httpx.Response(200, json=payload, request=request)

    exc = run(quotes_error(handler))
    assert isinstance(exc, ContractViolation) and field in exc.message
    assert (
        quote_violations(
            QUOTE, provider="demo", variant="demo", instrument=INSTRUMENT, asset_type="stock"
        )
        == []
    )


def test_quote_with_unknown_field_is_rejected() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        payload = quote_response_payload(request.url.params, {**quote_payload(), "settle": 1.0})
        return httpx.Response(200, json=payload, request=request)

    assert isinstance(run(quotes_error(handler)), ContractViolation)


def test_quote_field_report_lists_names_not_values() -> None:
    quote = Quote.model_validate({**quote_payload(), "timestamp": "2025-01-01T00:00:00Z"})
    report = quote_field_report(quote, ["timestamp", "last_price"])
    assert report == {
        "populated_fields": ["timestamp", "last_price", "bid_price1", "ask_price1", "volume"],
        "undeclared_populated_fields": ["bid_price1", "ask_price1", "volume"],
        "non_beijing_timestamp": True,
    }
    assert "10.0" not in json.dumps(report)
    empty = Quote.model_validate(
        {**quote_payload(last_price=None, bid_price1=None, ask_price1=None, volume=None)}
    )
    assert quote_field_report(empty, [])["populated_fields"] == ["timestamp"]


# ---------------------------------------------------------------------------
# /health 与能力目录
# ---------------------------------------------------------------------------


def test_health_and_capabilities_are_parsed() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        payload = HEALTH if request.url.path == "/health" else catalog_payload(DEMO_VIEW)
        return httpx.Response(200, json=payload, request=request)

    async def scenario() -> tuple[Any, Any, Any]:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
        try:
            health, note = await async_client.health()
            return health, note, await async_client.capabilities()
        finally:
            await async_client.aclose()

    health, note, catalog = run(scenario())
    assert isinstance(health, HealthResponse) and health.version == "test-version" and note is None
    assert isinstance(catalog, CatalogResponse) and catalog.data[0].provider == "demo"


def test_health_failure_is_reported_but_not_fatal() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(
            404, json=error_payload("NOT_FOUND", "Resource not found."), request=request
        )

    async def scenario() -> tuple[Any, Any]:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
        try:
            return await async_client.health()
        finally:
            await async_client.aclose()

    health, note = run(scenario())
    assert health is None and note is not None
    assert "/health 不可用" in note and "NOT_FOUND" in note


def test_capabilities_failure_propagates_as_api_error() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(
            401,
            json=error_payload("UNAUTHORIZED", "API key is missing or invalid."),
            request=request,
        )

    async def scenario() -> CallError:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
        try:
            await async_client.capabilities()
        except CallError as exc:
            return exc
        finally:
            await async_client.aclose()
        raise AssertionError("期望调用抛出 ApiError")

    assert isinstance(run(scenario()), ApiError)


# ---------------------------------------------------------------------------
# SSE 解码
# ---------------------------------------------------------------------------


def test_sse_decoder_frames_comments_and_multiline_data() -> None:
    decoder = SseDecoder()
    assert decoder.feed("event: quote") is None
    assert decoder.feed('data: {"a":') is None
    assert decoder.feed("data: 1}") is None
    assert decoder.feed(": keep-alive comment") is None
    assert decoder.feed("") == ("quote", '{"a":\n1}')
    assert decoder.feed("") is None
    # SSE 规范：事件在空行处分发；没有 event 行时事件名为 message
    assert decoder.feed("data: no-event") is None
    assert decoder.feed("") == ("message", "no-event")
    assert decoder.feed("event: status") is None
    assert decoder.feed("data") is None
    assert decoder.feed("") == ("status", "")


def test_decode_frame_accepts_documented_events() -> None:
    params = QUOTE.params()
    status = decode_frame("status", json.dumps(status_frame_payload(params)), MASKER)
    quote = decode_frame("quote", json.dumps(quote_frame_payload(params)), MASKER)
    heartbeat = decode_frame("heartbeat", json.dumps(HEARTBEAT), MASKER)
    assert status.event == "status" and status.payload.status == "subscribed"
    assert quote.event == "quote" and quote.payload.quote.last_price == 10.0
    assert quote.payload.variant == "demo" and quote.payload.provider == "demo"
    assert heartbeat.event == "heartbeat" and heartbeat.payload.type == "heartbeat"


@pytest.mark.parametrize(
    "event,data,fragment",
    [
        ("tick", "{}", "未知 SSE 事件类型"),
        ("status", "{not json", "不是有效 JSON"),
        ("status", '{"status": "reconnected"}', "StatusFrame"),
        ("quote", '{"instrument": "x"}', "QuoteFrame"),
        ("heartbeat", '{"type": "ping"}', "HeartbeatFrame"),
    ],
)
def test_decode_frame_rejects_contract_violations(event: str, data: str, fragment: str) -> None:
    with pytest.raises(ContractViolation) as excinfo:
        decode_frame(event, data, MASKER)
    assert fragment in excinfo.value.message


def finite_stream(request: httpx.Request) -> httpx.Response:
    params = request.url.params
    content = (
        sse_frame("status", status_frame_payload(params))
        + sse_frame("quote", quote_frame_payload(params))
        + sse_frame("heartbeat", HEARTBEAT)
    )
    return httpx.Response(200, headers=SSE_HEADERS, content=content, request=request)


async def stream_error(handler: Any, *, connect_timeout: float = 1.0) -> CallError:
    async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
    stream = async_client.quote_stream(QUOTE, connect_timeout=connect_timeout)
    try:
        await stream.__aenter__()
    except CallError as exc:
        assert stream.released, "建流失败后也必须完成释放"
        return exc
    finally:
        await async_client.aclose()
    raise AssertionError("期望建流抛出 CallError")


# ---------------------------------------------------------------------------
# SSE 流
# ---------------------------------------------------------------------------


def test_quote_stream_success_path() -> None:
    handler, seen = recording(finite_stream)

    async def scenario() -> Any:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
        stream = async_client.quote_stream(QUOTE, connect_timeout=1.0)
        async with stream:
            events = [(event.event, event.payload) async for event in stream.events()]
        await async_client.aclose()
        return events, stream

    events, stream = run(scenario())
    assert [name for name, _payload in events] == ["status", "quote", "heartbeat"]
    assert stream.status == 200 and stream.released and stream.eof
    assert stream.release_error is None
    request = seen[0]
    assert request.url.path == "/v1/market/quotes/stream"
    assert request.headers["accept"] == "text/event-stream"
    assert dict(request.url.params) == QUOTE.params()


def test_quote_stream_surfaces_non_subscribed_first_status() -> None:
    """执行器只负责解码：首个业务状态不是 subscribed 时原样产出，由 runner 判定失败。"""

    def handler(request: httpx.Request) -> httpx.Response:
        content = sse_frame(
            "status", status_frame_payload(request.url.params, "upstream_disconnected")
        )
        return httpx.Response(200, headers=SSE_HEADERS, content=content, request=request)

    async def scenario() -> list[str]:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
        async with async_client.quote_stream(QUOTE, connect_timeout=1.0) as stream:
            names = [event.event async for event in stream.events()]
        await async_client.aclose()
        return names

    assert run(scenario()) == ["status"]


def test_quote_stream_non_200_is_an_api_error() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        payload = error_payload(
            "UNSUPPORTED_CAPABILITY", "Provider does not implement quote streaming."
        )
        return httpx.Response(422, json=payload, request=request)

    exc = run(stream_error(handler))
    assert isinstance(exc, ApiError) and exc.code == "UNSUPPORTED_CAPABILITY"


def test_quote_stream_non_200_body_read_has_deadline() -> None:
    endless = EndlessSSE(interval=0.01)

    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(502, stream=endless, request=request)

    async def guarded() -> CallError:
        async with asyncio.timeout(1.0):
            return await stream_error(handler, connect_timeout=0.05)

    exc = run(guarded())
    assert isinstance(exc, CallTimeout) and "错误响应读取超时" in exc.message
    assert endless.closed is True


def test_quote_stream_requires_event_stream_content_type() -> None:
    exc = run(stream_error(lambda request: httpx.Response(200, json={"data": {}}, request=request)))
    assert isinstance(exc, ContractViolation) and "text/event-stream" in exc.message


def test_quote_stream_connect_timeout_and_transport_failure() -> None:
    async def slow(request: httpx.Request) -> httpx.Response:
        await asyncio.sleep(0.3)
        return httpx.Response(200, headers=SSE_HEADERS, content=b"", request=request)

    def refused(request: httpx.Request) -> httpx.Response:
        raise httpx.ConnectError("refused", request=request)

    timeout = run(stream_error(slow, connect_timeout=0.05))
    failure = run(stream_error(refused))
    assert isinstance(timeout, CallTimeout) and "SSE 建连超时" in timeout.message
    assert isinstance(failure, TransportFailure)


def test_quote_stream_releases_endless_stream_on_exit() -> None:
    endless = EndlessSSE([sse_frame("status", status_frame_payload(QUOTE.params()))], interval=0.01)

    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, headers=SSE_HEADERS, stream=endless, request=request)

    async def scenario() -> tuple[str, int, bool, bool]:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
        stream = async_client.quote_stream(QUOTE, connect_timeout=1.0)
        async with stream:
            events = stream.events()
            first = (await anext(events)).event
            heartbeats = 0
            async with asyncio.timeout(1.0):
                while heartbeats < 3:
                    heartbeats += (await anext(events)).event == "heartbeat"
            await events.aclose()
        await async_client.aclose()
        return first, heartbeats, stream.released, endless.closed

    first, heartbeats, released, closed = run(scenario())
    assert (first, heartbeats, released, closed) == ("status", 3, True, True)


def test_quote_stream_is_released_when_consumer_is_cancelled() -> None:
    endless = EndlessSSE([sse_frame("status", status_frame_payload(QUOTE.params()))], interval=0.01)

    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, headers=SSE_HEADERS, stream=endless, request=request)

    async def scenario() -> tuple[bool, bool]:
        async_client = TapeHubClient(BASE_URL, transport=httpx.MockTransport(handler))
        stream = async_client.quote_stream(QUOTE, connect_timeout=1.0)

        async def consume() -> None:
            async for _event in stream.events():
                pass

        async with stream:
            task = asyncio.create_task(consume())
            await asyncio.sleep(0.05)
            task.cancel()
            with pytest.raises(asyncio.CancelledError):
                await task
        await async_client.aclose()
        return stream.released, endless.closed

    assert run(scenario()) == (True, True)


def test_bars_violations_cover_window_and_limit() -> None:
    request = dataclasses.replace(BARS, limit=1)
    outside = BarsResponse.model_validate(
        bars_payload(
            params=request.params(),
            bars=bars(at("2025-02-01T00:00:00+08:00"), 1),
        )
    )
    assert any("闭区间" in item for item in bars_violations(outside, request))
    too_many = BarsResponse.model_validate(
        bars_payload(params=request.params(), bars=bars(request.start, 2))
    )
    assert any("超过请求 limit" in item for item in bars_violations(too_many, request))


def test_stream_midway_httpx_error_becomes_transport_failure() -> None:
    async def content() -> Any:
        yield sse_frame("status", status_frame_payload(QUOTE.params()))
        raise httpx.ReadError("stream broke")

    transport = httpx.MockTransport(
        lambda request: httpx.Response(
            200,
            headers={"content-type": "text/event-stream"},
            content=content(),
            request=request,
        )
    )
    client = TapeHubClient(BASE_URL, transport=transport)

    async def scenario() -> None:
        stream = QuoteStream(client, QUOTE, connect_timeout=1)
        await stream.__aenter__()
        events = stream.events()
        first = await anext(events)
        assert first.event == "status"
        with pytest.raises(TransportFailure, match="ReadError"):
            await anext(events)
        await stream.__aexit__(None, None, None)

    run(scenario())
    run(client.aclose())


def oversized_stream_error(content: bytes) -> CallError:
    async def scenario() -> CallError:
        client = TapeHubClient(
            BASE_URL,
            transport=httpx.MockTransport(
                lambda request: httpx.Response(
                    200, headers=SSE_HEADERS, content=content, request=request
                )
            ),
        )
        stream = client.quote_stream(QUOTE, connect_timeout=1.0)
        try:
            await stream.__aenter__()
            async for _event in stream.events():
                pass
        except CallError as exc:
            return exc
        finally:
            await stream.__aexit__(None, None, None)
            await client.aclose()
        raise AssertionError("期望 SSE 大小校验抛出 CallError")

    error = run(scenario())
    return error


def test_sse_decoder_rejects_oversized_multiline_frame() -> None:
    decoder = SseDecoder()
    chunk = "x" * (MAX_SSE_FRAME_BYTES // 2 + 100)
    with pytest.raises(ContractViolation, match="大小上限"):
        decoder.feed("data: " + chunk)
        decoder.feed("data: " + chunk)


def test_quote_stream_rejects_oversized_single_line_before_decoding() -> None:
    error = oversized_stream_error(b"data: " + b"x" * (MAX_SSE_FRAME_BYTES + 1) + b"\n\n")
    assert isinstance(error, ContractViolation)
    assert "单行超过大小上限" in error.message
    assert "x" * 32 not in error.message


def test_quote_stream_rejects_oversized_accumulated_frame() -> None:
    chunk = b"x" * (MAX_SSE_FRAME_BYTES // 2 + 100)
    error = oversized_stream_error(b"event: status\ndata: " + chunk + b"\ndata: " + chunk + b"\n\n")
    assert isinstance(error, ContractViolation)
    assert "帧超过大小上限" in error.message


def test_quote_stream_accepts_cr_line_endings() -> None:
    payload = json.dumps(status_frame_payload(QUOTE.params())).encode()
    content = b"event: status\rdata: " + payload + b"\r\r"

    async def scenario() -> list[StreamEvent]:
        client = TapeHubClient(
            BASE_URL,
            transport=httpx.MockTransport(
                lambda request: httpx.Response(
                    200, headers=SSE_HEADERS, content=content, request=request
                )
            ),
        )
        try:
            async with client.quote_stream(QUOTE, connect_timeout=1.0) as stream:
                return [event async for event in stream.events()]
        finally:
            await client.aclose()

    events = run(scenario())
    assert len(events) == 1 and events[0].payload.status == "subscribed"
