import asyncio
import json
import threading
from types import SimpleNamespace
from typing import Any

import pytest
import uvicorn

import tapehub_adapter_common.app as adapter_app
from tapehub_adapter_common.app import create_app
from tapehub_adapter_common.models import StatusFrame, StreamStatus
from tapehub_adapter_common.server import AdapterServer


def test_adapter_server_prepares_shutdown_before_waiting_for_connections(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    calls: list[str] = []

    async def prepare() -> None:
        calls.append("prepare")

    async def parent_shutdown(self: Any, sockets: Any = None) -> None:
        calls.append("parent")

    monkeypatch.setattr(uvicorn.Server, "shutdown", parent_shutdown)
    server = object.__new__(AdapterServer)
    server.config = SimpleNamespace(
        loaded_app=SimpleNamespace(state=SimpleNamespace(prepare_shutdown=prepare))
    )
    asyncio.run(server.shutdown())
    assert calls == ["prepare", "parent"]


def test_uvicorn_active_stream_finishes_before_shutdown() -> None:
    class Adapter:
        def __init__(self) -> None:
            self.closed = threading.Event()
            self.stopped = False

        async def open_quote_stream(self, _query: Any) -> Any:
            async def events() -> Any:
                yield StatusFrame(status=StreamStatus.SUBSCRIBED)
                while not self.closed.is_set():
                    await asyncio.sleep(0.01)
                yield StatusFrame(status=StreamStatus.UPSTREAM_DISCONNECTED)

            return events()

        def shutdown(self) -> None:
            self.stopped = True
            self.closed.set()

    async def scenario() -> None:
        adapter = Adapter()
        app = create_app("tapehub-tqsdk-adapter", adapter, quote_stream_heartbeat=0.05)
        config = uvicorn.Config(
            app,
            host="127.0.0.1",
            port=0,
            log_config=None,
            timeout_graceful_shutdown=2,
        )
        server = AdapterServer(config)
        serving = asyncio.create_task(server.serve())
        try:
            while not server.started:
                if serving.done():
                    await serving
                await asyncio.sleep(0.01)
            port = server.servers[0].sockets[0].getsockname()[1]
            reader, writer = await asyncio.open_connection("127.0.0.1", port)
            payload = json.dumps(
                {
                    "operation": "get_quote",
                    "asset_type": "contract",
                    "instrument": "CN-SHFE-CU2701",
                    "variant": "tqsdk",
                }
            ).encode()
            writer.write(
                (
                    "POST /internal/v1/quotes/stream HTTP/1.1\r\n"
                    f"Host: 127.0.0.1:{port}\r\n"
                    "Content-Type: application/json\r\n"
                    f"Content-Length: {len(payload)}\r\n\r\n"
                ).encode()
                + payload
            )
            await writer.drain()
            await asyncio.wait_for(reader.readuntil(b'"status":"subscribed"'), 2)
            server.should_exit = True
            remaining = await asyncio.wait_for(reader.read(), 8)
            assert b'"status":"upstream_disconnected"' in remaining
            writer.close()
            await writer.wait_closed()
            await asyncio.wait_for(serving, 8)
            assert adapter.stopped
        finally:
            server.should_exit = True
            if not serving.done():
                serving.cancel()
                await asyncio.gather(serving, return_exceptions=True)

    asyncio.run(scenario())


def test_prepare_shutdown_reuses_one_absolute_deadline(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(adapter_app, "_PREPARE_SHUTDOWN_TIMEOUT", 1.0)
    timeouts: list[float] = []

    async def record_wait(awaitable: Any, timeout: float) -> None:
        timeouts.append(timeout)
        await awaitable
        raise TimeoutError

    monkeypatch.setattr(adapter_app.asyncio, "wait_for", record_wait)

    class Adapter:
        def __init__(self) -> None:
            self.stopped = False

        def shutdown(self) -> None:
            self.stopped = True

    adapter = Adapter()
    app = create_app("tapehub-akshare-adapter", adapter)

    async def scenario() -> None:
        await app.state.prepare_shutdown()
        await app.state.prepare_shutdown()

    asyncio.run(scenario())
    assert len(timeouts) == 2
    assert 0 < timeouts[1] <= timeouts[0] <= 1.0
    assert adapter.stopped
