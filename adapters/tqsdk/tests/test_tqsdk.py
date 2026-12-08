import asyncio
import json
import time
from collections.abc import Iterator
from typing import Any

import fake_runtime as fake_rt
import pytest
import stub_tqsdk
from fake_runtime import FakeTqApi
from fastapi.testclient import TestClient

from tapehub_adapter_common.app import create_app
from tapehub_adapter_common.errors import QuoteNotReadyError, UpstreamError
from tapehub_adapter_common.models import BarQuery, QuoteQuery
from tapehub_adapter_tqsdk import environment
from tapehub_adapter_tqsdk.adapter import TqsdkAdapter
from tapehub_adapter_tqsdk.request_mapper import build_request, quote_symbol
from tapehub_adapter_tqsdk.runtime import RuntimeStatus, TqSdkRuntime


@pytest.fixture(autouse=True)
def shutdown_runtimes(monkeypatch: pytest.MonkeyPatch) -> Iterator[None]:
    started: list[TqSdkRuntime] = []
    original = TqSdkRuntime.start

    def recording_start(self: TqSdkRuntime) -> None:
        started.append(self)
        original(self)

    monkeypatch.setattr(TqSdkRuntime, "start", recording_start)
    yield
    for runtime in started:
        runtime.shutdown()


def bars_query(**overrides: Any) -> BarQuery:
    values: dict[str, Any] = {
        "operation": "get_kline_serial",
        "asset_type": "contract",
        "instrument": "CN-SHFE-CU2701",
        "interval": "P1D",
        "start": "2026-01-01T00:00:00+08:00",
        "end": "2026-01-10T00:00:00+08:00",
        "adjust": "none",
        "variant": "tqsdk",
    }
    values.update(overrides)
    return BarQuery(**values)


def quote_query(**overrides: Any) -> QuoteQuery:
    values: dict[str, Any] = {
        "operation": "get_quote",
        "asset_type": "contract",
        "instrument": "CN-SHFE-AU2612",
        "variant": "tqsdk",
    }
    values.update(overrides)
    return QuoteQuery(**values)


def adapter(**overrides: Any) -> TqsdkAdapter:
    values: dict[str, Any] = {
        "auth_user": "user@example.com",
        "auth_password": "secret",
        "conn_mode": "shared",
        "construct_timeout": 2.0,
    }
    values.update(overrides)
    return TqsdkAdapter(**values)


def test_unspecified_options_fall_back_to_declared_defaults() -> None:
    """构造函数不另存默认值：未显式给出的参数一律取 environment.py 的声明。"""
    service = TqsdkAdapter()
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")

    assert service._conn_mode == environment.CONN_MODE.default
    assert service._max_inflight == runtime._max_inflight
    assert service._max_inflight == environment.MAX_INFLIGHT_FETCH.default
    assert service._first_snapshot_timeout == environment.FIRST_SNAPSHOT_TIMEOUT.default
    assert service._subscription_limit == runtime._subscription_limit
    assert service._subscription_limit == environment.SUBSCRIPTION_LIMIT.default
    assert service._construct_timeout == runtime._construct_timeout
    assert service._construct_timeout == environment.CONSTRUCT_TIMEOUT.default
    assert service._fetch_timeout == runtime._fetch_timeout == environment.FETCH_TIMEOUT.default
    assert service._kline_series_limit == runtime._kline_series_limit
    assert service._kline_series_limit == environment.KLINE_SERIES_LIMIT.default
    assert service._subscription_linger == runtime._subscription_linger
    assert service._subscription_linger == environment.SUBSCRIPTION_LINGER_SECONDS.default
    assert service._stream_queue_size == environment.STREAM_QUEUE_SIZE.default
    assert (service._auth_user, service._auth_password) == (
        environment.AUTH_USER.default,
        environment.AUTH_PASSWORD.default,
    )


@pytest.mark.parametrize(
    ("asset_type", "instrument", "expected"),
    [
        ("contract", "CN-SHFE-CU2701", "SHFE.cu2701"),
        ("contract", "CN-CZCE-MA2701", "CZCE.MA701"),
        ("continuous", "CN-DCE-M", "KQ.m@DCE.m"),
        ("weighted-index", "CN-CFFEX-IF", "KQ.i@CFFEX.IF"),
        ("stock", "CN-SSE-600000", "SSE.600000"),
        ("commodity-option", "CN-DCE-M2701C3500", "DCE.m2701-C-3500"),
        ("index-option", "CN-CFFEX-IO2612C4000", "CFFEX.IO2612-C-4000"),
        ("etf-option", "CN-SSE-10012437", "SSE.10012437"),
    ],
)
def test_symbol_matrix(asset_type: str, instrument: str, expected: str) -> None:
    query = bars_query(asset_type=asset_type, instrument=instrument)
    assert build_request(query)["symbol"] == expected
    assert quote_symbol(quote_query(asset_type=asset_type, instrument=instrument)) == expected


def test_per_request_bars_and_quote(monkeypatch: pytest.MonkeyPatch) -> None:
    stub = stub_tqsdk.install(monkeypatch)
    client = adapter(conn_mode="per_request")
    result = asyncio.run(client.fetch_bars(bars_query(adjust="qfq")))
    assert len(result.bars) == 2
    assert result.bars[0].amount is None
    assert result.bars[0].extensions == {"open_oi": 100000.0, "close_oi": 101000.0}
    assert stub.instances[0].calls[0]["adj_type"] == "F"
    assert stub.instances[0].closed
    quote = asyncio.run(client.fetch_quote(quote_query()))
    assert quote.quote.last_price == 848.24
    assert quote.quote.ask_price5 == 848.6
    assert quote.quote.extensions["open_interest"] == 160306
    assert stub.instances[1].closed
    assert stub.instances[0].auth.user == "user@example.com"


def test_partial_when_latest_limit_does_not_cover_start(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    stub = stub_tqsdk.install(monkeypatch)
    stub.rows = stub_tqsdk.kline_rows(["2026-01-02"] * 5000)
    result = asyncio.run(adapter(conn_mode="per_request").fetch_bars(bars_query()))
    assert result.partial is True


def test_shared_bars_quotes_and_lease_release(monkeypatch: pytest.MonkeyPatch) -> None:
    fake_rt.install(monkeypatch)
    client = adapter()
    result = asyncio.run(client.fetch_bars(bars_query()))
    assert len(result.bars) == 3
    first = asyncio.run(client.fetch_quote(quote_query()))
    second = asyncio.run(client.fetch_quote(quote_query()))
    assert first.quote.last_price == 848.24
    assert second.quote.timestamp.isoformat() == "2026-11-04T10:14:46.500000+08:00"
    assert len(FakeTqApi.instances) == 1
    assert FakeTqApi.instances[0].quote_calls == ["SHFE.au2612"]
    assert "SHFE.au2612" not in client._runtime._sub_refs
    client.shutdown()
    assert FakeTqApi.instances[0].closed


def test_quote_not_ready_releases_subscription(monkeypatch: pytest.MonkeyPatch) -> None:
    fake_rt.install(monkeypatch)
    FakeTqApi.quote_first_packet_ticks = 100_000
    client = adapter(first_snapshot_timeout=0.1)
    with pytest.raises(QuoteNotReadyError) as caught:
        asyncio.run(client.fetch_quote(quote_query()))
    assert caught.value.details["symbol"] == "SHFE.au2612"
    assert "SHFE.au2612" not in client._runtime._sub_refs
    client.shutdown()


def test_missing_credentials_managed_by_adapter() -> None:
    client = adapter(auth_user="", auth_password="")
    with TestClient(create_app("tapehub-tqsdk-adapter", client)) as http:
        assert http.get("/health").status_code == 200
        response = http.post("/internal/v1/bars", json=bars_query().model_dump(mode="json"))
        assert response.status_code == 409
        error = response.json()["error"]
        assert error["code"] == "PROVIDER_DISABLED"
        assert error["details"]["missing_credentials"] == [
            "TAPEHUB_TQSDK_AUTH_USER",
            "TAPEHUB_TQSDK_AUTH_PASSWORD",
        ]


def test_watchdog_rebuilds_runtime(monkeypatch: pytest.MonkeyPatch) -> None:
    fake_rt.install(monkeypatch)
    FakeTqApi.fail_wait_update_times = 5
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", construct_timeout=2)
    runtime.start()
    try:
        deadline = time.monotonic() + 10
        while runtime.generation < 2 and time.monotonic() < deadline:
            time.sleep(0.05)
        assert runtime.generation >= 2
        assert runtime.status is RuntimeStatus.READY
    finally:
        runtime.shutdown()


def test_dormant_subscription_recycle(monkeypatch: pytest.MonkeyPatch) -> None:
    fake_rt.install(monkeypatch)
    runtime = TqSdkRuntime(
        auth_user="u",
        auth_password="p",
        construct_timeout=2,
        subscription_limit=1,
        subscription_linger=0,
    )
    runtime.start()
    try:
        runtime.subscribe("SHFE.au2612")
        deadline = time.monotonic() + 10
        while runtime.latest("SHFE.au2612") is None and time.monotonic() < deadline:
            time.sleep(0.01)
        assert runtime.latest("SHFE.au2612") is not None
        runtime.unsubscribe("SHFE.au2612")
        deadline = time.monotonic() + 10
        while runtime.generation < 2 and time.monotonic() < deadline:
            time.sleep(0.05)
        assert runtime.generation >= 2
    finally:
        runtime.shutdown()


def test_shutdown_fails_pending_fetch(monkeypatch: pytest.MonkeyPatch) -> None:
    fake_rt.install(monkeypatch)
    fake_rt.FETCH_DELAY = 5.0
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", construct_timeout=2)
    runtime.start()
    pending = runtime.fetch({"symbol": "SLOW"})
    runtime.shutdown()
    assert pending.done()
    with pytest.raises(UpstreamError):
        pending.result()


def read_stream_until(response: Any, done: Any, limit: int = 200) -> list[dict[str, Any]]:
    frames: list[dict[str, Any]] = []
    event = None
    for line in response.iter_lines():
        if line.startswith("event: "):
            event = line.removeprefix("event: ")
        elif line.startswith("data: ") and event is not None:
            frames.append({"event": event, "data": json.loads(line.removeprefix("data: "))})
            event = None
            if done(frames):
                return frames
            if len(frames) >= limit:
                raise AssertionError("stream frame limit reached")
    return frames


def test_internal_stream_first_frames_and_disconnect(monkeypatch: pytest.MonkeyPatch) -> None:
    fake_rt.install(monkeypatch)
    FakeTqApi.quote_update_every_ticks = 1
    service = adapter(subscription_linger=0.1)
    with TestClient(
        create_app("tapehub-tqsdk-adapter", service, quote_stream_heartbeat=0.05)
    ) as http:
        with http.stream(
            "POST", "/internal/v1/quotes/stream", json=quote_query().model_dump(mode="json")
        ) as response:
            assert response.status_code == 200
            assert response.headers["content-type"].startswith("text/event-stream")
            assert response.headers["x-accel-buffering"] == "no"
            frames = read_stream_until(
                response,
                lambda items: sum(frame["event"] == "quote" for frame in items) >= 2,
            )
        business = [frame for frame in frames if frame["event"] != "heartbeat"]
        assert [frame["event"] for frame in business[:2]] == ["status", "quote"]
        assert business[0]["data"] == {"status": "subscribed"}
        quote = business[1]["data"]["quote"]
        assert quote["timestamp"] == "2026-11-04T10:14:46.500000+08:00"
        assert quote["extensions"]["open_interest"] == 160306
        assert business[2]["event"] == "quote"
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            runtime = service._runtime
            if (
                runtime is not None
                and "SHFE.au2612" not in runtime._sub_refs
                and runtime.latest("SHFE.au2612") is None
            ):
                break
            time.sleep(0.02)
        assert "SHFE.au2612" not in service._runtime._sub_refs
        assert service._runtime.latest("SHFE.au2612") is None


def test_internal_stream_heartbeat_before_first_packet(monkeypatch: pytest.MonkeyPatch) -> None:
    fake_rt.install(monkeypatch)
    FakeTqApi.quote_first_packet_ticks = 100_000
    service = adapter()
    with TestClient(
        create_app("tapehub-tqsdk-adapter", service, quote_stream_heartbeat=0.05)
    ) as http:
        with http.stream(
            "POST", "/internal/v1/quotes/stream", json=quote_query().model_dump(mode="json")
        ) as response:
            frames = read_stream_until(response, lambda items: len(items) >= 1)
        assert frames[0]["event"] == "heartbeat"
        assert frames[0]["data"]["type"] == "heartbeat"
        assert frames[0]["data"]["ts"].endswith("+08:00")


def test_internal_stream_rejects_per_request_and_missing_credentials() -> None:
    per_request = adapter(conn_mode="per_request")
    with TestClient(
        create_app("tapehub-tqsdk-adapter", per_request, quote_stream_heartbeat=1)
    ) as http:
        response = http.post(
            "/internal/v1/quotes/stream", json=quote_query().model_dump(mode="json")
        )
        assert response.status_code == 422
        assert response.json()["error"]["code"] == "UNSUPPORTED_CAPABILITY"
    missing = adapter(auth_user="", auth_password="")
    with TestClient(create_app("tapehub-tqsdk-adapter", missing, quote_stream_heartbeat=1)) as http:
        response = http.post(
            "/internal/v1/quotes/stream", json=quote_query().model_dump(mode="json")
        )
        assert response.status_code == 409
        assert response.json()["error"]["code"] == "PROVIDER_DISABLED"


def test_stream_listener_recycle_and_wait_failure(monkeypatch: pytest.MonkeyPatch) -> None:
    fake_rt.install(monkeypatch)
    runtime = TqSdkRuntime(
        auth_user="u", auth_password="p", construct_timeout=2, subscription_linger=0
    )
    monkeypatch.setattr(runtime, "_next_recycle_ts", lambda: time.time() + 0.25)
    received: list[tuple[str, dict[str, Any] | None]] = []
    runtime.start()
    try:
        runtime.add_stream_listener(
            "SHFE.au2612", lambda kind, _symbol, snapshot: received.append((kind, snapshot))
        )
        runtime.subscribe("SHFE.au2612")
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            kinds = [kind for kind, _ in received]
            if "recycling" in kinds and kinds.count("subscribed") >= 2:
                break
            time.sleep(0.02)
        kinds = [kind for kind, _ in received]
        assert "recycling" in kinds
        assert kinds.count("subscribed") >= 2
        FakeTqApi.fail_wait_update_times = 1
        deadline = time.monotonic() + 10
        while "upstream_disconnected" not in [kind for kind, _ in received]:
            assert time.monotonic() < deadline
            time.sleep(0.02)
    finally:
        runtime.shutdown()


def test_subscription_linger_reuse_and_expiry(monkeypatch: pytest.MonkeyPatch) -> None:
    fake_rt.install(monkeypatch)
    runtime = TqSdkRuntime(
        auth_user="u", auth_password="p", construct_timeout=2, subscription_linger=0.15
    )
    runtime.start()
    try:
        runtime.subscribe("SHFE.au2612")
        deadline = time.monotonic() + 10
        while runtime.latest("SHFE.au2612") is None and time.monotonic() < deadline:
            time.sleep(0.01)
        assert runtime.latest("SHFE.au2612") is not None
        runtime.unsubscribe("SHFE.au2612")
        assert runtime.latest("SHFE.au2612") is not None
        calls = list(FakeTqApi.instances[0].quote_calls)
        runtime.subscribe("SHFE.au2612")
        assert FakeTqApi.instances[0].quote_calls == calls
        runtime.unsubscribe("SHFE.au2612")
        deadline = time.monotonic() + 10
        while runtime.latest("SHFE.au2612") is not None and time.monotonic() < deadline:
            time.sleep(0.02)
        assert runtime.latest("SHFE.au2612") is None
        assert "SHFE.au2612" in runtime._dormant_quotes
    finally:
        runtime.shutdown()


def test_duplicate_subscribe_commands_start_one_sdk_subscription(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    fake_rt.install(monkeypatch)
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", construct_timeout=2)
    runtime.start()
    try:
        runtime.subscribe("SHFE.au2612")
        api = FakeTqApi.instances[0]
        runtime._handle_subscribe(api, "SHFE.au2612")
        runtime._handle_subscribe(api, "SHFE.au2612")
        deadline = time.monotonic() + 10
        while runtime.latest("SHFE.au2612") is None and time.monotonic() < deadline:
            time.sleep(0.01)
        assert runtime.latest("SHFE.au2612") is not None
        assert api.quote_calls.count("SHFE.au2612") == 1
    finally:
        runtime.shutdown()
