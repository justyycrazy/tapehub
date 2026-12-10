import asyncio
import time
from typing import Any

import fake_runtime as fake_rt
import pytest

from tapehub_adapter_common.errors import (
    ConcurrencyLimitError,
    InvalidRequestError,
    UpstreamTimeoutError,
)
from tapehub_adapter_common.models import QuoteQuery
from tapehub_adapter_tqsdk.adapter import TqsdkAdapter
from tapehub_adapter_tqsdk.runtime import (
    _REBUILD_BACKOFF_SECONDS,
    SUBSCRIPTION_FAILED,
    RuntimeStatus,
    TqSdkRuntime,
)


def kwargs(symbol: str) -> dict[str, Any]:
    return {
        "symbol": symbol,
        "duration_seconds": 86400,
        "data_length": 5000,
        "adj_type": None,
    }


async def wait_until(predicate: Any, timeout: float = 3.0) -> None:
    deadline = time.monotonic() + timeout
    while not predicate():
        if time.monotonic() >= deadline:
            raise AssertionError("condition was not satisfied before timeout")
        await asyncio.sleep(0.01)


class NonexistentInstrumentTqApi(fake_rt.FakeTqApi):
    invalid_symbol = "SHFE.cu9912"

    def __init__(self, *args: Any, **kwargs: Any) -> None:
        super().__init__(*args, **kwargs)
        self.error_pending = False
        self.ensure_calls: list[str] = []

    async def _ensure_symbol_async(self, symbol: str) -> None:
        self.ensure_calls.append(symbol)
        if symbol == self.invalid_symbol:
            self.error_pending = True
            await asyncio.Event().wait()

    def get_quote(self, symbol: str) -> fake_rt.FakeQuote:
        if symbol != self.invalid_symbol:
            return super().get_quote(symbol)
        self.quote_calls.append(symbol)
        self.error_pending = True
        if symbol not in self.quotes:
            self.quotes[symbol] = fake_rt.FakeQuote({"datetime": "", "last_price": float("nan")})
            self.quote_due[symbol] = 1_000_000
        return self.quotes[symbol]

    def wait_update(self, deadline: float | None = None) -> bool:
        if self.error_pending:
            self.error_pending = False
            raise RuntimeError(
                f"查询合约服务报错 contains non-existent instrument: {self.invalid_symbol}"
            )
        return super().wait_update(deadline)


def test_nonexistent_kline_fails_fast_and_recovers_active_stream(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    module = fake_rt.install(monkeypatch)
    module.TqApi = NonexistentInstrumentTqApi
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", construct_timeout=1, fetch_timeout=1)
    runtime.start()
    valid = "SHFE.cu2701"
    received: list[str] = []
    try:
        runtime.add_stream_listener(valid, lambda kind, _symbol, _snapshot: received.append(kind))
        runtime.subscribe(valid)
        asyncio.run(wait_until(lambda: runtime.latest(valid) is not None))
        started = time.monotonic()
        with pytest.raises(InvalidRequestError) as caught:
            asyncio.run(runtime.fetch_async(kwargs(NonexistentInstrumentTqApi.invalid_symbol)))
        assert time.monotonic() - started < 2
        assert not isinstance(caught.value, UpstreamTimeoutError)
        assert caught.value.status == 422
        assert caught.value.details["reason"] == "instrument_not_found"
        asyncio.run(wait_until(lambda: runtime.generation >= 2))
        assert asyncio.run(runtime.fetch_async(kwargs(valid)))
        asyncio.run(wait_until(lambda: received.count("subscribed") >= 2))
        generation = runtime.generation
        with pytest.raises(InvalidRequestError):
            asyncio.run(runtime.fetch_async(kwargs(NonexistentInstrumentTqApi.invalid_symbol)))
        assert runtime.generation == generation
        assert "recycling" in received
        assert runtime.status is RuntimeStatus.READY
        invalid = NonexistentInstrumentTqApi.invalid_symbol
        calls = sum(api.ensure_calls.count(invalid) for api in NonexistentInstrumentTqApi.instances)
        assert calls == 1
    finally:
        runtime.shutdown()


def test_nonexistent_stream_is_failed_and_not_replayed(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    module = fake_rt.install(monkeypatch)
    module.TqApi = NonexistentInstrumentTqApi
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", construct_timeout=1)
    runtime.start()
    invalid = NonexistentInstrumentTqApi.invalid_symbol
    received: list[str] = []
    try:
        remove = runtime.add_stream_listener(
            invalid, lambda kind, _symbol, _snapshot: received.append(kind)
        )
        runtime.subscribe(invalid)
        asyncio.run(wait_until(lambda: SUBSCRIPTION_FAILED in received))
        remove()
        asyncio.run(wait_until(lambda: runtime.generation >= 2))
        assert invalid not in runtime._sub_refs
        calls = sum(api.quote_calls.count(invalid) for api in NonexistentInstrumentTqApi.instances)
        assert calls == 1
        valid = "SHFE.cu2701"
        runtime.subscribe(valid)
        asyncio.run(wait_until(lambda: runtime.latest(valid) is not None))
    finally:
        runtime.shutdown()


def test_cached_nonexistent_stream_precedes_backoff_rejection(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    fake_rt.install(monkeypatch)
    service = TqsdkAdapter(auth_user="u", auth_password="p", construct_timeout=1)

    async def scenario() -> None:
        runtime = await service._ensure_runtime(("u", "p"))
        invalid = NonexistentInstrumentTqApi.invalid_symbol
        with runtime._lock:
            runtime._remember_nonexistent_locked(invalid)
            runtime._generation_active = False
        with pytest.raises(InvalidRequestError) as caught:
            await service.open_quote_stream(
                QuoteQuery(
                    operation="get_quote",
                    asset_type="contract",
                    instrument="CN-SHFE-CU9912",
                    variant="tqsdk",
                )
            )
        assert caught.value.status == 422
        assert caught.value.details["reason"] == "instrument_not_found"
        assert invalid not in runtime._sub_refs

    try:
        asyncio.run(scenario())
    finally:
        service.shutdown()


class CacheMissTqApi(fake_rt.FakeTqApi):
    def __init__(self, *args: Any, **kwargs: Any) -> None:
        super().__init__(*args, **kwargs)
        self._data: dict[str, dict[str, dict[str, float]]] = {"quotes": {}}
        self.ensure_calls: list[str] = []

    async def _ensure_symbol_async(self, symbol: str) -> None:
        self.ensure_calls.append(symbol)
        self._data["quotes"][symbol] = {"price_tick": 0.1}


def test_valid_symbol_is_loaded_instead_of_rejected_for_missing_price_tick() -> None:
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    symbol = "SHFE.cu2701"
    with runtime._lock:
        runtime._generation_active = True
        runtime._set_status_locked(RuntimeStatus.RECYCLING)
    pending = runtime.fetch(kwargs(symbol))
    api = CacheMissTqApi()
    asyncio.run(runtime._fetch_coro(api, kwargs(symbol), pending))
    assert pending.result()
    assert api.ensure_calls == [symbol]
    assert api._data["quotes"][symbol]["price_tick"] > 0
    runtime.shutdown(timeout=0)


def test_quiet_subscription_does_not_recycle_without_an_error(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    fake_rt.install(monkeypatch)
    fake_rt.FakeTqApi.quote_first_packet_ticks = 100_000
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", construct_timeout=1)
    runtime.start()
    try:
        runtime.subscribe("SHFE.cu2701")
        time.sleep(0.1)
        assert runtime.generation == 1
        assert runtime.status is RuntimeStatus.READY
    finally:
        runtime.shutdown()


def test_kline_threshold_recycle_recovers_active_stream(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    fake_rt.install(monkeypatch)
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._KLINE_RECYCLE_MIN_INTERVAL_SECONDS", 0.0)
    runtime = TqSdkRuntime(
        auth_user="u", auth_password="p", construct_timeout=1, kline_series_limit=2
    )
    runtime.start()
    valid = "SHFE.cu2701"
    received: list[str] = []
    try:
        runtime.add_stream_listener(valid, lambda kind, _symbol, _snapshot: received.append(kind))
        runtime.subscribe(valid)
        asyncio.run(wait_until(lambda: received.count("subscribed") == 1))

        async def exercise() -> None:
            for index in range(7):
                assert await runtime.fetch_async(kwargs(f"SHFE.cu{index}"))

        asyncio.run(exercise())
        asyncio.run(wait_until(lambda: runtime.generation >= 2))
        asyncio.run(wait_until(lambda: received.count("subscribed") >= 2))
        asyncio.run(wait_until(lambda: runtime.status is RuntimeStatus.READY))
        assert "recycling" in received
    finally:
        runtime.shutdown()


def test_nonexistent_snapshot_fails_fast_and_uses_cache(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    module = fake_rt.install(monkeypatch)
    module.TqApi = NonexistentInstrumentTqApi
    service = TqsdkAdapter(
        auth_user="u", auth_password="p", construct_timeout=1, first_snapshot_timeout=5
    )

    async def scenario() -> None:
        await service._ensure_runtime(("u", "p"))
        query = QuoteQuery(
            operation="get_quote",
            asset_type="contract",
            instrument="CN-SHFE-CU9912",
            variant="tqsdk",
        )
        started = time.monotonic()
        with pytest.raises(InvalidRequestError) as caught:
            await service.fetch_quote(query)
        assert time.monotonic() - started < 3
        assert caught.value.status == 422
        calls = sum(
            api.quote_calls.count(NonexistentInstrumentTqApi.invalid_symbol)
            for api in NonexistentInstrumentTqApi.instances
        )
        assert calls == 1
        started = time.monotonic()
        with pytest.raises(InvalidRequestError):
            await service.fetch_quote(query)
        assert time.monotonic() - started < 0.5
        calls = sum(
            api.quote_calls.count(NonexistentInstrumentTqApi.invalid_symbol)
            for api in NonexistentInstrumentTqApi.instances
        )
        assert calls == 1

    try:
        asyncio.run(scenario())
    finally:
        service.shutdown()


class BlockingSymbolsTqApi(NonexistentInstrumentTqApi):
    async def _ensure_symbol_async(self, symbol: str) -> None:
        self.ensure_calls.append(symbol)
        if symbol == self.invalid_symbol:
            self.error_pending = True
        await asyncio.Event().wait()


def test_nonexistent_marks_only_matching_concurrent_request(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    module = fake_rt.install(monkeypatch)
    module.TqApi = BlockingSymbolsTqApi
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", construct_timeout=1)
    runtime.start()
    try:

        async def scenario() -> list[Exception]:
            return await asyncio.gather(
                runtime.fetch_async(kwargs(BlockingSymbolsTqApi.invalid_symbol)),
                runtime.fetch_async(kwargs("SHFE.cu2701")),
                return_exceptions=True,
            )

        invalid, valid = asyncio.run(scenario())
        assert isinstance(invalid, InvalidRequestError)
        assert isinstance(valid, ConcurrencyLimitError)
        assert valid.details["reason"] == "recycling_backoff"
        assert valid.details["retry_after"] > 0
    finally:
        runtime.shutdown()


def test_nonexistent_cache_is_bounded_and_expires(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._NONEXISTENT_CACHE_TTL_SECONDS", 1)
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._NONEXISTENT_CACHE_LIMIT", 2)
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    with runtime._lock:
        runtime._remember_nonexistent_locked("SHFE.a")
        runtime._remember_nonexistent_locked("SHFE.b")
        runtime._remember_nonexistent_locked("SHFE.c")
    assert set(runtime._nonexistent_symbols) == {"SHFE.b", "SHFE.c"}
    assert runtime.subscription_error("SHFE.a") is None
    runtime._nonexistent_symbols["SHFE.b"] = time.monotonic() - 2
    assert runtime.subscription_error("SHFE.b") is None
    assert runtime.subscription_error("SHFE.c") is not None
    runtime.shutdown(timeout=0)


def test_nonexistent_backoff_is_bounded_and_separate_from_normal_recycle(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._NONEXISTENT_BACKOFF_INITIAL_SECONDS", 0.01)
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._NONEXISTENT_BACKOFF_CAP_SECONDS", 0.02)
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._NONEXISTENT_STABLE_RESET_SECONDS", 60)
    clock = [0.0]
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime.time.monotonic", lambda: clock[0])
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    reason = "non-existent instrument query: SHFE.cu9912"
    runtime._mark_generation_ready()
    for expected in (0.01, 0.02, 0.02, 0.02):
        assert runtime._reset_backoff(reason) == expected
        clock[0] += expected + 0.01
        runtime._mark_generation_ready()
    assert runtime._reset_backoff("kline series cache recycle") == _REBUILD_BACKOFF_SECONDS
    clock[0] += 61
    assert runtime._reset_backoff(reason) == 0.01
    runtime.shutdown(timeout=0)


def test_backoff_rejects_new_requests_until_generation_ready(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    module = fake_rt.install(monkeypatch)
    module.TqApi = NonexistentInstrumentTqApi
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._NONEXISTENT_BACKOFF_INITIAL_SECONDS", 0.1)
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._NONEXISTENT_BACKOFF_CAP_SECONDS", 0.1)
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", construct_timeout=1)
    runtime.start()
    valid = "SHFE.cu2701"
    try:

        async def scenario() -> None:
            invalid_task = asyncio.create_task(
                runtime.fetch_async(kwargs(NonexistentInstrumentTqApi.invalid_symbol))
            )
            await wait_until(lambda: not runtime._generation_active)
            assert runtime.status is RuntimeStatus.RECYCLING
            with pytest.raises(ConcurrencyLimitError) as rejected:
                runtime.subscribe(valid)
            assert rejected.value.details["reason"] == "recycling_backoff"
            assert rejected.value.details["retry_after"] >= 0
            assert valid not in runtime._sub_refs
            started = time.monotonic()
            with pytest.raises(ConcurrencyLimitError) as rejected_fetch:
                await runtime.fetch_async(kwargs(valid))
            assert time.monotonic() - started < 0.5
            assert rejected_fetch.value.details["reason"] == "recycling_backoff"
            assert runtime._inflight == 0
            with pytest.raises(InvalidRequestError):
                await invalid_task
            await wait_until(lambda: runtime._generation_active)
            rows = await runtime.fetch_async(kwargs(valid))
            assert rows

        asyncio.run(scenario())
    finally:
        runtime.shutdown()


def test_negative_cache_survives_threshold_recycle_but_clears_at_0400() -> None:
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    with runtime._lock:
        runtime._remember_nonexistent_locked("SHFE.cu9912")
    assert runtime.subscription_error("SHFE.cu9912") is not None
    runtime._reset_backoff("kline series cache recycle")
    assert runtime.subscription_error("SHFE.cu9912") is not None
    runtime._reset_backoff("cross-trading-day recycle (CN 04:00)")
    assert runtime.subscription_error("SHFE.cu9912") is None
    runtime.shutdown(timeout=0)


def test_nonexistent_retry_after_includes_fixed_build_margin(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime.time.monotonic", lambda: 100.0)
    runtime._begin_recycling(2.0, "non-existent instrument query: SHFE.cu9912")
    error = runtime._recycling_backoff_error_locked()
    assert error.details["reason"] == "recycling_backoff"
    assert error.details["retry_after"] == 3.0
    runtime._begin_recycling(2.0, "kline series cache recycle")
    error = runtime._recycling_backoff_error_locked()
    assert error.details["reason"] == "generation_rebuilding"
    assert error.details["retry_after"] == 2.0
    runtime.shutdown(timeout=0)
