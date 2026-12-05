import sys
import threading

import pytest
from stub_baostock import StubBaostock

from tapehub_adapter_baostock.adapter import _SESSION_LOCK, BaostockAdapter
from tapehub_adapter_common.errors import UpstreamError
from tapehub_adapter_common.models import BarQuery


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


def test_cancelled_waiter_never_calls_sdk_after_lock(
    monkeypatch: pytest.MonkeyPatch, stub: StubBaostock
) -> None:
    monkeypatch.setitem(sys.modules, "baostock", stub)
    cancel_event = threading.Event()
    started = threading.Event()
    errors: list[BaseException] = []

    def run() -> None:
        started.set()
        try:
            BaostockAdapter()._fetch_sync(query(), cancel_event)
        except BaseException as exc:
            errors.append(exc)

    _SESSION_LOCK.acquire()
    thread = threading.Thread(target=run)
    try:
        thread.start()
        assert started.wait(1)
        cancel_event.set()
    finally:
        _SESSION_LOCK.release()
    thread.join(timeout=2)
    assert not thread.is_alive()
    assert len(errors) == 1 and isinstance(errors[0], UpstreamError)
    assert stub.calls == []
