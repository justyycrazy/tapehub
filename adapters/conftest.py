"""adapter 测试共用的进程级网络边界。"""

import ipaddress
import socket
from collections.abc import Callable

import pytest


def _is_loopback(host: object) -> bool:
    if isinstance(host, bytes):
        host = host.decode(errors="replace")
    text = str(host).split("%", 1)[0]
    if text.lower() == "localhost":
        return True
    try:
        return ipaddress.ip_address(text).is_loopback
    except ValueError:
        return False


@pytest.fixture(autouse=True)
def _block_external_network(monkeypatch: pytest.MonkeyPatch) -> None:
    original: dict[str, Callable[..., object]] = {
        name: getattr(socket.socket, name) for name in ("connect", "connect_ex")
    }
    original_pair = socket.create_connection
    original_dns = socket.getaddrinfo

    def require_loopback(address: object) -> None:
        if isinstance(address, tuple) and address and not _is_loopback(address[0]):
            raise RuntimeError(f"测试试图访问外网：{address!r}")

    def connect(self: socket.socket, address: object, *args: object, **kwargs: object) -> object:
        require_loopback(address)
        return original["connect"](self, address, *args, **kwargs)

    def connect_ex(self: socket.socket, address: object, *args: object, **kwargs: object) -> object:
        require_loopback(address)
        return original["connect_ex"](self, address, *args, **kwargs)

    def create_connection(address: object, *args: object, **kwargs: object) -> object:
        require_loopback(address)
        return original_pair(address, *args, **kwargs)

    def getaddrinfo(host: object, *args: object, **kwargs: object) -> object:
        if not _is_loopback(host):
            raise RuntimeError(f"测试试图解析外部主机：{host!r}")
        return original_dns(host, *args, **kwargs)

    monkeypatch.setattr(socket.socket, "connect", connect)
    monkeypatch.setattr(socket.socket, "connect_ex", connect_ex)
    monkeypatch.setattr(socket, "create_connection", create_connection)
    monkeypatch.setattr(socket, "getaddrinfo", getaddrinfo)
