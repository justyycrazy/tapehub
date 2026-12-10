import socket

import pytest


def test_external_socket_and_dns_are_rejected() -> None:
    with pytest.raises(RuntimeError, match="解析外部主机"):
        socket.getaddrinfo("example.com", 443)
    with pytest.raises(RuntimeError, match="访问外网"):
        socket.create_connection(("192.0.2.1", 443), timeout=0.01)


def test_loopback_socket_is_allowed() -> None:
    listener = socket.socket()
    try:
        listener.bind(("127.0.0.1", 0))
        listener.listen()
        with socket.create_connection(listener.getsockname(), timeout=1):
            connection, _ = listener.accept()
            connection.close()
    finally:
        listener.close()
