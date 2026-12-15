"""BaseAdapter 并发额度生命周期测试：额度跟随实际线程，取消不提前归还。

协议要求各服务使用有界并发（adapters/docs/protocol.md）。覆盖三类取消时序：
线程运行中取消、工作项已提交但尚未被线程取走时取消、不放弃等待路径的取消。
"""

import asyncio
import concurrent.futures
import threading
import time
from typing import Any

import pytest

from tapehub_adapter_common.base import BaseAdapter
from tapehub_adapter_common.errors import ConcurrencyLimitError

GRACE = 5.0


async def wait_until(predicate: Any, timeout: float = GRACE) -> bool:
    deadline = time.monotonic() + timeout
    while not predicate():
        if time.monotonic() > deadline:
            return False
        await asyncio.sleep(0.01)
    return True


def test_cancelled_request_keeps_the_slot_until_the_thread_finishes() -> None:
    adapter = BaseAdapter("stub", max_inflight=1)
    first_started = threading.Event()
    first_release = threading.Event()
    first_finished = threading.Event()

    def first_call() -> str:
        first_started.set()
        assert first_release.wait(GRACE), "release stub never set"
        first_finished.set()
        return "first"

    def second_call() -> str:
        return "second"

    async def scenario() -> None:
        task = asyncio.ensure_future(adapter.call_in_thread(first_call))
        assert await wait_until(first_started.is_set), "first call never started"

        task.cancel()
        await asyncio.gather(task, return_exceptions=True)

        # 取消只放弃等待结果：线程仍在执行，额度必须保持占用。
        assert adapter._thread_limiter.borrowed_tokens == 1

        # 额度被占用时第二个请求被拒绝，且不会启动新的工作线程。
        with pytest.raises(ConcurrencyLimitError):
            await adapter.call_in_thread(second_call)

        # 线程结束后额度归还，后续请求恢复正常准入。
        first_release.set()
        assert await wait_until(lambda: adapter._thread_limiter.borrowed_tokens == 0)
        assert first_finished.is_set()
        assert await adapter.call_in_thread(second_call) == "second"

    asyncio.run(scenario())


def test_cancellation_while_dispatch_pending_keeps_the_slot() -> None:
    """工作项已提交、尚未被线程取走时取消：额度保持占用且工作项仍会被执行。"""
    adapter = BaseAdapter("stub", max_inflight=1)
    busy_started = threading.Event()
    busy_release = threading.Event()
    first_started = threading.Event()
    first_release = threading.Event()
    second_started = threading.Event()

    def busy() -> None:
        busy_started.set()
        busy_release.wait(GRACE)

    def first() -> str:
        first_started.set()
        first_release.wait(GRACE)
        return "first"

    def second() -> str:
        second_started.set()
        return "second"

    async def scenario() -> None:
        loop = asyncio.get_running_loop()
        executor = concurrent.futures.ThreadPoolExecutor(max_workers=1)
        loop.set_default_executor(executor)
        try:
            # 占住唯一工作线程，使后续提交的工作项停在派发队列中。
            executor.submit(busy)
            assert busy_started.wait(GRACE), "busy job never occupied the executor"

            task = asyncio.ensure_future(adapter.call_in_thread(first))
            await asyncio.sleep(0)
            assert not first_started.is_set(), "first work item was picked up too early"

            task.cancel()
            await asyncio.gather(task, return_exceptions=True)

            # 取消不能释放额度，也不能丢弃已提交的工作项。
            assert adapter._thread_limiter.borrowed_tokens == 1
            with pytest.raises(ConcurrencyLimitError):
                await adapter.call_in_thread(second)
            assert not second_started.is_set()

            busy_release.set()
            first_release.set()
            assert await wait_until(lambda: adapter._thread_limiter.borrowed_tokens == 0)
            assert first_started.is_set()
            assert await adapter.call_in_thread(second) == "second"
        finally:
            busy_release.set()
            first_release.set()

    asyncio.run(scenario())


def test_non_abandon_call_waits_for_the_thread_before_propagating_cancellation() -> None:
    """abandon_on_cancel=False：取消被吸收到线程完成之后才传播，期间额度保持占用。"""
    adapter = BaseAdapter("stub", max_inflight=1)
    started = threading.Event()
    release = threading.Event()
    finished = threading.Event()

    def blocking() -> str:
        started.set()
        release.wait(GRACE)
        finished.set()
        return "done"

    async def scenario() -> None:
        task = asyncio.ensure_future(adapter.call_in_thread(blocking, abandon_on_cancel=False))
        assert await wait_until(started.is_set)

        task.cancel()
        await asyncio.sleep(0.05)
        # 取消在线程完成前不得传播，额度保持占用。
        assert not task.done()
        assert adapter._thread_limiter.borrowed_tokens == 1

        release.set()
        await asyncio.gather(task, return_exceptions=True)
        assert task.cancelled()
        assert finished.is_set()
        assert adapter._thread_limiter.borrowed_tokens == 0

    asyncio.run(scenario())
