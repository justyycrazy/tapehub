"""零网络守卫自检：守卫必须拦住一切真实连接，回环与 httpx 真实传输层也不例外。

本机回环地址 127.0.0.1:8000 上可能正运行着真实的 TapeHub（框架默认地址）。守卫若
放行回环，测试一旦漏接 MockTransport 就会静默打到真实服务。本文件固化这条保证。
"""

from __future__ import annotations

import asyncio
import socket

import httpx
import pytest
from conftest import NetworkAttempted


def test_loopback_connections_are_blocked() -> None:
    with pytest.raises(NetworkAttempted):
        socket.create_connection(("127.0.0.1", 8000), timeout=0.2)
    with pytest.raises(NetworkAttempted):
        socket.getaddrinfo("localhost", 8000)


def test_sync_http_transport_is_blocked() -> None:
    with pytest.raises(NetworkAttempted):
        httpx.get("http://127.0.0.1:8000/health", timeout=0.2)


def test_async_http_transport_is_blocked() -> None:
    async def go() -> None:
        async with httpx.AsyncClient() as client:
            await client.get("http://127.0.0.1:8000/health")

    # 事件循环的自管道（内部 socketpair）仍可创建：被拦的只有真实请求
    with pytest.raises(NetworkAttempted):
        asyncio.run(go())


def test_event_loops_still_start_and_close() -> None:
    """守卫不得误伤 asyncio 自身：创建事件循环、起线程池、跑协程都照常可用。"""

    async def go() -> int:
        return await asyncio.to_thread(len, "abcd")

    assert asyncio.run(go()) == 4
