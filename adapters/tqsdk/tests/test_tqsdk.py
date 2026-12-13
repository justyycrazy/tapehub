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
