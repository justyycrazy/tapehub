"""baostock 会话卡死测试：真实线程时序 + 带 socket 的 SDK 替身。

覆盖三类上游故障（连接被黑洞、对端关闭连接、上游节点不可达）下：
请求在时限内返回 UPSTREAM_TIMEOUT、持锁线程不滞留、并发名额归还、上游恢复后无需重启。
"""

import asyncio
import sys
import threading
import time
from typing import Any

import pytest
from socket_stub_baostock import SocketStubBaostock, StubResultData, wait_until

from tapehub_adapter_baostock import adapter as module
from tapehub_adapter_baostock.adapter import BaostockAdapter
from tapehub_adapter_common.errors import UpstreamTimeoutError
from tapehub_adapter_common.models import BarQuery

# 时限取得很短，测试在秒级完成；socket 超时必须小于总时限。
SOCKET_TIMEOUT = 0.2
CALL_TIMEOUT = 0.6
THREAD_GRACE = 5.0


def query() -> BarQuery:
    return BarQuery(
        operation="history_k_data_plus",
        asset_type="stock",
        instrument="CN-SSE-600000",
        interval="P1D",
        start="2026-01-01T00:00:00+08:00",
        end="2026-01-10T00:00:00+08:00",
        adjust="qfq",
        variant="baostock",
    )


def one_row() -> list[dict[str, Any]]:
    return [{"date": "2026-01-05", "code": "sh.600000", "open": "10", "close": "10.5"}]


@pytest.fixture()
def stub(monkeypatch: pytest.MonkeyPatch) -> SocketStubBaostock:
    sdk = SocketStubBaostock()
    sdk.result = StubResultData(one_row())
    monkeypatch.setitem(sys.modules, "baostock", sdk)
    # 每个用例换一个全新的会话对象：登录态、看门狗登记都不跨用例残留。
    monkeypatch.setattr(module, "_SESSION", module._Session(socket_timeout=1.0, call_timeout=2.0))
    monkeypatch.setattr(module, "_SESSION_LOCK", module._SESSION.lock)
    return sdk


def make_adapter(**overrides: Any) -> BaostockAdapter:
    values: dict[str, Any] = {"socket_timeout": SOCKET_TIMEOUT, "call_timeout": CALL_TIMEOUT}
    values.update(overrides)
    return BaostockAdapter(**values)


def run_in_thread(fn: Any) -> tuple[threading.Thread, list[Any]]:
    """在工作线程里跑一次请求并收集结果/异常；返回线程句柄以便断言它确实结束。"""
    outcome: list[Any] = []

    def target() -> None:
        try:
            outcome.append(("ok", fn()))
        except BaseException as exc:  # noqa: BLE001 - 需要捕获任何异常以断言类型
            outcome.append(("error", exc))

    thread = threading.Thread(target=target, daemon=True)
    thread.start()
    return thread, outcome


def fetch_sync(adapter: BaostockAdapter) -> Any:
    return adapter._fetch_sync(query())


# ---------------------------------------------------------------------------
# 连接被黑洞（recv 永久阻塞）
# ---------------------------------------------------------------------------


def test_blackholed_connection_times_out_and_releases_the_thread(
    stub: SocketStubBaostock,
) -> None:
    adapter = make_adapter()
    fetch_sync(adapter)
    assert stub.login_count == 1

    stub.mode = "stall"
    started = time.monotonic()
    thread, outcome = run_in_thread(lambda: fetch_sync(adapter))
    assert thread.join(THREAD_GRACE) is not None or not thread.is_alive(), "worker thread is stuck"
    assert not thread.is_alive(), "worker thread must return after the socket timeout"
    assert time.monotonic() - started < THREAD_GRACE
    kind, value = outcome[0]
    assert kind == "error" and isinstance(value, UpstreamTimeoutError)
    assert value.details["reason"] == "upstream_timeout"
    # 读超时触发一次重登录 + 重试；重试同样超时，最终以 UPSTREAM_TIMEOUT 结束。
    assert stub.login_count == 2
    # 卡住的旧 socket 已被关闭，不会泄漏。
    assert stub.sockets[0].closed.is_set()


def test_recovers_without_restart_after_blackhole(stub: SocketStubBaostock) -> None:
    adapter = make_adapter()
    stub.mode = "stall"
    with pytest.raises(UpstreamTimeoutError):
        fetch_sync(adapter)
    stub.mode = "ok"
    result = fetch_sync(adapter)
    assert [bar.timestamp.day for bar in result.bars] == [5]
    # 黑洞期间：读超时 -> 重登录一次 -> 重试再超时；重登录拿到的会话是完好的，
    # 所以上游恢复后直接复用，不需要再次登录，也不需要重启进程。
    assert stub.login_count == 2


# ---------------------------------------------------------------------------
# 对端关闭连接（recv 空转）：读超时覆盖不到，只能靠看门狗
# ---------------------------------------------------------------------------


def test_closed_connection_is_stopped_by_the_watchdog(stub: SocketStubBaostock) -> None:
    adapter = make_adapter()
    fetch_sync(adapter)

    stub.mode = "spin"
    thread, outcome = run_in_thread(lambda: fetch_sync(adapter))
    assert thread.join(THREAD_GRACE) is not None or not thread.is_alive()
    assert not thread.is_alive(), "spinning worker thread must be stopped by the watchdog"
    kind, value = outcome[0]
    assert kind == "error" and isinstance(value, UpstreamTimeoutError)
    assert stub.sockets[0].closed.is_set()
    # 空转的 socket 上读超时永远不会触发，只有看门狗关闭它才能结束。
    assert stub.sockets[0].recv_calls > 1


def test_relogin_after_timeout_yields_a_fresh_armed_session(
    stub: SocketStubBaostock,
) -> None:
    """读超时后的重登录必须关闭旧 socket，并给新 socket 重新设上超时。"""
    adapter = make_adapter()
    fetch_sync(adapter)
    first = stub.sockets[0]

    stub.mode = "stall"
    with pytest.raises(UpstreamTimeoutError):
        fetch_sync(adapter)
    second = stub.sockets[1]
    assert first.closed.is_set(), "the socket that timed out must be closed"
    assert not second.closed.is_set()
    assert second.timeout == SOCKET_TIMEOUT, "the relogin socket must carry the socket timeout"


# ---------------------------------------------------------------------------
# 上游节点不可达（connect 永久阻塞）：登录阶段卡死
# ---------------------------------------------------------------------------


def test_unreachable_upstream_during_login_is_bounded(stub: SocketStubBaostock) -> None:
    adapter = make_adapter()
    stub.login_mode = "hang"
    thread, outcome = run_in_thread(lambda: fetch_sync(adapter))
    assert thread.join(THREAD_GRACE) is not None or not thread.is_alive()
    assert not thread.is_alive(), "login must not block forever when connect hangs"
    kind, value = outcome[0]
    assert kind == "error" and isinstance(value, UpstreamTimeoutError)
    assert stub.sockets[0].closed.is_set()
    # 上游恢复后，无需重启即可登录成功。
    stub.login_mode = "ok"
    assert [bar.timestamp.day for bar in fetch_sync(adapter).bars] == [5]


# ---------------------------------------------------------------------------
# 并发名额：卡死的线程必须归还名额，不能把 adapter 拖成 CONCURRENCY_LIMIT
# ---------------------------------------------------------------------------


def test_capacity_is_returned_so_the_adapter_never_wedges(stub: SocketStubBaostock) -> None:
    adapter = make_adapter(max_inflight=2)
    fetch_sync(adapter)
    stub.mode = "stall"

    async def scenario() -> list[Any]:
        results: list[Any] = []

        async def one() -> None:
            try:
                await adapter.fetch_bars(query())
            except Exception as exc:  # noqa: BLE001
                results.append(type(exc).__name__)

        # 两个请求同时进入，都会卡在 stall 上；它们超时返回后名额必须归还。
        await asyncio.gather(one(), one())
        assert sorted(results) == ["UpstreamTimeoutError", "UpstreamTimeoutError"]
        assert adapter._thread_limiter.borrowed_tokens == 0
        stub.mode = "ok"
        # 若名额未归还，这里会立即抛 CONCURRENCY_LIMIT。
        return await asyncio.gather(adapter.fetch_bars(query()), adapter.fetch_bars(query()))

    bars = asyncio.run(scenario())
    assert [[bar.timestamp.day for bar in item.bars] for item in bars] == [[5], [5]]


# ---------------------------------------------------------------------------
# 其余会话语义
# ---------------------------------------------------------------------------


def test_socket_timeout_is_applied_on_every_login(stub: SocketStubBaostock) -> None:
    adapter = make_adapter(socket_timeout=0.33, call_timeout=1.0)
    fetch_sync(adapter)
    assert stub.sockets[-1].timeout == 0.33
    stub.pending_errors = [StubResultData(error_code="10002004", error_msg="网络错误")]
    fetch_sync(adapter)
    assert stub.login_count == 2
    assert stub.sockets[-1].timeout == 0.33, "a fresh login must re-apply the socket timeout"
    # 换 socket 后旧连接被关闭。
    assert stub.sockets[0].closed.is_set()


def test_login_failure_closes_the_socket_the_sdk_leaks(stub: SocketStubBaostock) -> None:
    adapter = make_adapter()
    stub.login_error_code = "10001011"
    stub.login_error_msg = "黑名单用户"
    from tapehub_adapter_common.errors import UpstreamError

    with pytest.raises(UpstreamError) as caught:
        fetch_sync(adapter)
    assert caught.value.details["reason"] == "blacklisted"
    assert stub.sockets[0].closed.is_set(), "SDK leaves the socket open on a failed login"


def test_fast_healthy_requests_are_unaffected(stub: SocketStubBaostock) -> None:
    adapter = make_adapter()
    for _ in range(5):
        assert [bar.timestamp.day for bar in fetch_sync(adapter).bars] == [5]
    assert stub.login_count == 1
    # 请求结束后看门狗不再持有任何登记，不会误关正常会话的 socket。
    assert module._SESSION._deadline is None
    time.sleep(CALL_TIMEOUT + 0.1)
    assert not stub.sockets[0].closed.is_set()
    assert [bar.timestamp.day for bar in fetch_sync(adapter).bars] == [5]


def test_invalid_timeout_configuration_is_rejected() -> None:
    with pytest.raises(ValueError):
        make_adapter(socket_timeout=1.0, call_timeout=1.0)
    with pytest.raises(ValueError):
        make_adapter(socket_timeout=2.0, call_timeout=1.0)


def test_cancelled_waiter_still_never_calls_the_sdk(monkeypatch: pytest.MonkeyPatch) -> None:
    sdk = SocketStubBaostock()
    sdk.result = StubResultData(one_row())
    monkeypatch.setitem(sys.modules, "baostock", sdk)
    fresh = module._Session(socket_timeout=1.0, call_timeout=2.0)
    monkeypatch.setattr(module, "_SESSION", fresh)
    monkeypatch.setattr(module, "_SESSION_LOCK", fresh.lock)
    adapter = make_adapter()
    cancel_event = threading.Event()
    fresh.lock.acquire()
    thread, outcome = run_in_thread(lambda: adapter._fetch_sync(query(), cancel_event))
    try:
        assert wait_until(lambda: fresh.lock.locked(), 1.0)
        cancel_event.set()
    finally:
        fresh.lock.release()
    thread.join(THREAD_GRACE)
    assert not thread.is_alive()
    assert sdk.calls == []
    assert outcome and outcome[0][0] == "error"
    assert wait_until(lambda: module._SESSION._deadline is None, 1.0)
