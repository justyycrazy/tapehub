"""adapter 向 TapeHub 注册、续租和注销的后台生命周期。"""

import asyncio
import http.client
import json
import logging
import os
import random
import socket
import urllib.error
import urllib.request
import uuid
from dataclasses import dataclass, field
from typing import cast, final, override
from urllib.parse import urlsplit, urlunsplit

import anyio.to_thread
from pydantic import BaseModel, model_validator

from tapehub_adapter_common.contract import load_manifest_digest
from tapehub_adapter_common.models import ADAPTER_PROTOCOL_VERSION
from tapehub_adapter_common.zz_generated_models import GeneratedRegistrationResponse, StatusResponse

logger = logging.getLogger("tapehub_adapter.registration")
_MAX_RESPONSE_BYTES = 64 * 1024


@dataclass(frozen=True, slots=True)
class RegistrationConfig:
    provider: str
    gateway_url: str
    advertise_url: str
    token: str
    instance_id: str = field(default_factory=lambda: "adapter_" + uuid.uuid4().hex)
    manifest_digest: str = ""


class RegistrationResponse(GeneratedRegistrationResponse):
    @model_validator(mode="after")
    def validate_lease(self) -> "RegistrationResponse":
        if self.lease_seconds <= self.heartbeat_interval_seconds:
            raise ValueError("lease_seconds must exceed heartbeat_interval_seconds")
        return self


class RegistrationError(Exception):
    pass


class RegistrationTransportError(RegistrationError):
    pass


class RegistrationHTTPError(RegistrationError):
    def __init__(self, status: int) -> None:
        super().__init__(f"gateway returned HTTP {status}")
        self.status: int = status


class UnknownRegistrationError(RegistrationHTTPError):
    pass


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    @override
    def redirect_request(self, *args: object, **kwargs: object) -> None:
        return None


def _root_url(raw: str, name: str) -> str:
    value = raw.strip()
    try:
        parsed = urlsplit(value)
        valid = (
            parsed.scheme in {"http", "https"}
            and bool(parsed.netloc)
            and parsed.hostname is not None
            and parsed.username is None
            and parsed.password is None
            and parsed.path in {"", "/"}
            and not parsed.query
            and not parsed.fragment
        )
        _ = parsed.port
    except ValueError as exc:
        raise ValueError(f"{name} must be an absolute HTTP(S) root URL") from exc
    if not valid:
        raise ValueError(f"{name} must be an absolute HTTP(S) root URL")
    return urlunsplit((parsed.scheme, parsed.netloc, "", "", ""))


def registration_from_env(provider: str) -> RegistrationConfig | None:
    gateway = os.getenv("TAPEHUB_GATEWAY_URL", "").strip()
    if not gateway:
        return None
    advertise = os.getenv("TAPEHUB_ADVERTISE_URL", "").strip()
    if not advertise:
        raise ValueError("TAPEHUB_ADVERTISE_URL is required when TAPEHUB_GATEWAY_URL is set")
    # 默认取 gateway 生成的 manifest，相对进程工作目录；镜像内由 Dockerfile 固定。
    manifest_path = os.getenv(
        "TAPEHUB_ADAPTER_MANIFEST_PATH", "../gateway/contracts/adapter_v1/manifest.json"
    ).strip()
    return RegistrationConfig(
        provider=provider,
        gateway_url=_root_url(gateway, "TAPEHUB_GATEWAY_URL"),
        advertise_url=_root_url(advertise, "TAPEHUB_ADVERTISE_URL"),
        token=os.getenv("TAPEHUB_ADAPTER_REGISTRATION_TOKEN", "").strip(),
        manifest_digest=load_manifest_digest(provider, manifest_path),
    )


@final
class RegistrationSupervisor:
    def __init__(
        self,
        config: RegistrationConfig,
        *,
        request_timeout: float = 3.0,
        initial_backoff: float = 0.2,
        max_backoff: float = 5.0,
    ) -> None:
        if request_timeout <= 0 or initial_backoff <= 0 or max_backoff < initial_backoff:
            raise ValueError("registration timeouts and backoff values are invalid")
        self._config = config
        self._request_timeout = request_timeout
        self._initial_backoff = initial_backoff
        self._max_backoff = max_backoff
        self._opener = urllib.request.build_opener(_NoRedirect())
        self._task: asyncio.Task[None] | None = None
        self._registration_id: str | None = None
        self._heartbeat_interval = 0.0

    def start(self) -> None:
        if self._task is not None:
            raise RuntimeError("registration supervisor is already started")
        self._task = asyncio.create_task(
            self._run(), name=f"tapehub-registration-{self._config.provider}"
        )

    async def stop(self) -> None:
        task = self._task
        if task is None:
            return
        self._task = None
        _ = task.cancel()
        try:
            await task
        except asyncio.CancelledError:
            pass
        registration_id = self._registration_id
        self._registration_id = None
        if registration_id is None:
            return
        try:
            _ = await self._post(
                "/internal/v1/adapters/unregister",
                {"provider": self._config.provider, "registration_id": registration_id},
                StatusResponse,
            )
        except RegistrationTransportError as exc:
            logger.info(
                "adapter unregister failed: provider=%s error=%s http_status=",
                self._config.provider,
                str(exc),
            )
        except RegistrationError as exc:
            logger.warning(
                "adapter unregister failed: provider=%s error=%s http_status=%s",
                self._config.provider,
                str(exc),
                getattr(exc, "status", ""),
            )
        except Exception as exc:
            logger.warning(
                "adapter unregister failed: provider=%s error=%s http_status=",
                self._config.provider,
                type(exc).__name__,
            )

    async def _run(self) -> None:
        backoff = self._initial_backoff
        while True:
            if self._registration_id is None:
                try:
                    session = await self._register()
                except asyncio.CancelledError:
                    raise
                except Exception as exc:
                    logger.warning(
                        "adapter registration failed: provider=%s error=%s http_status=%s",
                        self._config.provider,
                        type(exc).__name__,
                        getattr(exc, "status", ""),
                    )
                    await self._sleep_backoff(backoff)
                    backoff = min(backoff * 2, self._max_backoff)
                    continue
                self._registration_id = session.registration_id
                self._heartbeat_interval = session.heartbeat_interval_seconds
                logger.info("adapter registered: provider=%s", self._config.provider)
            try:
                await self._heartbeat()
            except UnknownRegistrationError:
                self._registration_id = None
                await self._sleep_backoff(backoff)
                backoff = min(backoff * 2, self._max_backoff)
                continue
            except asyncio.CancelledError:
                raise
            except Exception as exc:
                logger.warning(
                    "adapter heartbeat failed: provider=%s error=%s http_status=%s",
                    self._config.provider,
                    type(exc).__name__,
                    getattr(exc, "status", ""),
                )
            else:
                backoff = self._initial_backoff
            await asyncio.sleep(self._heartbeat_interval)

    async def _sleep_backoff(self, backoff: float) -> None:
        await asyncio.sleep(backoff * random.uniform(0.5, 1.0))

    async def _register(self) -> RegistrationResponse:
        return await self._post(
            "/internal/v1/adapters/register",
            {
                "provider": self._config.provider,
                "instance_id": self._config.instance_id,
                "base_url": self._config.advertise_url,
                "protocol_version": ADAPTER_PROTOCOL_VERSION,
                "manifest_digest": self._config.manifest_digest,
            },
            RegistrationResponse,
        )

    async def _heartbeat(self) -> None:
        _ = await self._post(
            "/internal/v1/adapters/heartbeat",
            {
                "provider": self._config.provider,
                "registration_id": self._registration_id,
            },
            StatusResponse,
        )

    async def _post[T: BaseModel](
        self, path: str, payload: dict[str, object], response_type: type[T]
    ) -> T:
        return await anyio.to_thread.run_sync(lambda: self._post_sync(path, payload, response_type))

    def _post_sync[T: BaseModel](
        self, path: str, payload: dict[str, object], response_type: type[T]
    ) -> T:
        request = urllib.request.Request(
            self._config.gateway_url + path,
            data=json.dumps(payload, separators=(",", ":")).encode(),
            headers={
                "Content-Type": "application/json",
                "Accept": "application/json",
                "X-Adapter-Token": self._config.token,
            },
            method="POST",
        )
        try:
            with cast(
                http.client.HTTPResponse, self._opener.open(request, timeout=self._request_timeout)
            ) as response:
                if response.status != 200:
                    raise RegistrationHTTPError(response.status)
                content = response.read(_MAX_RESPONSE_BYTES + 1)
        except urllib.error.HTTPError as exc:
            status = exc.code
            exc.close()
            if status == 404 and path.endswith("/heartbeat"):
                raise UnknownRegistrationError(status) from exc
            raise RegistrationHTTPError(status) from exc
        except (urllib.error.URLError, OSError, socket.timeout, http.client.HTTPException) as exc:
            raise RegistrationTransportError("gateway request failed") from exc
        if len(content) > _MAX_RESPONSE_BYTES:
            raise RegistrationError("gateway response exceeded the size limit")
        try:
            document = cast(object, json.loads(content))
            return response_type.model_validate(document)
        except (ValueError, TypeError) as exc:
            raise RegistrationError("gateway returned an invalid response") from exc
