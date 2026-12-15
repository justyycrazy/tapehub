"""远程适配器共用执行边界。"""

import asyncio
import contextvars
import functools
import threading
from collections.abc import AsyncGenerator, Callable
from typing import TypeVar

import anyio

from tapehub_adapter_common.errors import (
    ConcurrencyLimitError,
    ProviderNotImplementedError,
    UnsupportedCapabilityError,
)
from tapehub_adapter_common.models import (
    BarQuery,
    BarsResult,
    QuoteFrame,
    QuoteQuery,
    QuoteResult,
    StatusFrame,
)

_ResultT = TypeVar("_ResultT")


class BaseAdapter:
    def __init__(self, name: str, *, max_inflight: int) -> None:
        if max_inflight < 1:
            raise ValueError("max_inflight must be positive")
        self.name: str = name
        self._thread_limiter: anyio.CapacityLimiter = anyio.CapacityLimiter(max_inflight)

    async def call_in_thread(
        self,
        func: Callable[..., _ResultT],
        /,
        *args: object,
        abandon_on_cancel: bool = True,
    ) -> _ResultT:
        # 额度跟随实际线程生命周期：准入与提交之间没有 await，取消无法插入，
        # 每个额度必然对应一个已提交且必然执行的工作项；请求取消只放弃等待
        # 结果，额度由工作线程结束时唯一释放，max_inflight 始终约束真实执行
        # 的同步 SDK 调用。提交走事件循环默认执行器，本模块依赖 asyncio
        # 事件循环（uvicorn 服务与测试均为 asyncio）。
        borrower = object()
        try:
            self._thread_limiter.acquire_on_behalf_of_nowait(borrower)
        except anyio.WouldBlock:
            raise ConcurrencyLimitError(
                "Adapter execution capacity reached; retry later.",
                details={
                    "provider": self.name,
                    "limit": self._thread_limiter.total_tokens,
                },
            ) from None

        def run_in_thread() -> _ResultT:
            try:
                return func(*args)
            finally:
                self._thread_limiter.release_on_behalf_of(borrower)

        loop = asyncio.get_running_loop()
        context = contextvars.copy_context()
        try:
            future = loop.run_in_executor(None, functools.partial(context.run, run_in_thread))
        except BaseException:
            # 提交失败意味着工作项必然不会执行，此时归还额度。
            self._thread_limiter.release_on_behalf_of(borrower)
            raise

        if abandon_on_cancel:
            # shield：取消只中断等待，不取消已提交的工作项。
            return await asyncio.shield(future)

        # 不放弃等待：吸收取消并等线程结束，之后传播取消，线程结果让位于取消。
        absorbed: asyncio.CancelledError | None = None
        while not future.done():
            try:
                _ = await asyncio.shield(future)
            except asyncio.CancelledError as exc:
                absorbed = exc
        if absorbed is not None:
            raise absorbed
        return future.result()

    async def fetch_bars(
        self, query: BarQuery, cancel_event: threading.Event | None = None
    ) -> BarsResult:
        _ = (query, cancel_event)
        raise ProviderNotImplementedError(
            f"Provider {self.name!r} does not implement bars.",
            details={"provider": self.name},
        )

    async def fetch_quote(
        self, query: QuoteQuery, cancel_event: threading.Event | None = None
    ) -> QuoteResult:
        _ = (query, cancel_event)
        raise ProviderNotImplementedError(
            f"Provider {self.name!r} does not implement quotes.",
            details={"provider": self.name},
        )

    async def open_quote_stream(
        self, query: QuoteQuery
    ) -> AsyncGenerator[StatusFrame | QuoteFrame, None]:
        _ = query
        raise UnsupportedCapabilityError(
            f"Provider {self.name!r} does not implement quote streaming.",
            details={"provider": self.name},
        )

    def shutdown(self) -> None:
        return None
