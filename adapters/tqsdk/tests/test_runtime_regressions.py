import asyncio
import logging
import threading
import time
from typing import Any

import fake_runtime as fake_rt
import pytest

from tapehub_adapter_common.errors import (
    ConcurrencyLimitError,
    UpstreamError,
    UpstreamTimeoutError,
)
from tapehub_adapter_common.models import BarQuery, QuoteQuery
from tapehub_adapter_common.reasons import Reason
from tapehub_adapter_tqsdk.adapter import TqsdkAdapter
from tapehub_adapter_tqsdk.response_mapper import to_standard_bars
from tapehub_adapter_tqsdk.runtime import SUBSCRIPTION_FAILED, RuntimeStatus, TqSdkRuntime


def kwargs(symbol: str) -> dict[str, Any]:
    return {
        "symbol": symbol,
        "duration_seconds": 86400,
        "data_length": 5000,
        "adj_type": None,
    }


def accepted_future(runtime: TqSdkRuntime, symbol: str) -> Any:
    with runtime._lock:
        runtime._generation_active = True
        runtime._set_status_locked(RuntimeStatus.RECYCLING)
    return runtime.fetch(kwargs(symbol))


def test_replacement_uses_continuous_non_ready_duration() -> None:
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    with runtime._lock:
        runtime._set_status_locked(RuntimeStatus.READY)
        runtime._set_status_locked(RuntimeStatus.RECYCLING)
    assert not runtime.replacement_due(120)
    with runtime._lock:
        runtime._non_ready_since = time.monotonic() - 121
    assert runtime.replacement_due(120)
    with runtime._lock:
        runtime._set_status_locked(RuntimeStatus.READY)
    assert not runtime.replacement_due(120)


def test_shutdown_in_recycling_fails_fetch_and_notifies_listener() -> None:
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    received: list[str] = []
    runtime.add_stream_listener(
        "SHFE.cu2701", lambda kind, _symbol, _snapshot: received.append(kind)
    )
    pending = accepted_future(runtime, "SHFE.cu2701")
    runtime.shutdown(timeout=0)
    assert runtime.status is RuntimeStatus.CLOSED
    assert received == ["upstream_disconnected"]
    with pytest.raises(UpstreamError):
        pending.result()
    assert runtime._inflight == 0


class PermissionApi:
    def __init__(self) -> None:
        self._auth = self
        self.kline_called = False

    async def _ensure_symbol_async(self, _symbol: str) -> None:
        return None

    def _has_md_grants(self, _symbol: str) -> None:
        raise PermissionError("market data permission denied")

    def get_kline_serial(self, **_kwargs: Any) -> Any:
        self.kline_called = True
        raise AssertionError("permission failure must happen before kline creation")


def test_permission_error_belongs_to_request_and_releases_slot() -> None:
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    pending = accepted_future(runtime, "SSE.600000")
    api = PermissionApi()
    asyncio.run(runtime._fetch_coro(api, kwargs("SSE.600000"), pending))
    with pytest.raises(PermissionError, match="permission denied"):
        pending.result()
    assert runtime._inflight == 0
    assert not api.kline_called
    runtime.shutdown(timeout=0)


class SlowSerial:
    def __await__(self) -> Any:
        async def wait() -> Any:
            await asyncio.sleep(10)
            return self

        return wait().__await__()


class SlowApi:
    def get_kline_serial(self, **_kwargs: Any) -> SlowSerial:
        return SlowSerial()


def test_fetch_timeout_is_504_and_releases_slot() -> None:
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", fetch_timeout=0.02)
    pending = accepted_future(runtime, "SHFE.cu2701")
    asyncio.run(runtime._fetch_coro(SlowApi(), kwargs("SHFE.cu2701"), pending))
    with pytest.raises(UpstreamTimeoutError) as caught:
        pending.result()
    assert caught.value.status == 504
    assert runtime._inflight == 0
    runtime.shutdown(timeout=0)


def test_concurrent_permission_failures_do_not_recycle_runtime(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    module = fake_rt.install(monkeypatch)

    class PermissionTqApi(fake_rt.FakeTqApi):
        async def _ensure_symbol_async(self, symbol: str) -> None:
            if symbol.startswith("SSE."):
                raise PermissionError("permission denied")

    module.TqApi = PermissionTqApi
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", construct_timeout=1)
    runtime.start()
    try:

        async def scenario() -> None:
            failures = await asyncio.gather(
                *(runtime.fetch_async(kwargs("SSE.600000")) for _ in range(3)),
                return_exceptions=True,
            )
            assert all(isinstance(item, PermissionError) for item in failures)
            rows = await runtime.fetch_async(kwargs("SHFE.cu2701"))
            assert rows

        asyncio.run(scenario())
        assert runtime.generation == 1
        assert runtime.status is RuntimeStatus.READY
        assert runtime._inflight == 0
    finally:
        runtime.shutdown()


def test_construction_failure_becomes_fatal_after_bounded_attempts(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    module = fake_rt.install(monkeypatch)

    class FailingTqApi:
        attempts = 0

        def __init__(self, **_kwargs: Any) -> None:
            type(self).attempts += 1
            raise RuntimeError("login failed")

    module.TqApi = FailingTqApi
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._REBUILD_BACKOFF_SECONDS", 0.01)
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._CONSTRUCT_BACKOFF_CAP_SECONDS", 0.02)
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", construct_timeout=1)
    runtime.start()
    deadline = time.monotonic() + 2
    while runtime.status is not RuntimeStatus.FATAL and time.monotonic() < deadline:
        time.sleep(0.01)
    assert runtime.status is RuntimeStatus.FATAL
    assert FailingTqApi.attempts == 3
    runtime.shutdown()


def test_construction_retry_backoff_exposes_retry_after(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    module = fake_rt.install(monkeypatch)

    class FlakyTqApi(fake_rt.FakeTqApi):
        attempts = 0

        def __init__(self, *args: Any, **kwargs: Any) -> None:
            type(self).attempts += 1
            if type(self).attempts == 1:
                raise RuntimeError("login failed")
            super().__init__(*args, **kwargs)

    module.TqApi = FlakyTqApi
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._REBUILD_BACKOFF_SECONDS", 0.5)
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._CONSTRUCT_BACKOFF_CAP_SECONDS", 1.0)
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", construct_timeout=1)
    runtime.start()
    try:
        with pytest.raises(ConcurrencyLimitError) as caught:
            runtime.subscribe("SHFE.cu2701")
        assert caught.value.details["reason"] == "generation_rebuilding"
        assert 0 < caught.value.details["retry_after"] <= 0.5
        deadline = time.monotonic() + 2
        while runtime.status is not RuntimeStatus.READY and time.monotonic() < deadline:
            time.sleep(0.01)
        assert runtime.status is RuntimeStatus.READY
        assert FlakyTqApi.attempts == 2
        assert asyncio.run(runtime.fetch_async(kwargs("SHFE.cu2701")))
    finally:
        runtime.shutdown()


def test_fatal_reason_is_controlled_and_logged_once(caplog: pytest.LogCaptureFixture) -> None:
    caplog.set_level(logging.ERROR, logger="tapehub_adapter_tqsdk.runtime")
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    runtime._last_error = RuntimeError("boom")
    runtime._set_status_locked(RuntimeStatus.FATAL)
    runtime._set_status_locked(RuntimeStatus.FATAL)
    with pytest.raises(UpstreamError) as caught:
        runtime.fetch(kwargs("SHFE.cu2701"))
    assert caught.value.details["reason"] is Reason.RUNTIME_FATAL
    assert caught.value.details["reason"] != "boom"
    records = [
        record
        for record in caplog.records
        if record.getMessage().startswith("tqsdk runtime became fatal")
    ]
    assert len(records) == 1
    assert records[0].levelno == logging.ERROR
    runtime.shutdown(timeout=0)


def test_kline_cache_limit_and_padding_rows(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._KLINE_RECYCLE_MIN_INTERVAL_SECONDS", 0.0)
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", kline_series_limit=1)
    api = type("Api", (), {"_requests": {"klines": {("SHFE.cu2701",): {}}}})()
    runtime._last_recycle_at = 0.0
    assert runtime._kline_series_recycle_due(api)
    valid = 1_700_000_000_000_000_000
    bars = to_standard_bars(
        [
            {"datetime": 0, "open": 0, "volume": 0},
            {"datetime": -1, "open": 0, "volume": 0},
            {"datetime": valid, "open": 1, "high": 2, "low": 0.5, "close": 1.5},
        ]
    )
    assert len(bars) == 1
    assert int(bars[0].timestamp.timestamp() * 1_000_000_000) == valid


def test_kline_recycle_never_fails_the_triggering_request(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    fake_rt.install(monkeypatch)
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._KLINE_RECYCLE_MIN_INTERVAL_SECONDS", 0.0)
    runtime = TqSdkRuntime(
        auth_user="u", auth_password="p", construct_timeout=1, kline_series_limit=2
    )
    runtime.start()
    try:

        async def scenario() -> None:
            for index in range(7):
                rows = await runtime.fetch_async(kwargs(f"SHFE.cu{index}"))
                assert rows
            deadline = time.monotonic() + 3
            while runtime.generation < 2 and time.monotonic() < deadline:
                await asyncio.sleep(0.01)
            assert runtime.generation >= 2
            assert runtime._inflight == 0

        asyncio.run(scenario())
    finally:
        runtime.shutdown()


def test_result_callback_observes_released_inflight_slot() -> None:
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    pending = accepted_future(runtime, "SHFE.cu2701")
    observed: list[int] = []
    pending.add_done_callback(lambda _future: observed.append(runtime._inflight))
    api = fake_rt.FakeTqApi()
    asyncio.run(runtime._fetch_coro(api, kwargs("SHFE.cu2701"), pending))
    assert observed == [0]
    runtime.shutdown(timeout=0)


def test_fatal_runtime_has_adapter_level_cooldown(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    module = fake_rt.install(monkeypatch)

    class AlwaysFailTqApi:
        attempts = 0

        def __init__(self, **_kwargs: Any) -> None:
            type(self).attempts += 1
            raise RuntimeError("login failed")

    module.TqApi = AlwaysFailTqApi
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._REBUILD_BACKOFF_SECONDS", 0.01)
    monkeypatch.setattr("tapehub_adapter_tqsdk.runtime._CONSTRUCT_BACKOFF_CAP_SECONDS", 0.02)
    service = TqsdkAdapter(auth_user="u", auth_password="bad", construct_timeout=1)

    async def scenario() -> None:
        runtime = await service._ensure_runtime(("u", "bad"))
        deadline = time.monotonic() + 2
        while runtime.status is not RuntimeStatus.FATAL and time.monotonic() < deadline:
            await asyncio.sleep(0.01)
        assert runtime.status is RuntimeStatus.FATAL
        with pytest.raises(UpstreamError, match="cooling down"):
            await service._ensure_runtime(("u", "bad"))
        assert AlwaysFailTqApi.attempts == 3
        service._runtime_retry_not_before = 0.0
        replacement = await service._ensure_runtime(("u", "bad"))
        assert AlwaysFailTqApi.attempts == 4
        deadline = time.monotonic() + 2
        while replacement.status is not RuntimeStatus.FATAL and time.monotonic() < deadline:
            await asyncio.sleep(0.01)
        assert replacement.status is RuntimeStatus.FATAL
        assert service._runtime is replacement
        assert AlwaysFailTqApi.attempts == 6
        with pytest.raises(UpstreamError, match="cooling down"):
            await service._ensure_runtime(("u", "bad"))
        assert AlwaysFailTqApi.attempts == 6

    asyncio.run(scenario())
    service.shutdown()


def test_cold_stream_closes_after_subscription_retries(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    module = fake_rt.install(monkeypatch)

    class FailingQuoteTqApi(fake_rt.FakeTqApi):
        def get_quote(self, _symbol: str) -> Any:
            raise RuntimeError("unknown symbol")

    module.TqApi = FailingQuoteTqApi
    service = TqsdkAdapter(auth_user="u", auth_password="p", construct_timeout=1)

    async def scenario() -> None:
        await service._ensure_runtime(("u", "p"))
        generator = await service.open_quote_stream(
            QuoteQuery(
                operation="get_quote",
                asset_type="contract",
                instrument="CN-SHFE-CU2701",
                variant="tqsdk",
            )
        )
        started = time.monotonic()
        frames = [frame async for frame in generator]
        assert len(frames) == 1
        assert frames[0].status.value == "subscription_failed"
        assert time.monotonic() - started < 3

    asyncio.run(scenario())
    service.shutdown()


def test_permission_wildcard_only_rejects_matching_subscriptions() -> None:
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    received: dict[str, list[str]] = {"SSE.600000": [], "SSE.000300": [], "SHFE.cu2701": []}
    for symbol in received:
        runtime.add_stream_listener(
            symbol,
            lambda kind, _symbol, _snapshot, target=symbol: received[target].append(kind),
        )
    with runtime._lock:
        for symbol in received:
            runtime._sub_refs[symbol] = 1
            runtime._pending_quotes.add(symbol)
    runtime._reject_permission("SSE.*")
    assert received["SSE.600000"] == [SUBSCRIPTION_FAILED]
    assert received["SSE.000300"] == [SUBSCRIPTION_FAILED]
    assert received["SHFE.cu2701"] == []
    assert set(runtime._sub_refs) == {"SHFE.cu2701"}
    assert not runtime._nonexistent_symbols
    runtime.shutdown(timeout=0)


def wait_until(predicate: Any, timeout: float = 10.0) -> None:
    """轮询到条件成立或超时；超时后由调用方的断言报告。"""
    deadline = time.monotonic() + timeout
    while not predicate() and time.monotonic() < deadline:
        time.sleep(0.01)


def test_soft_disconnect_barrier_holds_each_symbol_until_its_fresh_snapshot(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """恢复屏障按 symbol 保持：先恢复的订阅不得替尚未更新的订阅解除屏障。"""
    module = fake_rt.install(monkeypatch)
    module.TqApi = fake_rt.SelectiveFakeTqApi
    fresh, quiet = "SHFE.au2612", "SHFE.cu2701"
    received: dict[str, list[str]] = {fresh: [], quiet: []}
    runtime = TqSdkRuntime(
        auth_user="u", auth_password="p", construct_timeout=1, subscription_linger=0
    )
    runtime.start()
    try:
        for symbol in received:
            runtime.add_stream_listener(
                symbol,
                lambda kind, _symbol, _snapshot, target=symbol: received[target].append(kind),
            )
            runtime.subscribe(symbol)
        wait_until(lambda: all(kinds == ["subscribed"] for kinds in received.values()))
        assert all(kinds == ["subscribed"] for kinds in received.values())
        fake_rt.SelectiveFakeTqApi.changing = {fresh}
        wait_until(lambda: received[fresh][-1] == "quote")
        fake_rt.SelectiveFakeTqApi.armed = True
        wait_until(lambda: all("upstream_disconnected" in kinds for kinds in received.values()))
        fresh_index = received[fresh].index("upstream_disconnected")
        wait_until(lambda: len(received[fresh]) > fresh_index + 1)
        assert received[fresh][fresh_index : fresh_index + 2] == [
            "upstream_disconnected",
            "subscribed",
        ]
        # fresh 已持续恢复发 quote；尚未更新的 quiet 保持过渡态，既无 quote 也未被提前确认。
        time.sleep(0.2)
        assert received[quiet][-1] == "upstream_disconnected"
        fake_rt.SelectiveFakeTqApi.changing = {fresh, quiet}
        wait_until(lambda: received[quiet][-1] == "quote")
        quiet_index = received[quiet].index("upstream_disconnected")
        assert received[quiet][quiet_index : quiet_index + 3] == [
            "upstream_disconnected",
            "subscribed",
            "quote",
        ]
    finally:
        runtime.shutdown()


@pytest.mark.parametrize("dormant_before_disconnect", [False, True])
def test_dormant_resubscribe_waits_for_own_snapshot_after_other_symbols_recover(
    monkeypatch: pytest.MonkeyPatch, dormant_before_disconnect: bool
) -> None:
    """休眠重订的恢复屏障按 symbol 保持：其他 symbol 先恢复不得放行断连前缓存。"""
    module = fake_rt.install(monkeypatch)
    module.TqApi = fake_rt.SelectiveFakeTqApi
    quiet, other = "SHFE.au2612", "SHFE.cu2701"
    probe: list[str] = []
    resubscribed: list[tuple[str, dict[str, Any] | None]] = []
    runtime = TqSdkRuntime(
        auth_user="u", auth_password="p", construct_timeout=1, subscription_linger=0
    )
    runtime.start()
    try:
        # 另一 symbol 的监听用来观察“先恢复”；被重订的标的自身不带监听。
        runtime.add_stream_listener(other, lambda kind, _symbol, _snapshot: probe.append(kind))
        runtime.subscribe(other)
        runtime.subscribe(quiet)
        wait_until(lambda: runtime.latest(other) is not None)
        wait_until(lambda: runtime.latest(quiet) is not None)
        if dormant_before_disconnect:
            runtime.unsubscribe(quiet)
            wait_until(lambda: runtime.latest(quiet) is None)
        # 价格持续变动；恢复时只切换变更集合这一个开关，避免两次赋值之间被插拍。
        fake_rt.FakeTqApi.quote_update_every_ticks = 1
        fake_rt.SelectiveFakeTqApi.changing = {other}
        fake_rt.SelectiveFakeTqApi.armed = True
        wait_until(lambda: "upstream_disconnected" in probe)
        # other 持续更新并已恢复发 quote；quiet 自身尚无断连后的有效快照。
        wait_until(lambda: probe[-1] == "quote")
        if not dormant_before_disconnect:
            runtime.unsubscribe(quiet)
        wait_until(lambda: runtime.latest(quiet) is None)
        runtime.add_stream_listener(
            quiet, lambda kind, _symbol, snapshot: resubscribed.append((kind, snapshot))
        )
        runtime.subscribe(quiet)
        time.sleep(0.2)
        # other 的更新不构成 quiet 的恢复确认：唤醒后既不回放旧缓存，也不提前确认。
        assert resubscribed == []
        fake_rt.SelectiveFakeTqApi.changing = {other, quiet}
        wait_until(lambda: len(resubscribed) >= 2)
        assert [kind for kind, _ in resubscribed[:2]] == ["subscribed", "quote"]
        # 恢复确认携带 quiet 自身断连后的首个有效快照，而不是断连前的缓存。
        first = resubscribed[0][1]
        assert first is not None and first["last_price"] > 848.24
    finally:
        runtime.shutdown()


def test_listener_registering_after_recovery_snapshot_replays_it_once(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """恢复快照登记之后才加入的监听自行回放该快照，不再重复收到恢复广播。

    用阻塞监听把恢复广播停在“解除登记、取得监听清单”之后，确定性对齐
    “登记晚于恢复”的交错。
    """
    fake_rt.install(monkeypatch)
    runtime = TqSdkRuntime(
        auth_user="u", auth_password="p", construct_timeout=1, subscription_linger=0
    )
    blocking = threading.Event()
    entered = threading.Event()
    release = threading.Event()
    first: list[str] = []
    late: list[str] = []

    def blocking_listener(kind: str, _symbol: str, _snapshot: object) -> None:
        if kind == "subscribed" and blocking.is_set():
            blocking.clear()
            entered.set()
            release.wait(5)
        first.append(kind)

    runtime.start()
    try:
        runtime.add_stream_listener("SHFE.au2612", blocking_listener)
        runtime.subscribe("SHFE.au2612")
        wait_until(lambda: "subscribed" in first)
        fake_rt.FakeTqApi.fail_wait_update_times = 1
        wait_until(lambda: "upstream_disconnected" in first)
        blocking.set()
        fake_rt.FakeTqApi.quote_update_every_ticks = 1
        assert entered.wait(5)
        # 恢复快照已登记且监听清单已取得：此时加入的监听自行回放新快照。
        runtime.add_stream_listener("SHFE.au2612", lambda kind, _s, _snapshot: late.append(kind))
        assert late == ["subscribed"]
        release.set()
        wait_until(lambda: "quote" in late)
        assert late.count("subscribed") == 1
    finally:
        release.set()
        runtime.shutdown()


def test_wait_update_permission_fails_only_exact_subscription(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    caplog.set_level(logging.INFO)
    module = fake_rt.install(monkeypatch)

    class PermissionWaitTqApi(fake_rt.FakeTqApi):
        armed = False

        def wait_update(self, deadline: float | None = None) -> bool:
            if type(self).armed:
                type(self).armed = False
                raise RuntimeError("您的账户不支持查看 SSE.600000 的行情数据")
            return super().wait_update(deadline)

    module.TqApi = PermissionWaitTqApi
    runtime = TqSdkRuntime(auth_user="u", auth_password="p", construct_timeout=1)
    received: dict[str, list[str]] = {"SSE.600000": [], "SHFE.cu2701": []}
    runtime.start()
    try:
        for symbol in received:
            runtime.add_stream_listener(
                symbol,
                lambda kind, _symbol, _snapshot, target=symbol: received[target].append(kind),
            )
            runtime.subscribe(symbol)
        deadline = time.monotonic() + 3
        while (
            any(runtime.latest(symbol) is None for symbol in received)
            and time.monotonic() < deadline
        ):
            time.sleep(0.01)
        assert all(runtime.latest(symbol) is not None for symbol in received)
        PermissionWaitTqApi.armed = True
        while SUBSCRIPTION_FAILED not in received["SSE.600000"] and time.monotonic() < deadline:
            time.sleep(0.01)
        assert SUBSCRIPTION_FAILED in received["SSE.600000"]
        assert "upstream_disconnected" not in received["SHFE.cu2701"]
        assert "SHFE.cu2701" in runtime._sub_refs
        assert "SSE.600000" not in runtime._sub_refs
        assert runtime.generation == 1
        assert runtime.status is RuntimeStatus.READY
        assert not runtime._nonexistent_symbols
        assert "wait_update failed" not in caplog.text
        assert caplog.text.count("permission denied") == 1
    finally:
        runtime.shutdown()


def test_permission_error_wakes_pending_snapshot_and_allows_retry() -> None:
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    service = TqsdkAdapter(auth_user="u", auth_password="p", first_snapshot_timeout=5)

    async def scenario() -> None:
        pending = asyncio.create_task(service._await_snapshot(runtime, "SSE.600000"))
        await asyncio.sleep(0.05)
        runtime._reject_permission("SSE.600000")
        with pytest.raises(UpstreamError) as caught:
            await pending
        assert caught.value.status == 502
        assert caught.value.details["reason"] == Reason.PERMISSION_DENIED
        assert caught.value.details["symbol"] == "SSE.600000"
        with runtime._lock:
            runtime._set_status_locked(RuntimeStatus.READY)
            runtime._generation_active = True
        runtime.subscribe("SSE.600000")
        assert runtime.subscription_error("SSE.600000") is None

    asyncio.run(scenario())
    runtime.shutdown(timeout=0)


def test_permission_error_fails_matching_inflight_klines_without_cache() -> None:
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    with runtime._lock:
        runtime._set_status_locked(RuntimeStatus.READY)
        runtime._generation_active = True
    pending = runtime.fetch(kwargs("SSE.600000"))
    other = runtime.fetch(kwargs("SHFE.cu2701"))
    runtime._reject_permission("SSE.*")
    with pytest.raises(UpstreamError) as caught:
        pending.result()
    assert caught.value.details["reason"] == Reason.PERMISSION_DENIED
    assert not other.done()
    retry = runtime.fetch(kwargs("SSE.600000"))
    assert not retry.done()
    assert runtime.generation == 0
    assert not runtime._nonexistent_symbols
    runtime.shutdown(timeout=0)


@pytest.mark.parametrize(
    "error",
    [
        PermissionError("permission denied"),
        RuntimeError("您的账户不支持查看 SSE.600000 的行情数据"),
    ],
)
def test_adapter_maps_direct_permission_error_to_controlled_502(error: Exception) -> None:
    service = TqsdkAdapter(auth_user="u", auth_password="p", conn_mode="per_request")

    async def deny(*_args: Any, **_kwargs: Any) -> Any:
        raise error

    service.call_in_thread = deny
    query = BarQuery(
        operation="get_kline_serial",
        asset_type="stock",
        instrument="CN-SSE-600000",
        interval="P1D",
        start="2026-01-01T00:00:00+08:00",
        end="2026-01-10T00:00:00+08:00",
        adjust="none",
        variant="tqsdk",
    )
    with pytest.raises(UpstreamError) as caught:
        asyncio.run(service.fetch_bars(query))
    assert caught.value.status == 502
    assert caught.value.details["reason"] == Reason.PERMISSION_DENIED
    assert caught.value.details["symbol"] == "SSE.600000"
    service.shutdown()


def test_get_quote_permission_error_fails_snapshot_immediately(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    caplog.set_level(logging.INFO)
    module = fake_rt.install(monkeypatch)

    class PermissionQuoteTqApi(fake_rt.FakeTqApi):
        def get_quote(self, _symbol: str) -> Any:
            raise RuntimeError("您的账户不支持查看 SSE.600000 的行情数据")

    module.TqApi = PermissionQuoteTqApi
    service = TqsdkAdapter(auth_user="u", auth_password="p", construct_timeout=1)
    query = QuoteQuery(
        operation="get_quote",
        asset_type="stock",
        instrument="CN-SSE-600000",
        variant="tqsdk",
    )
    started = time.monotonic()
    with pytest.raises(UpstreamError) as caught:
        asyncio.run(service.fetch_quote(query))
    assert time.monotonic() - started < 3
    assert caught.value.status == 502
    assert caught.value.details["reason"] == Reason.PERMISSION_DENIED
    assert "quote subscribe failed" not in caplog.text
    assert caplog.text.count("permission denied") == 1
    service.shutdown()


def test_permission_warnings_are_rate_limited_without_changing_errors(
    caplog: pytest.LogCaptureFixture,
) -> None:
    caplog.set_level(logging.INFO)
    runtime = TqSdkRuntime(auth_user="u", auth_password="p")
    for scope in ["SSE.600000", "SSE.600602"] * 3:
        runtime._reject_permission(scope)
    warnings = [
        record
        for record in caplog.records
        if record.levelno == logging.WARNING and "permission denied" in record.getMessage()
    ]
    assert len(warnings) == 1
    assert "suppressed=0" in warnings[0].getMessage()
    for symbol in ("SSE.600000", "SSE.600602"):
        error = runtime.subscription_error(symbol)
        assert isinstance(error, UpstreamError)
        assert error.details["reason"] == Reason.PERMISSION_DENIED
    runtime._permission_log_not_before = 0
    runtime._reject_permission("SSE.600000")
    warnings = [
        record
        for record in caplog.records
        if record.levelno == logging.WARNING and "permission denied" in record.getMessage()
    ]
    assert len(warnings) == 2
    assert "suppressed=5" in warnings[-1].getMessage()
    runtime.shutdown(timeout=0)
