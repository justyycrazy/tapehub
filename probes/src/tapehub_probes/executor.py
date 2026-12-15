"""公共 API 黑盒执行器：能力目录、bars、quotes 与 SSE 快照流。

每个请求显式携带 provider 与 variant，禁止 ``auto``；响应经归属与公共契约形态校验，
不符记为契约违背（``CONTRACT_VIOLATION``）。错误表示与脱敏纪律见 docs/probes.md。
"""

from __future__ import annotations

import asyncio
import contextlib
import itertools
import json
import logging
import math
import time
from collections.abc import AsyncGenerator, AsyncIterator, Sequence
from dataclasses import dataclass
from datetime import datetime, timedelta
from types import TracebackType
from typing import Annotated, ClassVar, Literal, Never, cast, final

import httpx
from pydantic import (
    AfterValidator,
    BaseModel,
    ConfigDict,
    Field,
    ValidationError,
)

from tapehub_probes import __version__
from tapehub_probes.catalog import (
    CatalogResponse,
    HealthResponse,
    normalize_base_url,
)
from tapehub_probes.redact import SecretMasker, is_secret_name, redact, truncate
from tapehub_probes.schema import (
    QUOTE_FIELDS,
    AssetType,
    AwareDatetime,
    parse_instrument,
)

logger = logging.getLogger(__name__)

USER_AGENT = f"tapehub-probes/{__version__}"
# 公共分页缺省口径见 gateway/docs/api.md。
DEFAULT_PAGE_LIMIT = 500
BEIJING_OFFSET = timedelta(hours=8)
# 错误文本进入证据与日志的长度上限
_ERROR_TEXT_LIMIT = 300


class _Strict(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid")


def _finite(value: float) -> float:
    if not math.isfinite(value):
        raise ValueError("数值必须是有限的 JSON number 或 null（禁止 NaN/Inf）")
    return value


FiniteFloat = Annotated[float, AfterValidator(_finite)]


class Bar(_Strict):
    """公共 bar：缺失、NaN、Inf 统一为 null。"""

    timestamp: AwareDatetime
    open: FiniteFloat | None = None
    high: FiniteFloat | None = None
    low: FiniteFloat | None = None
    close: FiniteFloat | None = None
    volume: FiniteFloat | None = None
    amount: FiniteFloat | None = None
    extensions: dict[str, object] | None = None


class BarsData(_Strict):
    instrument: str
    asset_type: AssetType
    interval: str
    bars: list[Bar]


class BarsMeta(_Strict):
    request_id: str
    provider: str
    variant: str
    source_time: AwareDatetime | None
    received_at: AwareDatetime
    offset: int
    limit: int
    count: int
    partial: bool


class BarsResponse(_Strict):
    """``GET /v1/market/bars`` 成功响应。"""

    data: BarsData
    meta: BarsMeta
    warnings: list[str] = Field(default_factory=list)


class Quote(_Strict):
    """公共 Quote：五档盘口无数据时为 null，不编造。"""

    timestamp: AwareDatetime
    last_price: FiniteFloat | None = None
    bid_price1: FiniteFloat | None = None
    bid_volume1: FiniteFloat | None = None
    bid_price2: FiniteFloat | None = None
    bid_volume2: FiniteFloat | None = None
    bid_price3: FiniteFloat | None = None
    bid_volume3: FiniteFloat | None = None
    bid_price4: FiniteFloat | None = None
    bid_volume4: FiniteFloat | None = None
    bid_price5: FiniteFloat | None = None
    bid_volume5: FiniteFloat | None = None
    ask_price1: FiniteFloat | None = None
    ask_volume1: FiniteFloat | None = None
    ask_price2: FiniteFloat | None = None
    ask_volume2: FiniteFloat | None = None
    ask_price3: FiniteFloat | None = None
    ask_volume3: FiniteFloat | None = None
    ask_price4: FiniteFloat | None = None
    ask_volume4: FiniteFloat | None = None
    ask_price5: FiniteFloat | None = None
    ask_volume5: FiniteFloat | None = None
    volume: FiniteFloat | None = None
    amount: FiniteFloat | None = None
    extensions: dict[str, object] | None = None


class QuoteData(_Strict):
    instrument: str
    asset_type: AssetType
    quote: Quote


class QuoteMeta(_Strict):
    request_id: str
    provider: str
    variant: str
    received_at: AwareDatetime


class QuoteResponse(_Strict):
    """``GET /v1/market/quotes`` 成功响应。"""

    data: QuoteData
    meta: QuoteMeta


StreamStatus = Literal[
    "subscribed", "upstream_disconnected", "recycling", "idle_unsubscribed", "stream_closed"
]


class StatusFrame(_Strict):
    """SSE ``status`` 帧。"""

    status: StreamStatus
    instrument: str
    asset_type: str
    provider: str
    reason: str | None = None


class QuoteFrame(_Strict):
    """SSE ``quote`` 帧：与快照同构，附带归属字段。"""

    instrument: str
    asset_type: str
    quote: Quote
    provider: str
    variant: str
    received_at: AwareDatetime


class HeartbeatFrame(_Strict):
    """SSE ``heartbeat`` 帧：空闲保活。"""

    type: Literal["heartbeat"]
    request_id: str
    ts: AwareDatetime


Frame = StatusFrame | QuoteFrame | HeartbeatFrame


class ErrorBody(_Strict):
    code: str
    message: str
    request_id: str | None = None
    details: dict[str, object] | None = None


class ErrorEnvelope(_Strict):
    """标准错误包络：所有非 200 响应都必须是这个形态。"""

    error: ErrorBody


# ---------------------------------------------------------------------------
# 错误模型
# ---------------------------------------------------------------------------


class CallError(Exception):
    """公共 API 调用失败的安全表示：已脱敏、已截断，可直接写入证据。"""

    kind: ClassVar[str] = "error"

    def __init__(
        self,
        *,
        code: str,
        message: str,
        http_status: int | None = None,
        request_id: str | None = None,
        details: dict[str, object] | None = None,
        masker: SecretMasker | None = None,
    ) -> None:
        super().__init__(f"{code}: {message}")
        self.code: str = code
        self.message: str = truncate(redact(str(message), masker), _ERROR_TEXT_LIMIT)
        self.http_status: int | None = http_status
        self.request_id: str | None = request_id
        self.details: dict[str, object] | None = _safe_details(details, masker)

    def observation(self) -> dict[str, object]:
        return {
            "error_type": self.kind,
            "error_code": self.code,
            "http_status": self.http_status,
            "message": self.message,
            "request_id": self.request_id,
            "details": self.details,
        }


class ApiError(CallError):
    """目标 TapeHub 返回标准错误 envelope。"""

    kind: ClassVar[str] = "api"


class ContractViolation(CallError):
    """响应不符合公共契约（结构、归属、无效 JSON 等）。"""

    kind: ClassVar[str] = "contract"


class CallTimeout(CallError):
    """调用超时。"""

    kind: ClassVar[str] = "timeout"


class TransportFailure(CallError):
    """连接层失败（DNS、拒绝连接、TLS 等）。"""

    kind: ClassVar[str] = "transport"


def _safe_details(
    details: dict[str, object] | None, masker: SecretMasker | None
) -> dict[str, object] | None:
    """错误 details 只保留标量并截断，嵌套结构降级为类型说明。

    凭据样键名（token / api_key / password / signature 等）的值无论形态一律遮蔽：
    目标服务若把凭据写进 details，也不得进入证据。
    """
    if not isinstance(details, dict):
        return None
    safe: dict[str, object] = {}
    for key, value in list(details.items())[:20]:
        label = str(key)[:64]
        if value is not None and is_secret_name(label):
            safe[label] = "***"
        elif isinstance(value, bool) or value is None or isinstance(value, (int, float)):
            safe[label] = value
        elif isinstance(value, str):
            safe[label] = truncate(redact(value, masker), 200)
        else:
            safe[label] = f"<{type(value).__name__}>"
    return safe


def _summary(exc: ValidationError, limit: int = 5) -> str:
    """pydantic 校验错误的位置与原因摘要（不含输入值）。"""
    items = exc.errors(include_url=False)
    parts = [
        ".".join(str(part) for part in item["loc"]) + ": " + item["msg"] for item in items[:limit]
    ]
    if len(items) > limit:
        parts.append(f"（另 {len(items) - limit} 处）")
    return "; ".join(parts)


def _parse[T: BaseModel](model: type[T], payload: object, masker: SecretMasker) -> T:
    try:
        return model.model_validate(payload)
    except ValidationError as exc:
        raise ContractViolation(
            code="CONTRACT_VIOLATION",
            message=f"响应不符合公共契约（{model.__name__}）：{_summary(exc)}",
            masker=masker,
        ) from exc


def _reject_constant(token: str) -> Never:
    raise ValueError(f"非法 JSON 常量 {token}")


# ---------------------------------------------------------------------------
# 请求模型
# ---------------------------------------------------------------------------


def _require_explicit(provider: str, variant: str) -> None:
    if not provider or provider == "auto":
        raise ValueError("provider 必须显式指定，禁止 auto")
    if not variant or variant == "auto":
        raise ValueError("variant 必须显式指定，禁止 auto")


@dataclass(frozen=True, slots=True)
class BarsRequest:
    """``GET /v1/market/bars`` 的全部参数；start/end 为闭区间，必须带时区偏移。"""

    provider: str
    asset_type: str
    instrument: str
    interval: str
    start: datetime
    end: datetime
    adjust: str
    variant: str
    limit: int = DEFAULT_PAGE_LIMIT
    offset: int = 0

    def __post_init__(self) -> None:
        _require_explicit(self.provider, self.variant)
        if self.start.utcoffset() is None or self.end.utcoffset() is None:
            raise ValueError("start/end 必须携带时区偏移")
        if self.start >= self.end:
            raise ValueError("start 必须早于 end")
        if self.limit < 1 or self.offset < 0:
            raise ValueError("limit >= 1 且 offset >= 0")

    def params(self) -> dict[str, str]:
        return {
            "provider": self.provider,
            "asset_type": self.asset_type,
            "instrument": self.instrument,
            "interval": self.interval,
            "start": self.start.isoformat(),
            "end": self.end.isoformat(),
            "adjust": self.adjust,
            "variant": self.variant,
            "offset": str(self.offset),
            "limit": str(self.limit),
        }


@dataclass(frozen=True, slots=True)
class QuoteRequest:
    """``GET /v1/market/quotes`` 与 ``/v1/market/quotes/stream`` 的全部参数。"""

    provider: str
    asset_type: str
    instrument: str
    variant: str

    def __post_init__(self) -> None:
        _require_explicit(self.provider, self.variant)

    def params(self) -> dict[str, str]:
        return {
            "provider": self.provider,
            "asset_type": self.asset_type,
            "instrument": self.instrument,
            "variant": self.variant,
        }


# ---------------------------------------------------------------------------
# 响应归属与契约校验
# ---------------------------------------------------------------------------


def bars_violations(parsed: BarsResponse, request: BarsRequest) -> list[str]:
    """bars 响应与请求的归属/结构一致性；返回违背列表（空表示通过）。"""
    violations: list[str] = []
    if parsed.meta.provider != request.provider:
        violations.append(
            f"meta.provider={parsed.meta.provider!r} 与请求 {request.provider!r} 不符"
        )
    if parsed.meta.variant != request.variant:
        violations.append(f"meta.variant={parsed.meta.variant!r} 与请求 {request.variant!r} 不符")
    expected_code = parse_instrument(request.instrument).code
    if parsed.data.instrument != expected_code:
        violations.append(
            f"data.instrument={parsed.data.instrument!r} 与请求 {expected_code!r} 不符"
        )
    if parsed.data.asset_type != request.asset_type:
        violations.append(
            f"data.asset_type={parsed.data.asset_type!r} 与请求 {request.asset_type!r} 不符"
        )
    if parsed.data.interval != request.interval:
        violations.append(
            f"data.interval={parsed.data.interval!r} 与请求 {request.interval!r} 不符"
        )
    if parsed.meta.offset != request.offset:
        violations.append(f"meta.offset={parsed.meta.offset} 与请求 {request.offset} 不符")
    if parsed.meta.limit != request.limit:
        violations.append(f"meta.limit={parsed.meta.limit} 与请求 {request.limit} 不符")
    if parsed.meta.count != len(parsed.data.bars):
        violations.append(
            f"meta.count={parsed.meta.count} 与实际 bars 数 {len(parsed.data.bars)} 不符"
        )
    if parsed.meta.count > request.limit:
        violations.append(f"count={parsed.meta.count} 超过请求 limit={request.limit}")
    timestamps = [bar.timestamp for bar in parsed.data.bars]
    if any(value < request.start or value > request.end for value in timestamps):
        violations.append("bars 存在请求闭区间之外的 timestamp")
    if any(later <= earlier for earlier, later in itertools.pairwise(timestamps)):
        violations.append("bars 未按 timestamp 严格升序（存在重复或乱序）")
    return violations


def quote_violations(
    request: QuoteRequest, *, provider: str, variant: str, instrument: str, asset_type: str
) -> list[str]:
    """quote 载荷（快照 data/meta 或 SSE quote 帧）与请求的归属一致性。"""
    violations: list[str] = []
    expected_code = parse_instrument(request.instrument).code
    if provider != request.provider:
        violations.append(f"provider={provider!r} 与请求 {request.provider!r} 不符")
    if variant != request.variant:
        violations.append(f"variant={variant!r} 与请求 {request.variant!r} 不符")
    if instrument != expected_code:
        violations.append(f"instrument={instrument!r} 与请求 {expected_code!r} 不符")
    if asset_type != request.asset_type:
        violations.append(f"asset_type={asset_type!r} 与请求 {request.asset_type!r} 不符")
    return violations


def count_non_beijing(timestamps: Sequence[datetime]) -> int:
    """统计不是 +08:00 偏移的时间戳个数（公共契约要求全市场行情时间为北京时间）。"""
    return sum(1 for value in timestamps if value.utcoffset() != BEIJING_OFFSET)


def quote_field_report(quote: Quote, declared_fields: Sequence[str]) -> dict[str, object]:
    """quote 字段观察：只记字段名，不记值。"""
    populated = [
        name
        for name in QUOTE_FIELDS
        if name != "extensions" and getattr(quote, name, None) is not None
    ]
    if quote.extensions:
        populated.append("extensions")
    return {
        "populated_fields": populated,
        "undeclared_populated_fields": [name for name in populated if name not in declared_fields],
        "non_beijing_timestamp": quote.timestamp.utcoffset() != BEIJING_OFFSET,
    }


# ---------------------------------------------------------------------------
# SSE 解码
# ---------------------------------------------------------------------------


MAX_SSE_FRAME_BYTES = 1 << 20


@final
class SseDecoder:
    """逐行 SSE 解码器：按空行分帧，``feed`` 在帧结束时返回 ``(event, data)``。"""

    def __init__(self, masker: SecretMasker | None = None) -> None:
        self._event: str | None = None
        self._data: list[str] = []
        self._frame_bytes = 0
        self._masker = masker

    def feed(self, line: str) -> tuple[str, str] | None:
        self._frame_bytes += len(line.encode("utf-8")) + 1
        if self._frame_bytes > MAX_SSE_FRAME_BYTES:
            raise ContractViolation(
                code="CONTRACT_VIOLATION", message="SSE 帧超过大小上限", masker=self._masker
            )
        if line == "":
            if not self._data:
                self._event = None
                self._frame_bytes = 0
                return None
            frame = (self._event or "message", "\n".join(self._data))
            self._event = None
            self._data = []
            self._frame_bytes = 0
            return frame
        if line.startswith(":"):
            return None  # 注释行
        field, _, value = line.partition(":")
        if value.startswith(" "):
            value = value[1:]
        if field == "event":
            self._event = value
        elif field == "data":
            self._data.append(value)
        return None


async def _bounded_sse_lines(response: httpx.Response, masker: SecretMasker) -> AsyncIterator[str]:
    buffer = bytearray()

    def decode(line: bytes) -> str:
        if len(line) > MAX_SSE_FRAME_BYTES:
            raise ContractViolation(
                code="CONTRACT_VIOLATION", message="SSE 单行超过大小上限", masker=masker
            )
        try:
            return line.decode("utf-8")
        except UnicodeDecodeError as exc:
            raise ContractViolation(
                code="CONTRACT_VIOLATION", message="SSE 行不是有效 UTF-8", masker=masker
            ) from exc

    async for chunk in response.aiter_bytes():
        buffer.extend(chunk)
        while True:
            line_end = -1
            separator_size = 0
            for index, value in enumerate(buffer):
                if value == 10:
                    line_end, separator_size = index, 1
                    break
                if value == 13:
                    if index + 1 == len(buffer):
                        break
                    line_end = index
                    separator_size = 2 if buffer[index + 1] == 10 else 1
                    break
            if line_end < 0:
                break
            line = bytes(buffer[:line_end])
            del buffer[: line_end + separator_size]
            yield decode(line)
        if len(buffer) > MAX_SSE_FRAME_BYTES + 1 or (
            len(buffer) > MAX_SSE_FRAME_BYTES and buffer[-1] != 13
        ):
            raise ContractViolation(
                code="CONTRACT_VIOLATION", message="SSE 单行超过大小上限", masker=masker
            )
    if buffer:
        line = bytes(buffer[:-1] if buffer[-1] == 13 else buffer)
        yield decode(line)


@dataclass(frozen=True, slots=True)
class StreamEvent:
    """一帧已解码的 SSE 事件。"""

    event: str
    payload: Frame


def decode_frame(event: str, data: str, masker: SecretMasker) -> StreamEvent:
    """把一帧 SSE 解析为公共契约模型；未知事件、非法 JSON、多余字段都是契约违背。"""
    try:
        payload = cast(object, json.loads(data, parse_constant=_reject_constant))
    except ValueError as exc:
        raise ContractViolation(
            code="CONTRACT_VIOLATION",
            message=f"SSE {event!r} 帧的 data 不是有效 JSON",
            masker=masker,
        ) from exc
    if event == "status":
        return StreamEvent(event, _parse(StatusFrame, payload, masker))
    if event == "quote":
        return StreamEvent(event, _parse(QuoteFrame, payload, masker))
    if event == "heartbeat":
        return StreamEvent(event, _parse(HeartbeatFrame, payload, masker))
    raise ContractViolation(
        code="CONTRACT_VIOLATION", message=f"未知 SSE 事件类型 {event!r}", masker=masker
    )


@final
class QuoteStream:
    """SSE 快照流的客户端封装：建连校验、逐帧解码、显式释放。

    释放是尽力而为的本地动作：失败不掩盖原始异常，只如实记录 ``released``。
    """

    def __init__(
        self, client: TapeHubClient, request: QuoteRequest, *, connect_timeout: float
    ) -> None:
        self._client = client
        self._request = request
        self._connect_timeout = connect_timeout
        self._context: contextlib.AbstractAsyncContextManager[httpx.Response] | None = None
        self._response: httpx.Response | None = None
        self.status: int | None = None
        self.released = False
        self.release_error: str | None = None
        self.eof = False

    async def __aenter__(self) -> QuoteStream:
        self._context = self._client.stream(
            "GET",
            "/v1/market/quotes/stream",
            params=self._request.params(),
            headers={"Accept": "text/event-stream"},
        )
        try:
            async with asyncio.timeout(self._connect_timeout):
                self._response = await self._context.__aenter__()
        except httpx.TimeoutException as exc:
            await self._release()
            raise CallTimeout(
                code="TIMEOUT", message="SSE 建连超时", masker=self._client.masker
            ) from exc
        except TimeoutError as exc:
            await self._release()
            raise CallTimeout(
                code="TIMEOUT", message="SSE 建连超时", masker=self._client.masker
            ) from exc
        except httpx.HTTPError as exc:
            await self._release()
            raise TransportFailure(
                code="TRANSPORT",
                message=f"{type(exc).__name__}: {exc}",
                masker=self._client.masker,
            ) from exc
        assert self._response is not None
        self.status = self._response.status_code
        if self.status != 200:
            try:
                async with asyncio.timeout(self._connect_timeout):
                    _ = await self._response.aread()
            except (httpx.TimeoutException, TimeoutError) as exc:
                await self._release()
                raise CallTimeout(
                    code="TIMEOUT", message="SSE 错误响应读取超时", masker=self._client.masker
                ) from exc
            error = self._client.error_from_response(self._response)
            await self._release()
            raise error
        content_type = cast(str, self._response.headers.get("content-type", "")).lower()
        if not content_type.startswith("text/event-stream"):
            await self._release()
            raise ContractViolation(
                code="CONTRACT_VIOLATION",
                message=f"SSE 响应的 Content-Type 应为 text/event-stream，实际 {content_type!r}",
                masker=self._client.masker,
            )
        return self

    async def _release(self) -> None:
        """关闭响应与连接；任何释放异常都只记录，不上抛。"""
        context, self._context = self._context, None
        if context is not None:
            try:
                _ = await context.__aexit__(None, None, None)
            except Exception as exc:  # noqa: BLE001 - 释放失败不得掩盖原始异常
                self.release_error = f"{type(exc).__name__}: {exc}"[:200]
        self.released = True

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> None:
        await self._release()

    async def events(self) -> AsyncGenerator[StreamEvent, None]:
        """逐帧产出已解码并按公共契约校验的事件；服务端主动结束流时置 ``eof``。"""
        assert self._response is not None
        decoder = SseDecoder(self._client.masker)
        try:
            async for line in _bounded_sse_lines(self._response, self._client.masker):
                frame = decoder.feed(line)
                if frame is not None:
                    yield decode_frame(frame[0], frame[1], self._client.masker)
        except (httpx.TimeoutException, TimeoutError) as exc:
            raise CallTimeout(
                code="TIMEOUT", message="SSE 中途读取超时", masker=self._client.masker
            ) from exc
        except httpx.HTTPError as exc:
            raise TransportFailure(
                code="TRANSPORT",
                message=f"{type(exc).__name__}: {exc}",
                masker=self._client.masker,
            ) from exc
        self.eof = True


# ---------------------------------------------------------------------------
# 客户端
# ---------------------------------------------------------------------------


@final
class TapeHubClient:
    """目标 TapeHub 公共 API 的异步客户端（每个探针段一个实例，随段销毁）。"""

    def __init__(
        self,
        base_url: str,
        *,
        api_key: str | None = None,
        timeout: float = 30.0,
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self.base_url = normalize_base_url(base_url)
        self.masker = SecretMasker([api_key] if api_key else ())
        headers = {"User-Agent": USER_AGENT}
        # API Key 只经 X-Api-Key 请求头发送，绝不进入 URL、日志或结果文件
        if api_key:
            headers["X-Api-Key"] = api_key
        self._timeout = timeout
        self._http = httpx.AsyncClient(
            base_url=self.base_url,
            headers=headers,
            timeout=httpx.Timeout(timeout, connect=min(10.0, timeout)),
            transport=transport,
            follow_redirects=False,
            trust_env=False,
        )

    @property
    def timeout(self) -> float:
        return self._timeout

    @property
    def is_closed(self) -> bool:
        """底层连接是否已释放（探针段结束时必须为 True）。"""
        return self._http.is_closed

    def stream(
        self,
        method: str,
        path: str,
        *,
        params: dict[str, str],
        headers: dict[str, str],
    ) -> contextlib.AbstractAsyncContextManager[httpx.Response]:
        """发起流式请求；返回的 httpx 流上下文由 ``QuoteStream`` 管理生命周期。"""
        return self._http.stream(method, path, params=params, headers=headers)

    async def aclose(self) -> None:
        await self._http.aclose()

    async def _request_json(self, path: str, params: dict[str, str]) -> dict[str, object]:
        """GET 并要求 HTTP 200 + 有效 JSON；其余情形统一转成 ``CallError``。"""
        started = time.perf_counter()
        try:
            async with asyncio.timeout(self._timeout):
                response = await self._http.get(
                    path, params=params, headers={"Accept": "application/json"}
                )
        except httpx.TimeoutException as exc:
            raise CallTimeout(code="TIMEOUT", message="请求超时", masker=self.masker) from exc
        except TimeoutError as exc:
            raise CallTimeout(code="TIMEOUT", message="请求超时", masker=self.masker) from exc
        except httpx.HTTPError as exc:
            raise TransportFailure(
                code="TRANSPORT",
                message=f"{type(exc).__name__}: {exc}",
                masker=self.masker,
            ) from exc
        # 日志只含路径、provider/variant、状态与耗时；不含查询串与响应体
        logger.debug(
            "GET %s provider=%s variant=%s -> HTTP %s (%.0f ms)",
            path,
            params.get("provider"),
            params.get("variant"),
            response.status_code,
            (time.perf_counter() - started) * 1000,
        )
        if response.status_code != 200:
            raise self.error_from_response(response)
        try:
            return cast(
                dict[str, object], json.loads(response.text, parse_constant=_reject_constant)
            )
        except ValueError as exc:
            raise ContractViolation(
                code="CONTRACT_VIOLATION",
                message=(
                    f"HTTP 200 但响应不是有效 JSON"
                    f"（content-type={response.headers.get('content-type', '')!r}）"
                ),
                masker=self.masker,
            ) from exc

    def error_from_response(self, response: httpx.Response) -> CallError:
        """非 200 响应统一解析：必须是标准错误 envelope，否则是契约违背。"""
        try:
            envelope = ErrorEnvelope.model_validate(
                cast(object, json.loads(response.text, parse_constant=_reject_constant))
            )
        except ValueError:
            return ContractViolation(
                code="CONTRACT_VIOLATION",
                message=f"HTTP {response.status_code} 的响应体不是标准错误 envelope",
                http_status=response.status_code,
                masker=self.masker,
            )
        return ApiError(
            code=envelope.error.code,
            message=envelope.error.message,
            http_status=response.status_code,
            request_id=envelope.error.request_id,
            details=envelope.error.details,
            masker=self.masker,
        )

    async def health(self) -> tuple[HealthResponse | None, str | None]:
        """``GET /health``：部署版本证据；失败不致命，返回说明文字。"""
        try:
            payload = await self._request_json("/health", {})
            return _parse(HealthResponse, payload, self.masker), None
        except CallError as exc:
            return None, f"/health 不可用：{exc.code}: {exc.message}"

    async def capabilities(self) -> CatalogResponse:
        """``GET /v1/capabilities``：只读本地目录，不访问行情上游。"""
        payload = await self._request_json("/v1/capabilities", {})
        return _parse(CatalogResponse, payload, self.masker)

    async def bars(self, request: BarsRequest) -> BarsResponse:
        payload = await self._request_json("/v1/market/bars", request.params())
        parsed = _parse(BarsResponse, payload, self.masker)
        violations = bars_violations(parsed, request)
        if violations:
            raise ContractViolation(
                code="CONTRACT_VIOLATION",
                message="；".join(violations),
                request_id=parsed.meta.request_id,
                masker=self.masker,
            )
        return parsed

    async def quotes(self, request: QuoteRequest) -> QuoteResponse:
        payload = await self._request_json("/v1/market/quotes", request.params())
        parsed = _parse(QuoteResponse, payload, self.masker)
        violations = quote_violations(
            request,
            provider=parsed.meta.provider,
            variant=parsed.meta.variant,
            instrument=parsed.data.instrument,
            asset_type=parsed.data.asset_type,
        )
        if violations:
            raise ContractViolation(
                code="CONTRACT_VIOLATION",
                message="；".join(violations),
                request_id=parsed.meta.request_id,
                masker=self.masker,
            )
        return parsed

    def quote_stream(self, request: QuoteRequest, *, connect_timeout: float) -> QuoteStream:
        return QuoteStream(self, request, connect_timeout=connect_timeout)
