"""baostock 会话空闲重登录：上游在会话空闲一段时间后不再应答该连接。

空闲超过阈值时主动重登录，使请求不会落到已失效的连接上再等满 socket 超时；
重登录前必须先关闭旧 socket，避免两条连接并存（上游禁止并发连接）。
用可拨动的假时钟控制空闲时长，测试不需要真实等待。
"""

import asyncio
import sys
import threading
from typing import Any

import pytest
from socket_stub_baostock import SocketStubBaostock, StubResultData

from tapehub_adapter_baostock import adapter as module
from tapehub_adapter_baostock.adapter import BaostockAdapter
from tapehub_adapter_common.errors import UpstreamTimeoutError
from tapehub_adapter_common.models import BarQuery

SOCKET_TIMEOUT = 0.2
CALL_TIMEOUT = 0.6
IDLE_THRESHOLD = 180.0
THREAD_GRACE = 5.0


class FakeClock:
    """可拨动的单调时钟。"""

    def __init__(self) -> None:
        self.now = 1000.0

    def __call__(self) -> float:
        return self.now

    def advance(self, seconds: float) -> None:
        self.now += seconds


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


@pytest.fixture()
def stub(monkeypatch: pytest.MonkeyPatch) -> tuple[SocketStubBaostock, FakeClock]:
    sdk = SocketStubBaostock()
    sdk.result = StubResultData([{"date": "2026-01-05", "code": "sh.600000", "close": "10.5"}])
    monkeypatch.setitem(sys.modules, "baostock", sdk)
    clock = FakeClock()
    session = module._Session(
        socket_timeout=SOCKET_TIMEOUT,
        call_timeout=CALL_TIMEOUT,
        idle_relogin=IDLE_THRESHOLD,
        clock=clock,
    )
    monkeypatch.setattr(module, "_SESSION", session)
    monkeypatch.setattr(module, "_SESSION_LOCK", session.lock)
    # 不经过 BaostockAdapter 的构造参数，直接使用夹具里配好的会话。
    monkeypatch.setattr(module, "_configure_timeouts", lambda *args: None)
    return sdk, clock


def fetch() -> Any:
    return BaostockAdapter()._fetch_sync(query())


def test_session_is_reused_while_idle_below_threshold(
    stub: tuple[SocketStubBaostock, FakeClock],
) -> None:
    sdk, clock = stub
    fetch()
    assert sdk.login_count == 1
    clock.advance(120.0)
    clock.advance(59.0)
    assert [bar.timestamp.day for bar in fetch().bars] == [5]
    assert sdk.login_count == 1, "179s idle must reuse the session"


def test_relogs_in_once_idle_exceeds_threshold(stub: tuple[SocketStubBaostock, FakeClock]) -> None:
    sdk, clock = stub
    fetch()
    first = sdk.sockets[0]
    clock.advance(IDLE_THRESHOLD)
    assert [bar.timestamp.day for bar in fetch().bars] == [5]
    assert sdk.login_count == 2
    assert sdk.sockets[1] is not first
    assert not sdk.sockets[1].closed.is_set()
    # 紧接着的请求复用新会话，不会每次都重登录。
    clock.advance(5.0)
    fetch()
    assert sdk.login_count == 2


def test_old_socket_is_closed_before_relogging_in(
    stub: tuple[SocketStubBaostock, FakeClock],
) -> None:
    """重登录前先关闭旧 socket：直接 login 会让两条连接并存，上游禁止并发连接。"""
    sdk, clock = stub
    fetch()
    first = sdk.sockets[0]
    order: list[str] = []
    real_close, real_login = first.close, sdk.login

    def close() -> None:
        order.append("close")
        real_close()

    def login() -> Any:
        order.append("login")
        return real_login()

    first.close = close  # type: ignore[method-assign]
    sdk.login = login  # type: ignore[method-assign]
    clock.advance(IDLE_THRESHOLD + 1)
    fetch()
    assert order == ["close", "login"]
    assert first.closed.is_set()


def test_successful_request_refreshes_the_idle_timer(
    stub: tuple[SocketStubBaostock, FakeClock],
) -> None:
    sdk, clock = stub
    fetch()
    clock.advance(100.0)
    fetch()  # 刷新计时
    clock.advance(100.0)
    fetch()  # 距上次成功仅 100s，不该重登录
    assert sdk.login_count == 1


class _SignallingLock:
    """包装会话锁：工作线程调用 acquire 时发信号，测试据此确定它已通过取锁前的检查。"""

    def __init__(self, lock: Any) -> None:
        self._lock = lock
        self.contended = threading.Event()

    def acquire(self) -> bool:
        self.contended.set()
        return self._lock.acquire()

    def release(self) -> None:
        self._lock.release()

    def __enter__(self) -> Any:
        self.acquire()
        return self

    def __exit__(self, *exc: Any) -> None:
        self.release()


def test_request_cancelled_while_waiting_for_the_lock_does_not_refresh_the_timer(
    stub: tuple[SocketStubBaostock, FakeClock], monkeypatch: pytest.MonkeyPatch
) -> None:
    """等锁期间被取消的请求没有到达上游，不能刷新空闲计时，否则下一次请求会复用已失效的连接。"""
    sdk, clock = stub
    fetch()
    clock.advance(IDLE_THRESHOLD - 1.0)
    lock = _SignallingLock(module._SESSION.lock)
    monkeypatch.setattr(module, "_SESSION_LOCK", lock)
    cancel_event = threading.Event()
    with lock:
        lock.contended.clear()  # 主线程取锁时也会发信号，先清掉
        thread, outcome = _run(lambda: BaostockAdapter()._fetch_sync(query(), cancel_event))
        assert lock.contended.wait(THREAD_GRACE)
        cancel_event.set()
    thread.join(THREAD_GRACE)
    assert not thread.is_alive()
    assert len(outcome) == 1 and outcome[0][0] == "error"
    assert isinstance(outcome[0][1], asyncio.CancelledError)
    assert len(sdk.calls) == 2  # login + query，被取消的请求没有调用 SDK
    clock.advance(1.0)
    assert [bar.timestamp.day for bar in fetch().bars] == [5]
    assert sdk.login_count == 2, "the cancelled request must not keep the stale session alive"


def test_cancel_after_begin_does_not_touch_sdk_or_refresh_idle_timer(
    stub: tuple[SocketStubBaostock, FakeClock],
    monkeypatch: pytest.MonkeyPatch,
    caplog: pytest.LogCaptureFixture,
) -> None:
    sdk, clock = stub
    fetch()
    clock.advance(IDLE_THRESHOLD - 1.0)
    previous_active = module._SESSION._last_active
    cancel_event = threading.Event()
    original_begin = module._SESSION.begin

    def begin_and_cancel() -> None:
        original_begin()
        cancel_event.set()

    monkeypatch.setattr(module._SESSION, "begin", begin_and_cancel)
    with pytest.raises(asyncio.CancelledError):
        BaostockAdapter()._fetch_sync(query(), cancel_event)
    assert len(sdk.calls) == 2
    assert module._SESSION._last_active == previous_active
    assert not caplog.records
    clock.advance(1.0)
    fetch()
    assert sdk.login_count == 2


def test_freshly_logged_in_session_is_not_relogged_in(
    stub: tuple[SocketStubBaostock, FakeClock],
) -> None:
    sdk, clock = stub
    fetch()
    assert sdk.login_count == 1


def test_threshold_zero_disables_idle_relogin(monkeypatch: pytest.MonkeyPatch) -> None:
    sdk = SocketStubBaostock()
    sdk.result = StubResultData([{"date": "2026-01-05", "code": "sh.600000", "close": "10.5"}])
    monkeypatch.setitem(sys.modules, "baostock", sdk)
    clock = FakeClock()
    session = module._Session(
        socket_timeout=SOCKET_TIMEOUT, call_timeout=CALL_TIMEOUT, idle_relogin=0.0, clock=clock
    )
    monkeypatch.setattr(module, "_SESSION", session)
    monkeypatch.setattr(module, "_SESSION_LOCK", session.lock)
    monkeypatch.setattr(module, "_configure_timeouts", lambda *args: None)
    fetch()
    clock.advance(10_000.0)
    fetch()
    assert sdk.login_count == 1


def test_negative_threshold_is_rejected() -> None:
    with pytest.raises(ValueError):
        module._Session(socket_timeout=1.0, call_timeout=2.0, idle_relogin=-1.0)
    with pytest.raises(ValueError):
        BaostockAdapter(socket_timeout=1.0, call_timeout=2.0, idle_relogin=-1.0)


def test_relogin_hang_is_still_bounded_by_the_watchdog(
    stub: tuple[SocketStubBaostock, FakeClock],
) -> None:
    """空闲重登录本身可能卡在 connect 上，必须仍在总时限之内返回。"""
    sdk, clock = stub
    fetch()
    clock.advance(IDLE_THRESHOLD + 1)
    sdk.login_mode = "hang"
    thread, outcome = _run(fetch)
    assert thread.join(THREAD_GRACE) is not None or not thread.is_alive()
    assert not thread.is_alive(), "idle relogin must not block forever"
    kind, value = outcome[0]
    assert kind == "error" and isinstance(value, UpstreamTimeoutError)


def test_idle_relogin_after_a_timeout_does_not_loop(
    stub: tuple[SocketStubBaostock, FakeClock],
) -> None:
    """超时返回后，下一次请求只重登录一次，不会陷入循环。

    读超时后的流程是：重登录成功 -> 重试仍超时 -> 返回 UPSTREAM_TIMEOUT。此时手里的
    会话是刚建立的新连接，本身仍然有效；之后的请求再空闲超过阈值时正常重登录一次即可。
    """
    sdk, clock = stub
    fetch()
    sdk.mode = "stall"
    with pytest.raises(UpstreamTimeoutError):
        fetch()
    sdk.mode = "ok"
    clock.advance(IDLE_THRESHOLD + 1)
    logins_before = sdk.login_count
    assert [bar.timestamp.day for bar in fetch().bars] == [5]
    assert sdk.login_count == logins_before + 1
    # 之后的请求复用这条会话，登录次数不再增长。
    clock.advance(1.0)
    fetch()
    assert sdk.login_count == logins_before + 1


def _run(fn: Any) -> tuple[threading.Thread, list[Any]]:
    outcome: list[Any] = []

    def target() -> None:
        try:
            outcome.append(("ok", fn()))
        except BaseException as exc:  # noqa: BLE001
            outcome.append(("error", exc))

    thread = threading.Thread(target=target, daemon=True)
    thread.start()
    return thread, outcome
