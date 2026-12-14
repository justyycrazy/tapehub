import asyncio
import contextlib
import json
import os
import signal
import subprocess
import sys
import tempfile
import time
from collections.abc import Iterator
from pathlib import Path
from typing import Any

import coverage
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


def read_stream_until(
    response: Any,
    done: Any,
    limit: int = 200,
    on_frame: Any = None,
) -> list[dict[str, Any]]:
    """读到 ``done`` 成立；``on_frame`` 在每帧入列后回调，供用例在读流过程中注入上游事件。"""
    frames: list[dict[str, Any]] = []
    event = None
    for line in response.iter_lines():
        if line.startswith("event: "):
            event = line.removeprefix("event: ")
        elif line.startswith("data: ") and event is not None:
            frames.append({"event": event, "data": json.loads(line.removeprefix("data: "))})
            event = None
            if on_frame is not None:
                on_frame(frames)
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


def frame_status(frame: dict[str, Any]) -> Any:
    return frame["data"].get("status")


def has_status(frames: list[dict[str, Any]], status: str) -> bool:
    return any(frame_status(frame) == status for frame in frames)


def business_frames(frames: list[dict[str, Any]]) -> list[dict[str, Any]]:
    return [frame for frame in frames if frame["event"] != "heartbeat"]


def disconnect_index(business: list[dict[str, Any]]) -> int:
    return next(
        index
        for index, frame in enumerate(business)
        if frame_status(frame) == "upstream_disconnected"
    )


def transition_tail_read(frames: list[dict[str, Any]]) -> bool:
    """首个 upstream_disconnected 及其后两帧业务事件均已读到。"""
    business = business_frames(frames)
    return (
        has_status(business, "upstream_disconnected")
        and len(business) > disconnect_index(business) + 2
    )


def assert_recovers_with_subscribed(frames: list[dict[str, Any]]) -> None:
    """断言内部流在 upstream_disconnected 之后按 subscribed → quote 恢复。"""
    business = business_frames(frames)
    disconnected = disconnect_index(business)
    assert business[0]["data"] == {"status": "subscribed"}
    assert business[disconnected]["data"] == {"status": "upstream_disconnected"}
    assert business[disconnected + 1]["data"] == {"status": "subscribed"}
    assert business[disconnected + 2]["event"] == "quote"


def test_internal_stream_soft_disconnect_recovers_with_subscribed(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """单次 wait_update 异常后，内部流按 upstream_disconnected → subscribed → quote 恢复。"""
    fake_rt.install(monkeypatch)
    FakeTqApi.quote_update_every_ticks = 1
    service = adapter()
    armed = False

    def arm_after_first_quote(frames: list[dict[str, Any]]) -> None:
        # 首个 quote 下发后注入一次可恢复的 wait_update 异常。
        nonlocal armed
        if not armed and any(frame["event"] == "quote" for frame in frames):
            armed = True
            FakeTqApi.fail_wait_update_times = 1

    with TestClient(
        create_app("tapehub-tqsdk-adapter", service, quote_stream_heartbeat=0.05)
    ) as http:
        with http.stream(
            "POST", "/internal/v1/quotes/stream", json=quote_query().model_dump(mode="json")
        ) as response:
            assert response.status_code == 200
            frames = read_stream_until(
                response, transition_tail_read, on_frame=arm_after_first_quote
            )
    assert armed
    assert_recovers_with_subscribed(frames)


def test_internal_stream_withholds_quotes_until_recovered_subscription(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """过渡态之后、恢复 subscribed 之前的 quote 不下发。

    恢复的 subscribed 到达后按 subscribed → quote 恢复。
    """
    fake_rt.install(monkeypatch)
    service = adapter()
    symbol = "SHFE.au2612"
    stage = 0

    def inject(frames: list[dict[str, Any]]) -> None:
        # 绕过 Runtime 的恢复登记直接驱动监听，单独检验 adapter 侧的订阅确认屏障。
        nonlocal stage
        runtime = service._runtime
        assert runtime is not None
        if stage == 0 and any(frame["event"] == "quote" for frame in frames):
            runtime._notify_all_streams("upstream_disconnected")
            stage = 1
        elif stage == 1 and has_status(frames, "upstream_disconnected"):
            # 未恢复的 quote 与紧随其后的恢复 subscribed 一起入队：二者之间不得出现 quote。
            snapshot = runtime.latest(symbol)
            assert snapshot is not None
            runtime._notify_stream(symbol, "quote", snapshot)
            runtime._notify_stream(symbol, "subscribed", snapshot)
            stage = 2

    with TestClient(
        create_app("tapehub-tqsdk-adapter", service, quote_stream_heartbeat=0.05)
    ) as http:
        with http.stream(
            "POST", "/internal/v1/quotes/stream", json=quote_query().model_dump(mode="json")
        ) as response:
            assert response.status_code == 200
            frames = read_stream_until(response, transition_tail_read, on_frame=inject)
    assert stage == 2
    assert_recovers_with_subscribed(frames)


def test_internal_stream_opened_during_soft_disconnect_waits_for_recovery(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """断连窗口内新开的内部流不回放断连前缓存。

    此前只有 heartbeat，恢复后才按 subscribed → quote 开始。
    """
    fake_rt.install(monkeypatch)
    service = adapter(subscription_linger=5)
    armed = False

    def arm_after_first_quote(frames: list[dict[str, Any]]) -> None:
        nonlocal armed
        if not armed and any(frame["event"] == "quote" for frame in frames):
            armed = True
            FakeTqApi.fail_wait_update_times = 1

    def resume_after_heartbeats(frames: list[dict[str, Any]]) -> None:
        if len(frames) >= 8:
            FakeTqApi.quote_update_every_ticks = 1

    with TestClient(
        create_app("tapehub-tqsdk-adapter", service, quote_stream_heartbeat=0.05)
    ) as http:
        # 首条流经历软断连后关闭；行情不再变更，窗口持续。
        with http.stream(
            "POST", "/internal/v1/quotes/stream", json=quote_query().model_dump(mode="json")
        ) as response:
            assert response.status_code == 200
            read_stream_until(
                response,
                lambda items: has_status(items, "upstream_disconnected"),
                on_frame=arm_after_first_quote,
            )
        with http.stream(
            "POST", "/internal/v1/quotes/stream", json=quote_query().model_dump(mode="json")
        ) as response:
            assert response.status_code == 200
            frames = read_stream_until(
                response,
                lambda items: any(frame["event"] == "quote" for frame in items),
                on_frame=resume_after_heartbeats,
            )
    assert armed
    assert [frame["event"] for frame in frames[:8]] == ["heartbeat"] * 8
    business = business_frames(frames)
    assert [frame["event"] for frame in business] == ["status", "quote"]
    assert business[0]["data"] == {"status": "subscribed"}
    # 恢复后的首包是断连之后的新快照，而不是断连前的缓存。
    assert business[1]["data"]["quote"]["last_price"] > 848.24


def test_internal_stream_resubscribe_waits_for_own_snapshot_after_other_symbols_recover(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """其他 symbol 先恢复时，断连窗口内重订的内部流仍不回放断连前缓存。"""
    module = fake_rt.install(monkeypatch)
    module.TqApi = fake_rt.SelectiveFakeTqApi
    service = adapter(subscription_linger=0)
    other = "SHFE.cu2701"
    probe: list[str] = []
    armed = False

    def arm_after_first_quote(frames: list[dict[str, Any]]) -> None:
        # 首个 quote 之后让另一 symbol 持续更新，再注入一次可恢复的 wait_update 异常。
        nonlocal armed
        runtime = service._runtime
        assert runtime is not None
        if not armed and any(frame["event"] == "quote" for frame in frames):
            armed = True
            runtime.add_stream_listener(other, lambda kind, _s, _snapshot: probe.append(kind))
            runtime.subscribe(other)
            # 价格持续变动；恢复时只切换变更集合这一个开关，避免两次赋值之间被插拍。
            FakeTqApi.quote_update_every_ticks = 1
            fake_rt.SelectiveFakeTqApi.changing = {other}
            fake_rt.SelectiveFakeTqApi.armed = True

    def resume_after_heartbeats(frames: list[dict[str, Any]]) -> None:
        if len(frames) >= 8:
            fake_rt.SelectiveFakeTqApi.changing = {other, "SHFE.au2612"}

    with TestClient(
        create_app("tapehub-tqsdk-adapter", service, quote_stream_heartbeat=0.05)
    ) as http:
        # 首条流经历软断连后关闭；linger 为 0，标的立即转休眠。
        with http.stream(
            "POST", "/internal/v1/quotes/stream", json=quote_query().model_dump(mode="json")
        ) as response:
            assert response.status_code == 200
            read_stream_until(
                response,
                lambda items: has_status(items, "upstream_disconnected"),
                on_frame=arm_after_first_quote,
            )
        # 另一 symbol 已恢复并持续更新；本标的的断连前缓存仍未获自身有效快照确认。
        wait_until(lambda: bool(probe) and probe[-1] == "quote")
        with http.stream(
            "POST", "/internal/v1/quotes/stream", json=quote_query().model_dump(mode="json")
        ) as response:
            assert response.status_code == 200
            frames = read_stream_until(
                response,
                lambda items: any(frame["event"] == "quote" for frame in items),
                on_frame=resume_after_heartbeats,
            )
    assert armed
    assert [frame["event"] for frame in frames[:8]] == ["heartbeat"] * 8
    business = business_frames(frames)
    assert [frame["event"] for frame in business] == ["status", "quote"]
    assert business[0]["data"] == {"status": "subscribed"}
    # 恢复后的首包是标的自身断连之后的新快照，而不是断连前的缓存。
    assert business[1]["data"]["quote"]["last_price"] > 848.24


# 读流可能卡在无法于进程内取消的位置：用例正文放到可终止的子进程里执行，父进程只限时并回收。
_STREAM_CHILD_RUN_ENV = "TAPEHUB_TQSDK_STREAM_CHILD_RUN"
_STREAM_DEADLINE_SECONDS = 10.0
_STREAM_CHILD_TIMEOUT_SECONDS = 30.0
_STREAM_CHILD_REAP_SECONDS = 10.0


def terminate_process_tree(child: subprocess.Popen[str]) -> None:
    """结束子进程及其全部后代。

    只结束子进程本身并不够：虚拟环境的 python.exe 可能只是启动器，子进程也可能留下后代；
    存活的后代会继续占用输出管道，让父进程的等待无法返回。
    """
    try:
        if sys.platform == "win32":
            subprocess.run(
                ["taskkill", "/PID", str(child.pid), "/T", "/F"],
                check=False,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
        else:
            with contextlib.suppress(ProcessLookupError):
                os.killpg(child.pid, signal.SIGKILL)
    finally:
        # 整树终止失败时至少保证子进程本身退出，后续等待才有上界。
        child.kill()


def _subprocess_coverage_config(measured: coverage.Coverage) -> str:
    """子进程 coverage 的最小配置：并行写入后缀数据文件，分支与采集范围沿用父会话的声明。"""
    lines = ["[run]", "parallel = true"]
    if measured.config.branch:
        lines.append("branch = true")
    if measured.config.source:
        entries = ", ".join(json.dumps(entry) for entry in measured.config.source)
        lines.append(f"source = [{entries}]")
    return "\n".join(lines) + "\n"


def run_pytest_in_child(root: Path, node: str, timeout: float) -> None:
    """在可终止的子进程里运行单个用例并等待其结束。

    子进程是一次只跑该用例的 pytest，沿用项目配置、conftest 守卫与 fixture。超时即终止
    整棵子进程树并等到回收后失败；用例失败时把子进程输出原样带回。父会话在采集覆盖率时，
    子进程执行到的行同样计入。
    """
    # 子进程只按项目配置运行目标用例：不带父会话的附加参数，也不写缓存。
    environment = {key: value for key, value in os.environ.items() if key != "PYTEST_ADDOPTS"}
    environment[_STREAM_CHILD_RUN_ENV] = "1"
    environment["PYTHONIOENCODING"] = "utf-8"
    command = [sys.executable, "-m", "pytest", "-p", "no:cacheprovider", node]
    # pytest-cov 7 不采集子进程，改用 coverage 自身的子进程机制：parallel 让子进程把数据写成
    # 父会话数据文件的同名后缀文件，由父会话结束时合并。采集范围沿用父会话的声明，否则子进程
    # 导入的测试与 conftest 文件会混进报告。
    measured = coverage.Coverage.current()
    with tempfile.TemporaryDirectory() as scratch:
        if measured is not None:
            config = Path(scratch) / "coverage.toml"
            config.write_text(_subprocess_coverage_config(measured), encoding="utf-8")
            environment["COVERAGE_PROCESS_START"] = str(config)
            environment["COVERAGE_FILE"] = os.path.abspath(measured.config.data_file)
        with subprocess.Popen(
            command,
            cwd=root,
            env=environment,
            start_new_session=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            encoding="utf-8",
            errors="replace",
        ) as child:
            try:
                output, _ = child.communicate(timeout=timeout)
            except subprocess.TimeoutExpired:
                terminate_process_tree(child)
                # 输出管道关闭才说明没有后代存活；这段等待同样有界，父用例不被残留进程拖住。
                try:
                    child.communicate(timeout=_STREAM_CHILD_REAP_SECONDS)
                except subprocess.TimeoutExpired:
                    raise AssertionError(
                        f"{node} 未在 {timeout:g} 秒内结束，终止子进程树后仍有后代进程存活"
                    ) from None
                raise AssertionError(
                    f"{node} 未在 {timeout:g} 秒内结束，子进程树已终止并回收"
                ) from None
    if child.returncode != 0:
        raise AssertionError(f"{node} 的子进程退出码 {child.returncode}：\n{output}")


def test_internal_stream_status_flood_emits_controlled_close(
    monkeypatch: pytest.MonkeyPatch, request: pytest.FixtureRequest
) -> None:
    """status 洪峰挤满缓冲后，内部流以唯一的 stream_closed 帧受控结束、自然 EOF 并释放订阅。

    正文在可终止的子进程里执行：父进程负责限时与回收，卡住的读流不会把线程或事件循环
    留给后续测试。
    """
    if os.environ.get(_STREAM_CHILD_RUN_ENV) != "1":
        run_pytest_in_child(
            request.config.rootpath, request.node.nodeid, _STREAM_CHILD_TIMEOUT_SECONDS
        )
        return
    fake_rt.install(monkeypatch)
    service = adapter(stream_queue_size=4)
    frames: list[dict[str, Any]] = []
    deadline = time.monotonic() + _STREAM_DEADLINE_SECONDS
    with TestClient(
        create_app("tapehub-tqsdk-adapter", service, quote_stream_heartbeat=0.05)
    ) as http:
        with http.stream(
            "POST", "/internal/v1/quotes/stream", json=quote_query().model_dump(mode="json")
        ) as response:
            assert response.status_code == 200
            event: str | None = None
            flooded = False
            for line in response.iter_lines():
                # 帧或心跳持续到达时在这里尽早给出可诊断的失败；传输完全静止时循环体不会
                # 执行，由父进程的超时兜底。
                assert time.monotonic() < deadline, "stream did not terminate within deadline"
                if line.startswith("event: "):
                    event = line.removeprefix("event: ")
                elif line.startswith("data: ") and event is not None:
                    data = json.loads(line.removeprefix("data: "))
                    frames.append({"event": event, "data": data})
                    event = None
                    if not flooded and any(frame["event"] == "quote" for frame in frames):
                        assert service._runtime is not None
                        # 订阅建立后从测试线程灌超量 status，模拟慢客户端积压；
                        # 溢出后监听注销、生产者停止追加，不再有新业务帧。
                        for _ in range(100):
                            service._runtime._notify_all_streams("recycling")
                        flooded = True
            # 自然 EOF：iter_lines 在终态后由服务端关闭连接而正常结束。
    closed = [
        frame
        for frame in frames
        if frame["event"] == "status" and frame["data"]["status"] == "stream_closed"
    ]
    assert len(closed) == 1
    business = [frame for frame in frames if frame["event"] != "heartbeat"]
    assert business[-1]["data"]["status"] == "stream_closed"
    # 溢出后订阅引用与监听均已释放。
    assert service._runtime is not None
    assert "SHFE.au2612" not in service._runtime._sub_refs
    assert not service._runtime._stream_listeners


@pytest.mark.parametrize(
    ("source", "timeout", "match"),
    [
        ("import time\n\n\ndef test_probe() -> None:\n    time.sleep(3600)\n", 2.0, "已终止并回收"),
        (
            "def test_probe() -> None:\n    assert 0, 'child-failure-marker'\n",
            60.0,
            "child-failure-marker",
        ),
    ],
)
def test_pytest_child_hang_and_failure_fail_the_test(
    tmp_path: Path, source: str, timeout: float, match: str
) -> None:
    """子进程挂起时在期限内终止并回收；子进程内断言失败时输出被带回父用例。"""
    (tmp_path / "pytest.ini").write_text("[pytest]\n", encoding="utf-8")
    (tmp_path / "test_probe.py").write_text(source, encoding="utf-8")
    started = time.monotonic()
    with pytest.raises(AssertionError, match=match):
        run_pytest_in_child(tmp_path, "test_probe.py::test_probe", timeout)
    assert time.monotonic() - started < timeout + 20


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


def wait_until(predicate: Any, timeout: float = 10.0) -> None:
    """轮询到条件成立或超时；超时后由调用方的断言报告。"""
    deadline = time.monotonic() + timeout
    while not predicate() and time.monotonic() < deadline:
        time.sleep(0.02)


def test_soft_disconnect_recovers_with_subscribed_before_quote(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """单次 wait_update 异常后，首个有效快照以 subscribed 恢复，之后才恢复 quote。"""
    fake_rt.install(monkeypatch)
    FakeTqApi.quote_update_every_ticks = 1
    runtime = TqSdkRuntime(
        auth_user="u", auth_password="p", construct_timeout=2, subscription_linger=0
    )
    received: list[tuple[str, dict[str, Any] | None]] = []
    runtime.start()
    try:
        runtime.add_stream_listener(
            "SHFE.au2612", lambda kind, _symbol, snapshot: received.append((kind, snapshot))
        )
        runtime.subscribe("SHFE.au2612")
        wait_until(lambda: "quote" in [kind for kind, _ in received])
        FakeTqApi.fail_wait_update_times = 1
        wait_until(lambda: "upstream_disconnected" in [kind for kind, _ in received])
        index = [kind for kind, _ in received].index("upstream_disconnected")
        wait_until(lambda: len(received) >= index + 3)
        assert [kind for kind, _ in received[index : index + 3]] == [
            "upstream_disconnected",
            "subscribed",
            "quote",
        ]
        assert received[index + 1][1] is not None
    finally:
        runtime.shutdown()


def test_listener_joining_during_soft_disconnect_waits_for_recovery(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """断连窗口内加入的监听不回放断连前缓存，只收到一次恢复 subscribed。"""
    fake_rt.install(monkeypatch)
    runtime = TqSdkRuntime(
        auth_user="u", auth_password="p", construct_timeout=2, subscription_linger=0
    )
    old: list[tuple[str, dict[str, Any] | None]] = []
    late: list[tuple[str, dict[str, Any] | None]] = []
    runtime.start()
    try:
        runtime.add_stream_listener(
            "SHFE.au2612", lambda kind, _symbol, snapshot: old.append((kind, snapshot))
        )
        runtime.subscribe("SHFE.au2612")
        wait_until(lambda: "quote" in [kind for kind, _ in old])
        FakeTqApi.fail_wait_update_times = 1
        wait_until(lambda: "upstream_disconnected" in [kind for kind, _ in old])
        runtime.add_stream_listener(
            "SHFE.au2612", lambda kind, _symbol, snapshot: late.append((kind, snapshot))
        )
        # 行情不再变更时窗口持续，晚加入的监听保持静默，不得拿到断连前的缓存。
        time.sleep(0.2)
        assert late == []
        FakeTqApi.quote_update_every_ticks = 1
        wait_until(lambda: len(late) >= 3)
        assert [kind for kind, _ in late[:3]] == ["subscribed", "quote", "quote"]
        assert [kind for kind, _ in late].count("subscribed") == 1
        old_kinds = [kind for kind, _ in old]
        assert old_kinds[old_kinds.index("upstream_disconnected") :][:2] == [
            "upstream_disconnected",
            "subscribed",
        ]
    finally:
        runtime.shutdown()


@pytest.mark.parametrize("dormant_before_disconnect", [False, True])
def test_linger_resubscribe_during_soft_disconnect_waits_for_recovery(
    monkeypatch: pytest.MonkeyPatch, dormant_before_disconnect: bool
) -> None:
    """断连窗口内经 linger 重订的订阅不回放断连前缓存，恢复后按 subscribed → quote 开始。"""
    fake_rt.install(monkeypatch)
    runtime = TqSdkRuntime(
        auth_user="u", auth_password="p", construct_timeout=2, subscription_linger=0
    )
    probe: list[str] = []
    resubscribed: list[tuple[str, dict[str, Any] | None]] = []
    runtime.start()
    try:
        # 另一 symbol 的监听只用来观察断连广播，被重订的标的自身没有监听。
        runtime.add_stream_listener(
            "SHFE.cu2701", lambda kind, _symbol, _snapshot: probe.append(kind)
        )
        runtime.subscribe("SHFE.cu2701")
        runtime.subscribe("SHFE.au2612")
        wait_until(lambda: runtime.latest("SHFE.au2612") is not None)
        if dormant_before_disconnect:
            runtime.unsubscribe("SHFE.au2612")
        FakeTqApi.fail_wait_update_times = 1
        wait_until(lambda: "upstream_disconnected" in probe)
        if not dormant_before_disconnect:
            runtime.unsubscribe("SHFE.au2612")
        assert runtime.latest("SHFE.au2612") is None
        runtime.add_stream_listener(
            "SHFE.au2612",
            lambda kind, _symbol, snapshot: resubscribed.append((kind, snapshot)),
        )
        runtime.subscribe("SHFE.au2612")
        time.sleep(0.2)
        assert resubscribed == []
        FakeTqApi.quote_update_every_ticks = 1
        wait_until(lambda: len(resubscribed) >= 2)
        assert [kind for kind, _ in resubscribed[:2]] == ["subscribed", "quote"]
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
