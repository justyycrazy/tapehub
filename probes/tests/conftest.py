"""测试全局 fixture：零网络守卫。

全部自动测试必须零外网、零真实凭据、零 ``.env`` 依赖。这里的守卫拦截**一切**
真实连接，回环地址也不例外：本机回环地址的 127.0.0.1:8000 上可能正运行真实的
TapeHub（框架默认地址），测试一旦漏接 MockTransport 就会静默打到真实服务。
唯一的例外是 asyncio 在 Windows 上创建事件循环自管道时内部发起的回环
``socketpair``——任何测试都不得借此访问真实端口。httpx 的真实传输层同样被封
死，作为第二道防线。
"""

from __future__ import annotations

import socket
import sys
import threading
from collections.abc import Callable
from pathlib import Path
from typing import Any

import httpx
import pytest

TESTS_DIR = Path(__file__).resolve().parent
if str(TESTS_DIR) not in sys.path:  # 让测试模块可以直接 ``import support``
    sys.path.insert(0, str(TESTS_DIR))

from support import sample_snapshot as write_sample_snapshot  # noqa: E402  依赖上面的 sys.path


@pytest.fixture(scope="session")
def sample_snapshot(tmp_path_factory: pytest.TempPathFactory) -> Path:
    """离线样例快照：由 gateway 的真实能力目录样本在测试时派生，整个会话只写一次。"""
    return write_sample_snapshot(tmp_path_factory.mktemp("snapshot") / "capabilities.json")


class NetworkAttempted(AssertionError):
    """测试试图访问网络（含回环上的真实服务）。"""


@pytest.fixture(autouse=True)
def _no_network(monkeypatch: pytest.MonkeyPatch) -> None:
    """自动生效：拦截 connect / connect_ex / create_connection / getaddrinfo 与 httpx 真实传输。"""
    inside_socketpair: set[int] = set()
    original: dict[str, Callable[..., Any]] = {
        name: getattr(socket.socket, name) for name in ("connect", "connect_ex")
    }
    original_pair: Callable[..., Any] = socket.socketpair
    original_getaddrinfo: Callable[..., Any] = socket.getaddrinfo

    def self_pipe_only() -> bool:
        return threading.get_ident() in inside_socketpair

    def refused(what: str) -> Callable[..., Any]:
        def fail(*_args: Any, **_kwargs: Any) -> Any:
            raise NetworkAttempted(f"测试试图{what}；所有 HTTP 必须走 MockTransport")

        return fail

    def connect(self: socket.socket, address: object, *args: Any, **kwargs: Any) -> Any:
        if not self_pipe_only():
            raise NetworkAttempted(f"测试试图建立连接：{address!r}")
        return original["connect"](self, address, *args, **kwargs)

    def connect_ex(self: socket.socket, address: object, *args: Any, **kwargs: Any) -> Any:
        if not self_pipe_only():
            raise NetworkAttempted(f"测试试图建立连接：{address!r}")
        return original["connect_ex"](self, address, *args, **kwargs)

    def socketpair(*args: Any, **kwargs: Any) -> Any:
        thread_id = threading.get_ident()
        inside_socketpair.add(thread_id)
        try:
            return original_pair(*args, **kwargs)
        finally:
            inside_socketpair.discard(thread_id)

    def getaddrinfo(host: object, *args: Any, **kwargs: Any) -> Any:
        if not self_pipe_only():
            raise NetworkAttempted(f"测试试图解析主机：{host!r}")
        return original_getaddrinfo(host, *args, **kwargs)

    def create_connection(address: object, *args: Any, **kwargs: Any) -> Any:
        raise NetworkAttempted(f"测试试图建立连接：{address!r}")

    monkeypatch.setattr(socket.socket, "connect", connect)
    monkeypatch.setattr(socket.socket, "connect_ex", connect_ex)
    monkeypatch.setattr(socket, "socketpair", socketpair)
    monkeypatch.setattr(socket, "getaddrinfo", getaddrinfo)
    monkeypatch.setattr(socket, "create_connection", create_connection)
    monkeypatch.setattr(
        httpx.AsyncHTTPTransport, "handle_async_request", refused("使用 httpx 真实传输")
    )
    monkeypatch.setattr(httpx.HTTPTransport, "handle_request", refused("使用 httpx 真实传输"))
