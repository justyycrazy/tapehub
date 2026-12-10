"""baostock 翻页：SDK 的 next() 取下一页失败时只返回 False，与“没有下一页”无法区分。

adapter 必须识别失败，不能把截断的结果当成功返回；正常结束（最后一页不足一页，或下一页
为空）不得被误判。用带假 socket 的 SDK 替身复现真实 SDK 的翻页语义，走真实的多线程时序。
"""

import sys
from typing import Any

import pytest
from socket_stub_baostock import PagedStubResultData, SocketStubBaostock

from tapehub_adapter_baostock import adapter as module
from tapehub_adapter_baostock.adapter import BaostockAdapter
from tapehub_adapter_common.errors import UpstreamError, UpstreamTimeoutError
from tapehub_adapter_common.models import BarQuery

SOCKET_TIMEOUT = 0.2
CALL_TIMEOUT = 0.6
FIELDS = ["date", "code", "close"]


def row(day: int) -> list[str]:
    return [f"2026-01-{day:02d}", "sh.600000", "10.5"]


def pages(*specs: tuple[int, ...]) -> list[list[list[str]]]:
    return [[row(day) for day in spec] for spec in specs]


def query() -> BarQuery:
    return BarQuery(
        operation="history_k_data_plus",
        asset_type="stock",
        instrument="CN-SSE-600000",
        interval="P1D",
        start="2026-01-01T00:00:00+08:00",
        end="2026-01-31T00:00:00+08:00",
        adjust="qfq",
        variant="baostock",
    )


def fetch() -> Any:
    return BaostockAdapter()._fetch_sync(query())


def days(result: Any) -> list[int]:
    return [bar.timestamp.day for bar in result.bars]


@pytest.fixture()
def stub(monkeypatch: pytest.MonkeyPatch) -> SocketStubBaostock:
    sdk = SocketStubBaostock()
    monkeypatch.setitem(sys.modules, "baostock", sdk)
    session = module._Session(socket_timeout=SOCKET_TIMEOUT, call_timeout=CALL_TIMEOUT)
    monkeypatch.setattr(module, "_SESSION", session)
    monkeypatch.setattr(module, "_SESSION_LOCK", session.lock)
    # 不经过 BaostockAdapter 的构造参数，直接使用夹具里配好的会话。
    monkeypatch.setattr(module, "_configure_timeouts", lambda *args: None)
    return sdk


def test_all_pages_are_returned(stub: SocketStubBaostock) -> None:
    stub.paged = PagedStubResultData(stub, FIELDS, pages((5, 6), (7, 8), (9,)))
    assert days(fetch()) == [5, 6, 7, 8, 9]
    assert stub.paged.page_requests == 2


def test_full_last_page_followed_by_an_empty_page_is_a_natural_end(
    stub: SocketStubBaostock,
) -> None:
    """总行数恰好是整页时，SDK 会多取一次并得到空页；这是正常结束，不能误判为失败。"""
    stub.paged = PagedStubResultData(stub, FIELDS, pages((5, 6), (7, 8)))
    assert days(fetch()) == [5, 6, 7, 8]
    assert stub.paged.page_requests == 2
    assert stub.login_count == 1


def test_single_short_page_never_fetches(stub: SocketStubBaostock) -> None:
    stub.paged = PagedStubResultData(stub, FIELDS, pages((5, 6), (7,)))
    assert days(fetch()) == [5, 6, 7]
    assert stub.paged.page_requests == 1


def test_socket_timeout_while_fetching_a_page_is_not_reported_as_success(
    stub: SocketStubBaostock,
) -> None:
    """连接在翻页途中被黑洞：SDK 把读超时吞成“没有下一页”，已取到的前几页不能当完整结果返回。"""
    stub.paged = PagedStubResultData(stub, FIELDS, pages((5, 6), (7, 8)), page_mode="stall")
    with pytest.raises(UpstreamTimeoutError):
        fetch()
    # 会话已作废：下一次请求重新登录并完整返回，而不是复用那条连接。
    stub.paged = PagedStubResultData(stub, FIELDS, pages((5, 6), (7, 8)))
    assert days(fetch()) == [5, 6, 7, 8]
    assert stub.login_count == 2


def test_watchdog_cut_while_fetching_a_page_is_not_reported_as_success(
    stub: SocketStubBaostock,
) -> None:
    """对端已关闭连接时 recv 读到空字节而空转，读超时覆盖不到，只能由看门狗关闭 socket；
    SDK 把这次收发失败同样吞成“没有下一页”。"""
    stub.paged = PagedStubResultData(stub, FIELDS, pages((5, 6), (7, 8)), page_mode="spin")
    with pytest.raises(UpstreamTimeoutError):
        fetch()


def test_upstream_error_while_fetching_a_page_is_returned(stub: SocketStubBaostock) -> None:
    """翻页途中上游明确报错：按错误码返回，不截断、也不冒充超时。"""
    stub.paged = PagedStubResultData(
        stub, FIELDS, pages((5, 6), (7, 8)), page_error_code="10001011"
    )
    with pytest.raises(UpstreamError) as caught:
        fetch()
    assert not isinstance(caught.value, UpstreamTimeoutError)
    assert caught.value.details["reason"] == "blacklisted"


def test_recoverable_error_while_fetching_a_page_is_a_timeout(
    stub: SocketStubBaostock,
) -> None:
    stub.paged = PagedStubResultData(
        stub, FIELDS, pages((5, 6), (7, 8)), page_error_code="10001001"
    )
    with pytest.raises(UpstreamTimeoutError):
        fetch()
