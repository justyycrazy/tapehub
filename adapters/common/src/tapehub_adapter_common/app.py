"""内部 REST/SSE 服务装配；公共客户端契约仍由 TapeHub 负责。"""

import asyncio
import logging
import math
import threading
import uuid
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from datetime import datetime
from typing import Any

from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse, StreamingResponse

from tapehub_adapter_common.errors import AdapterError
from tapehub_adapter_common.models import (
    ADAPTER_PROTOCOL_VERSION,
    CN_TIMEZONE,
    BarQuery,
    BarsResult,
    QuoteQuery,
    QuoteResult,
)
from tapehub_adapter_common.reasons import LOG_SAFE_REASONS, Reason
from tapehub_adapter_common.registration import RegistrationConfig, RegistrationSupervisor
from tapehub_adapter_common.stream import encode_sse

logger = logging.getLogger("tapehub_adapter")

_SAFE_LOG_REASONS = LOG_SAFE_REASONS
_PREPARE_SHUTDOWN_TIMEOUT = 9.0


def _safe_log_reason(value: Any) -> str:
    return value if isinstance(value, str) and value in _SAFE_LOG_REASONS else ""


def _safe_retry_after(value: Any) -> str:
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        return ""
    if not math.isfinite(value) or value < 0:
        return ""
    return f"{value:.3f}"


def _error_body(
    request: Request, code: str, message: str, details: dict[str, Any]
) -> dict[str, Any]:
    return {
        "error": {
            "code": code,
            "message": message,
            "request_id": getattr(request.state, "request_id", ""),
            "details": details,
        }
    }


def create_app(
    service: str,
    adapter: Any,
    *,
    version: str = "0.1.0",
    quote_stream_heartbeat: float | None = None,
    registration: RegistrationConfig | None = None,
) -> FastAPI:
    supervisor: RegistrationSupervisor | None = None
    cleanup_task: asyncio.Task[None] | None = None
    cleanup_deadline: float | None = None

    async def cleanup() -> None:
        try:
            if supervisor is not None:
                await supervisor.stop()
        finally:
            await asyncio.to_thread(adapter.shutdown)

    async def prepare_shutdown() -> None:
        nonlocal cleanup_task, cleanup_deadline
        loop = asyncio.get_running_loop()
        if cleanup_task is None:
            cleanup_task = asyncio.create_task(cleanup())
            cleanup_deadline = loop.time() + _PREPARE_SHUTDOWN_TIMEOUT
        assert cleanup_deadline is not None
        remaining = max(0.0, cleanup_deadline - loop.time())
        try:
            await asyncio.wait_for(asyncio.shield(cleanup_task), timeout=remaining)
        except Exception as exc:
            logger.error("adapter prepare shutdown failed: %s", type(exc).__name__)

    @asynccontextmanager
    async def lifespan(_: FastAPI) -> AsyncIterator[None]:
        nonlocal supervisor
        supervisor = RegistrationSupervisor(registration) if registration is not None else None
        if supervisor is not None:
            supervisor.start()
        try:
            yield
        finally:
            await prepare_shutdown()

    app = FastAPI(docs_url=None, redoc_url=None, openapi_url=None, lifespan=lifespan)
    app.state.prepare_shutdown = prepare_shutdown

    @app.middleware("http")
    async def request_context(request: Request, call_next: Any) -> Any:
        request.state.request_id = "req_" + uuid.uuid4().hex[:24]
        try:
            response = await call_next(request)
        except Exception as exc:
            response = await unexpected_error(request, exc)
        response.headers["X-Request-ID"] = request.state.request_id
        return response

    @app.exception_handler(AdapterError)
    async def adapter_error(request: Request, exc: AdapterError) -> JSONResponse:
        reason = _safe_log_reason(exc.details.get("reason"))
        level = (
            logging.INFO
            if exc.code in ("INVALID_REQUEST", "CONCURRENCY_LIMIT")
            or reason == Reason.PERMISSION_DENIED.value
            else logging.WARNING
        )
        logger.log(
            level,
            "adapter request failed: request_id=%s operation=%s instrument=%s "
            "code=%s status=%d provider=%s upstream_code=%s reason=%s retry_after=%s",
            getattr(request.state, "request_id", ""),
            getattr(request.state, "operation", ""),
            getattr(request.state, "instrument", ""),
            exc.code,
            exc.status,
            exc.details.get("provider", ""),
            exc.details.get("upstream_error_code", exc.details.get("status_code", "")),
            reason,
            _safe_retry_after(exc.details.get("retry_after")),
        )
        return JSONResponse(
            status_code=exc.status,
            content=_error_body(request, exc.code, exc.message, exc.details),
        )

    @app.exception_handler(RequestValidationError)
    async def validation_error(request: Request, _: RequestValidationError) -> JSONResponse:
        return JSONResponse(
            status_code=422,
            content=_error_body(
                request,
                "INVALID_REQUEST",
                "Invalid adapter request.",
                {"reason": Reason.REQUEST_SCHEMA_VALIDATION_FAILED.value},
            ),
        )

    @app.exception_handler(Exception)
    async def unexpected_error(request: Request, exc: Exception) -> JSONResponse:
        logger.error("adapter request failed: %s", type(exc).__name__)
        return JSONResponse(
            status_code=502,
            content=_error_body(request, "UPSTREAM_ERROR", "Adapter upstream request failed.", {}),
        )

    @app.get("/health")
    async def health() -> dict[str, Any]:
        return {
            "status": "ok",
            "service": service,
            "version": version,
            "api_version": ADAPTER_PROTOCOL_VERSION,
            "timestamp": datetime.now(CN_TIMEZONE),
        }

    async def execute_with_disconnect(request: Request, operation: Any) -> Any:
        cancel_event = threading.Event()
        task = asyncio.create_task(operation(cancel_event))

        async def watch_disconnect() -> None:
            while not task.done():
                if await request.is_disconnected():
                    cancel_event.set()
                    task.cancel()
                    return
                await asyncio.sleep(0.05)

        watcher = asyncio.create_task(watch_disconnect())
        try:
            return await task
        finally:
            watcher.cancel()
            await asyncio.gather(watcher, return_exceptions=True)

    @app.post("/internal/v1/bars", response_model=BarsResult)
    async def bars(query: BarQuery, request: Request) -> Any:
        request.state.operation = query.operation
        request.state.instrument = query.instrument.code
        return await execute_with_disconnect(
            request, lambda cancel_event: adapter.fetch_bars(query, cancel_event=cancel_event)
        )

    @app.post("/internal/v1/quotes", response_model=QuoteResult)
    async def quotes(query: QuoteQuery, request: Request) -> Any:
        request.state.operation = query.operation
        request.state.instrument = query.instrument.code
        return await execute_with_disconnect(
            request, lambda cancel_event: adapter.fetch_quote(query, cancel_event=cancel_event)
        )

    if quote_stream_heartbeat is not None:

        @app.post("/internal/v1/quotes/stream")
        async def quotes_stream(query: QuoteQuery, request: Request) -> Any:
            request.state.operation = query.operation
            request.state.instrument = query.instrument.code
            events = await adapter.open_quote_stream(query)
            return StreamingResponse(
                encode_sse(events, quote_stream_heartbeat),
                media_type="text/event-stream",
                headers={
                    "Cache-Control": "no-cache",
                    "Connection": "keep-alive",
                    "X-Accel-Buffering": "no",
                },
            )

    return app
