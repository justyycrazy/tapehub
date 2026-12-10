"""内部 quotes SSE 的有界缓冲与帧编码。"""

import asyncio
import logging
from collections import deque
from collections.abc import AsyncGenerator
from datetime import datetime

from tapehub_adapter_common.models import (
    CN_TIMEZONE,
    HeartbeatFrame,
    QuoteFrame,
    StatusFrame,
    StreamStatus,
)

logger = logging.getLogger("tapehub_adapter.stream")
BusinessFrame = StatusFrame | QuoteFrame


class StreamBuffer:
    """单事件循环内使用；缓冲语义见 adapters/docs/protocol.md。"""

    def __init__(self, quote_limit: int) -> None:
        if quote_limit < 1:
            raise ValueError("quote_limit must be positive")
        self._quote_limit = quote_limit
        self._items: deque[BusinessFrame] = deque()
        self._signal = asyncio.Event()
        self._closed = False

    def put(self, frame: BusinessFrame) -> None:
        if self._closed:
            return
        if isinstance(frame, QuoteFrame):
            quotes = sum(isinstance(item, QuoteFrame) for item in self._items)
            if quotes >= self._quote_limit:
                for index, item in enumerate(self._items):
                    if isinstance(item, QuoteFrame):
                        del self._items[index]
                        break
        self._items.append(frame)
        self._signal.set()

    async def get(self) -> BusinessFrame | None:
        while not self._items:
            if self._closed:
                return None
            self._signal.clear()
            await self._signal.wait()
        return self._items.popleft()

    def close(self) -> None:
        self._closed = True
        self._signal.set()


def encode_frame(frame: BusinessFrame | HeartbeatFrame) -> bytes:
    if isinstance(frame, StatusFrame):
        event = "status"
    elif isinstance(frame, QuoteFrame):
        event = "quote"
    else:
        event = "heartbeat"
    return f"event: {event}\ndata: {frame.model_dump_json()}\n\n".encode()


async def encode_sse(
    events: AsyncGenerator[BusinessFrame, None], heartbeat_seconds: float
) -> AsyncGenerator[bytes, None]:
    """等待业务事件期间发保活帧，不取消正在等待的生成器。"""
    pending: asyncio.Task[BusinessFrame] | None = None
    try:
        while True:
            if pending is None:
                pending = asyncio.create_task(events.__anext__())
            done, _ = await asyncio.wait({pending}, timeout=heartbeat_seconds)
            if not done:
                yield encode_frame(HeartbeatFrame(ts=datetime.now(CN_TIMEZONE)))
                continue
            try:
                frame = pending.result()
            except StopAsyncIteration:
                return
            except Exception as exc:
                logger.warning("adapter quote stream failed: %s", type(exc).__name__)
                yield encode_frame(StatusFrame(status=StreamStatus.UPSTREAM_DISCONNECTED))
                return
            finally:
                pending = None
            yield encode_frame(frame)
    finally:
        if pending is not None:
            if not pending.done():
                pending.cancel()
            await asyncio.gather(pending, return_exceptions=True)
        await events.aclose()
