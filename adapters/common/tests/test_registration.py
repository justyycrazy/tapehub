import asyncio
import json
import logging
import threading
import time
from collections.abc import Iterator
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any

import pytest
from fastapi.testclient import TestClient

from tapehub_adapter_common.app import create_app
from tapehub_adapter_common.contract import load_manifest_digest
from tapehub_adapter_common.registration import (
    RegistrationConfig,
    RegistrationError,
    RegistrationHTTPError,
    RegistrationSupervisor,
    RegistrationTransportError,
    registration_from_env,
)

TEST_DIGEST = load_manifest_digest(
    "akshare",
    str(
        Path(__file__).resolve().parents[3]
        / "gateway"
        / "contracts"
        / "adapter_v1"
        / "manifest.json"
    ),
)


class GatewayState:
    def __init__(self) -> None:
        self.registration_attempts = 0
        self.registrations: list[dict[str, Any]] = []
        self.heartbeats: list[dict[str, Any]] = []
        self.unregistrations: list[dict[str, Any]] = []
        self.tokens: list[str] = []
        self.disconnect_registrations = 0
        self.conflict_registrations = 0
        self.unknown_heartbeats = 0
        self.disconnect_heartbeats = 0
        self.http_error_heartbeats = 0


@pytest.fixture
def fake_gateway() -> Iterator[tuple[GatewayState, str]]:
    state = GatewayState()

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, format: str, *args: Any) -> None:
            return

        def respond(self, status: int, payload: dict[str, Any]) -> None:
            content = json.dumps(payload).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(content)))
            self.end_headers()
            self.wfile.write(content)

        def do_POST(self) -> None:
            payload = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            state.tokens.append(self.headers.get("X-Adapter-Token", ""))
            if self.path == "/internal/v1/adapters/register":
                state.registration_attempts += 1
                if state.disconnect_registrations > 0:
                    state.disconnect_registrations -= 1
                    self.connection.close()
                    return
                if state.conflict_registrations > 0:
                    state.conflict_registrations -= 1
                    self.respond(409, {"error": {"code": "ADAPTER_INSTANCE_CONFLICT"}})
                    return
                state.registrations.append(payload)
                self.respond(
                    200,
                    {
                        "registration_id": f"reg_{len(state.registrations)}",
                        "heartbeat_interval_seconds": 0.02,
                        "lease_seconds": 0.1,
                    },
                )
                return
            if self.path == "/internal/v1/adapters/heartbeat":
                state.heartbeats.append(payload)
                if state.disconnect_heartbeats > 0:
                    state.disconnect_heartbeats -= 1
                    self.connection.close()
                    return
                if state.http_error_heartbeats > 0:
                    state.http_error_heartbeats -= 1
                    self.respond(503, {"error": {"code": "ADAPTER_REGISTRATION_DISABLED"}})
                    return
                if state.unknown_heartbeats > 0:
                    state.unknown_heartbeats -= 1
                    self.respond(404, {"error": {"code": "ADAPTER_NOT_REGISTERED"}})
                    return
                self.respond(200, {"status": "ok"})
                return
            if self.path == "/internal/v1/adapters/unregister":
                state.unregistrations.append(payload)
                self.respond(200, {"status": "ok"})
                return
            self.respond(404, {"error": {"code": "NOT_FOUND"}})

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield state, f"http://127.0.0.1:{server.server_port}"
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=2)


def config(gateway_url: str) -> RegistrationConfig:
    return RegistrationConfig(
        provider="akshare",
        gateway_url=gateway_url,
        advertise_url="http://tapehub-akshare-adapter:8000",
        token="test-registration-token",
        instance_id="instance-test",
        manifest_digest=TEST_DIGEST,
    )


def supervisor(gateway_url: str) -> RegistrationSupervisor:
    return RegistrationSupervisor(
        config(gateway_url), request_timeout=0.2, initial_backoff=0.01, max_backoff=0.02
    )


async def eventually(predicate: Any, timeout: float = 2.0) -> None:
    deadline = time.monotonic() + timeout
    while not predicate():
        if time.monotonic() >= deadline:
            raise AssertionError("condition was not reached before timeout")
        await asyncio.sleep(0.005)


def test_registration_heartbeat_and_unregister(fake_gateway: tuple[GatewayState, str]) -> None:
    state, url = fake_gateway

    async def scenario() -> None:
        service = supervisor(url)
        service.start()
        await eventually(lambda: len(state.heartbeats) >= 2)
        await service.stop()

    asyncio.run(scenario())
    assert state.registrations == [
        {
            "provider": "akshare",
            "instance_id": "instance-test",
            "base_url": "http://tapehub-akshare-adapter:8000",
            "protocol_version": "adapter_v1",
            "manifest_digest": TEST_DIGEST,
        }
    ]
    assert all(item["registration_id"] == "reg_1" for item in state.heartbeats)
    assert state.unregistrations == [{"provider": "akshare", "registration_id": "reg_1"}]
    assert set(state.tokens) == {"test-registration-token"}


@pytest.mark.parametrize(
    ("error", "level"),
    [
        (RegistrationTransportError("gateway request failed"), logging.INFO),
        (RegistrationHTTPError(503), logging.WARNING),
        (RegistrationError("gateway returned an invalid response"), logging.WARNING),
    ],
)
def test_unregister_logs_safe_message_at_appropriate_level(
    monkeypatch: pytest.MonkeyPatch,
    caplog: pytest.LogCaptureFixture,
    error: RegistrationError,
    level: int,
) -> None:
    caplog.set_level(logging.INFO, logger="tapehub_adapter.registration")
    service = supervisor("http://gateway.invalid")
    calls = []

    async def scenario() -> None:
        service._task = asyncio.create_task(asyncio.sleep(60))
        service._registration_id = "reg_test"

        async def fail(*args: Any, **kwargs: Any) -> Any:
            calls.append((args, kwargs))
            raise error

        monkeypatch.setattr(service, "_post", fail)
        await service.stop()

    asyncio.run(scenario())
    assert len(calls) == 1
    records = [record for record in caplog.records if "adapter unregister failed" in record.message]
    assert len(records) == 1 and records[0].levelno == level
    assert str(error) in caplog.text
    assert "test-registration-token" not in caplog.text


def test_registration_retries_disconnect_and_conflict(
    fake_gateway: tuple[GatewayState, str],
) -> None:
    state, url = fake_gateway
    state.disconnect_registrations = 1
    state.conflict_registrations = 1

    async def scenario() -> None:
        service = supervisor(url)
        service.start()
        await eventually(lambda: len(state.registrations) == 1 and len(state.heartbeats) >= 1)
        await service.stop()

    asyncio.run(scenario())
    assert state.registration_attempts == 3


def test_unknown_heartbeat_reregisters(fake_gateway: tuple[GatewayState, str]) -> None:
    state, url = fake_gateway

    async def scenario() -> None:
        service = supervisor(url)
        service.start()
        await eventually(lambda: len(state.heartbeats) >= 1)
        state.unknown_heartbeats = 1
        await eventually(lambda: len(state.registrations) >= 2)
        await eventually(
            lambda: any(item.get("registration_id") == "reg_2" for item in state.heartbeats)
        )
        await service.stop()

    asyncio.run(scenario())
    assert [item["registration_id"] for item in state.unregistrations] == ["reg_2"]


@pytest.mark.parametrize("failure", ["http", "transport"])
def test_heartbeat_failure_retries_without_reregistration_or_backoff(
    fake_gateway: tuple[GatewayState, str], failure: str
) -> None:
    state, url = fake_gateway

    async def scenario() -> None:
        service = supervisor(url)
        backoffs = []

        async def record_backoff(delay: float) -> None:
            backoffs.append(delay)
            await asyncio.sleep(0)

        service._sleep_backoff = record_backoff
        service.start()
        await eventually(lambda: len(state.heartbeats) >= 1)
        if failure == "http":
            state.http_error_heartbeats = 1
        else:
            state.disconnect_heartbeats = 1
        await eventually(lambda: len(state.heartbeats) >= 3)
        await service.stop()
        assert backoffs == []

    asyncio.run(scenario())
    assert state.registration_attempts == 1
    assert len(state.registrations) == 1


def test_registration_environment(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("TAPEHUB_GATEWAY_URL", raising=False)
    assert registration_from_env("akshare") is None
    monkeypatch.setenv("TAPEHUB_GATEWAY_URL", "http://tapehub:8000/")
    monkeypatch.delenv("TAPEHUB_ADVERTISE_URL", raising=False)
    with pytest.raises(ValueError, match="TAPEHUB_ADVERTISE_URL"):
        registration_from_env("akshare")
    monkeypatch.setenv("TAPEHUB_ADVERTISE_URL", "http://adapter:8000/path")
    with pytest.raises(ValueError, match="TAPEHUB_ADVERTISE_URL"):
        registration_from_env("akshare")
    monkeypatch.setenv("TAPEHUB_ADVERTISE_URL", "http://adapter:8000/")
    monkeypatch.setenv("TAPEHUB_ADAPTER_REGISTRATION_TOKEN", " secret ")
    parsed = registration_from_env("akshare")
    assert parsed is not None
    assert parsed.gateway_url == "http://tapehub:8000"
    assert parsed.advertise_url == "http://adapter:8000"
    assert parsed.token == "secret"
    assert parsed.instance_id
    assert parsed.manifest_digest == TEST_DIGEST


def test_fastapi_lifecycle_runs_registration_and_adapter_shutdown(
    fake_gateway: tuple[GatewayState, str],
) -> None:
    state, url = fake_gateway

    class Adapter:
        stopped = False

        def shutdown(self) -> None:
            self.stopped = True

    adapter = Adapter()
    app = create_app("tapehub-akshare-adapter", adapter, registration=config(url))
    with TestClient(app) as client:
        assert client.get("/health").status_code == 200
        # 网关记录注册早于 adapter 取得 registration_id，等到首个心跳才说明注册在本侧完成；
        # 提前停机会让 stop() 因没有 registration_id 而跳过注销。
        deadline = time.monotonic() + 2
        while not state.heartbeats and time.monotonic() < deadline:
            time.sleep(0.005)
        assert len(state.registrations) == 1
        assert state.heartbeats
    assert adapter.stopped
    assert len(state.unregistrations) == 1


def test_registration_requires_valid_manifest_only_when_gateway_is_enabled(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    missing = str(tmp_path / "missing.json")
    monkeypatch.setenv("TAPEHUB_GATEWAY_URL", "http://tapehub:8000")
    monkeypatch.setenv("TAPEHUB_ADVERTISE_URL", "http://adapter:8000")
    monkeypatch.setenv("TAPEHUB_ADAPTER_MANIFEST_PATH", missing)
    with pytest.raises(ValueError, match="TAPEHUB_ADAPTER_MANIFEST_PATH"):
        registration_from_env("akshare")
    monkeypatch.delenv("TAPEHUB_GATEWAY_URL")
    assert registration_from_env("akshare") is None


def test_repeated_unknown_heartbeats_use_bounded_backoff(
    fake_gateway: tuple[GatewayState, str],
) -> None:
    state, url = fake_gateway
    state.unknown_heartbeats = 3

    async def scenario() -> list[float]:
        service = supervisor(url)
        backoffs: list[float] = []

        async def record_backoff(delay: float) -> None:
            backoffs.append(delay)
            await asyncio.sleep(0)

        service._sleep_backoff = record_backoff
        service.start()
        await eventually(lambda: len(backoffs) >= 3 and len(state.registrations) >= 4)
        await service.stop()
        return backoffs

    backoffs = asyncio.run(scenario())
    assert backoffs[:3] == [0.01, 0.02, 0.02]


def test_registration_backoff_applies_jitter(monkeypatch: pytest.MonkeyPatch) -> None:
    service = supervisor("http://127.0.0.1:1")
    delays: list[float] = []

    async def sleep(delay: float) -> None:
        delays.append(delay)

    monkeypatch.setattr(asyncio, "sleep", sleep)
    monkeypatch.setattr(
        "tapehub_adapter_common.registration.random.uniform", lambda low, high: 0.75
    )
    asyncio.run(service._sleep_backoff(2.0))
    assert delays == [1.5]
