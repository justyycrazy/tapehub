"""测试支撑：内存版 TapeHub、合成行情与可编程响应。

全部为合成数据，不访问任何网络。``FakeTapeHub`` 经 ``httpx.MockTransport`` 接入
真实的 ``TapeHubClient``，使执行器、runner 与 CLI 测试走完整的解析与校验路径。
响应形状由 test_public_samples.py 对照 public_v1/examples 中的真实响应示例校验。
"""

from __future__ import annotations

import asyncio
import copy
import json
import os
from collections.abc import AsyncIterator, Awaitable, Callable, Sequence
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any, cast

import httpx

from tapehub_probes.catalog import (
    Catalog,
    CatalogResponse,
    HealthResponse,
    ProviderView,
    write_snapshot,
)
from tapehub_probes.executor import TapeHubClient
from tapehub_probes.loader import ProviderPlan, build_plan, filter_plan
from tapehub_probes.report import CaseResult, ProviderResult
from tapehub_probes.runner import build_context, run_provider_probe
from tapehub_probes.schema import ProbeFile

ROOT = Path(__file__).resolve().parents[1]
BEIJING = timezone(timedelta(hours=8))
BASE_URL = "http://tapehub.test"
NOW = datetime(2026, 11, 24, 10, 0, 0, tzinfo=BEIJING)
INSTRUMENT = "CN-SSE-600602"
REPOSITORY_ROOT = ROOT.parent
INSTRUMENT_RULES = REPOSITORY_ROOT / "gateway" / "configs" / "instrument_rules.yaml"
RELEASE_VERSION = REPOSITORY_ROOT / "gateway" / "configs" / "version.txt"
PUBLIC_CONTRACTS = REPOSITORY_ROOT / "gateway" / "contracts" / "public_v1"
SAMPLE_SNAPSHOT_BASE_URL = "http://sample.invalid"
SAMPLE_SNAPSHOT_VERSION = "sample-offline"


class NetworkAttempted(AssertionError):
    """测试试图访问网络（含回环上的真实服务）。"""


Responder = Callable[[httpx.Request], "httpx.Response | Awaitable[httpx.Response]"]


def public_api_contract() -> dict[str, Any]:
    return json.loads((PUBLIC_CONTRACTS / "api.json").read_text(encoding="utf-8"))


def public_sample(name: str) -> Any:
    return json.loads((PUBLIC_CONTRACTS / "examples" / f"{name}.json").read_text(encoding="utf-8"))


def public_vocabulary() -> dict[str, Any]:
    return json.loads((PUBLIC_CONTRACTS / "vocabulary.json").read_text(encoding="utf-8"))


def public_schema(name: str) -> dict[str, Any]:
    return json.loads((PUBLIC_CONTRACTS / "schemas" / f"{name}.json").read_text(encoding="utf-8"))


def release_version() -> str:
    """读取 gateway 内嵌的发布版本号单一事实源（configs/version.txt）。"""
    return RELEASE_VERSION.read_text(encoding="utf-8").strip()


def sample_snapshot(path: Path) -> Path:
    """由 gateway 的真实能力目录样本派生离线快照并写入 path。

    Provider 视图原样保留样本内容（含部署态字段）；包络标记为不可路由的离线替身。
    """
    response = CatalogResponse.model_validate(public_sample("capabilities"))
    catalog = Catalog(
        views={view.provider: view for view in response.data},
        origin="snapshot",
        captured_at=NOW,
        base_url=SAMPLE_SNAPSHOT_BASE_URL,
        meta=response.meta,
        health=HealthResponse(
            status="ok",
            service="tapehub",
            version=SAMPLE_SNAPSHOT_VERSION,
            api_version="v1",
            timestamp=NOW,
        ),
    )
    return write_snapshot(path, catalog)


def public_request(name: str) -> dict[str, Any]:
    matches = [item for item in public_api_contract()["requests"] if item["name"] == name]
    assert len(matches) == 1, f"公共契约请求 {name} 缺失或重复"
    return matches[0]


def public_query(name: str) -> dict[str, str]:
    return {item["name"]: item["value"] for item in public_request(name).get("query", [])}


def _within(path: Path, root: Path) -> bool:
    try:
        path.relative_to(root)
    except ValueError:
        return False
    return True


def assert_contract_read(path: object) -> None:
    """契约测试的仓库文件边界：放行 probes 自身、instrument_rules.yaml、
    configs/version.txt、public_v1 与仓库外的路径。"""
    if not isinstance(path, str | bytes | os.PathLike):
        return
    resolved = Path(os.fsdecode(path)).resolve()
    if (
        _within(resolved, ROOT)
        or resolved in (INSTRUMENT_RULES, RELEASE_VERSION)
        or _within(resolved, PUBLIC_CONTRACTS)
        or not _within(resolved, REPOSITORY_ROOT)
    ):
        return
    raise AssertionError(f"契约测试不得打开仓库内非契约路径：{resolved}")


# ---------------------------------------------------------------------------
# 时间与合成行情
# ---------------------------------------------------------------------------


def at(text: str) -> datetime:
    return datetime.fromisoformat(text)


def bar(
    timestamp: datetime,
    close: float = 10.0,
    *,
    open_: float | None = None,
    high: float | None = None,
    low: float | None = None,
    volume: float | None = 1000.0,
    amount: float | None = None,
) -> dict[str, Any]:
    return {
        "timestamp": timestamp.isoformat(),
        "open": open_ if open_ is not None else close,
        "high": high if high is not None else close,
        "low": low if low is not None else close,
        "close": close,
        "volume": volume,
        "amount": amount,
        "extensions": None,
    }


def bars(
    begins: datetime,
    count: int,
    *,
    step: timedelta = timedelta(days=1),
    close: float = 10.0,
    volume: float | None = 1000.0,
) -> list[dict[str, Any]]:
    return [bar(begins + step * index, close, volume=volume) for index in range(count)]


def quote_payload(
    *,
    last_price: float | None = 10.0,
    bid_price1: float | None = 9.99,
    ask_price1: float | None = 10.01,
    volume: float | None = 100.0,
) -> dict[str, Any]:
    """公共 Quote 的全部字段：未指定的盘口与量额为 null（不编造）。"""
    return {
        "timestamp": NOW.isoformat(),
        "last_price": last_price,
        "bid_price1": bid_price1,
        "bid_volume1": None,
        "bid_price2": None,
        "bid_volume2": None,
        "bid_price3": None,
        "bid_volume3": None,
        "bid_price4": None,
        "bid_volume4": None,
        "bid_price5": None,
        "bid_volume5": None,
        "ask_price1": ask_price1,
        "ask_volume1": None,
        "ask_price2": None,
        "ask_volume2": None,
        "ask_price3": None,
        "ask_volume3": None,
        "ask_price4": None,
        "ask_volume4": None,
        "ask_price5": None,
        "ask_volume5": None,
        "volume": volume,
        "amount": None,
        "extensions": None,
    }


def bars_payload(
    *,
    params: httpx.QueryParams | dict[str, str],
    bars: Sequence[dict[str, Any]],
    provider: str | None = None,
    variant: str | None = None,
    partial: bool = False,
    count: int | None = None,
    warnings: Sequence[str] | None = None,
    meta: dict[str, Any] | None = None,
) -> dict[str, Any]:
    """``GET /v1/market/bars`` 成功响应；默认回显请求的 provider / variant / limit。

    ``meta`` 可覆写 meta 的任意字段（用于构造归属或分页回显不符的响应）。
    """
    query = dict(params)
    payload: dict[str, Any] = {
        "data": {
            "instrument": query["instrument"].upper(),
            "asset_type": query["asset_type"],
            "interval": query["interval"],
            "bars": copy.deepcopy(list(bars)),
        },
        "meta": {
            "request_id": "req_test",
            "provider": provider or query["provider"],
            "variant": variant or query["variant"],
            "source_time": None,
            "received_at": NOW.isoformat(),
            "offset": int(query.get("offset", "0")),
            "limit": int(query.get("limit", "500")),
            "count": len(bars) if count is None else count,
            "partial": partial,
        },
        "warnings": list(warnings or []),
    }
    payload["meta"].update(meta or {})
    return payload


def quote_response_payload(
    params: httpx.QueryParams | dict[str, str],
    quote: dict[str, Any],
    *,
    provider: str | None = None,
    variant: str | None = None,
) -> dict[str, Any]:
    query = dict(params)
    return {
        "data": {
            "instrument": query["instrument"].upper(),
            "asset_type": query["asset_type"],
            "quote": quote,
        },
        "meta": {
            "request_id": "req_test",
            "provider": provider or query["provider"],
            "variant": variant or query["variant"],
            "received_at": NOW.isoformat(),
        },
    }


def error_payload(
    code: str, message: str, *, details: dict[str, Any] | None = None
) -> dict[str, Any]:
    """标准错误 envelope。"""
    return {
        "error": {
            "code": code,
            "message": message,
            "request_id": "req_test",
            "details": details or {},
        }
    }


HEALTH: dict[str, Any] = {
    "status": "ok",
    "service": "tapehub",
    "version": "test-version",
    "api_version": "v1",
    "timestamp": NOW.isoformat(),
}


# ---------------------------------------------------------------------------
# SSE
# ---------------------------------------------------------------------------

HEARTBEAT: dict[str, Any] = {"type": "heartbeat", "request_id": "req_test", "ts": NOW.isoformat()}


def sse_frame(event: str, payload: dict[str, Any]) -> bytes:
    """一帧 ``event:`` + ``data:`` JSON + 空行。"""
    return f"event: {event}\ndata: {json.dumps(payload)}\n\n".encode()


def status_frame_payload(
    params: httpx.QueryParams | dict[str, str], status: str = "subscribed"
) -> dict[str, Any]:
    query = dict(params)
    return {
        "status": status,
        "instrument": query["instrument"].upper(),
        "asset_type": query["asset_type"],
        "provider": query["provider"],
    }


def quote_frame_payload(
    params: httpx.QueryParams | dict[str, str],
    quote: dict[str, Any] | None = None,
    *,
    provider: str | None = None,
    variant: str | None = None,
) -> dict[str, Any]:
    query = dict(params)
    return {
        "instrument": query["instrument"].upper(),
        "asset_type": query["asset_type"],
        "quote": quote if quote is not None else quote_payload(),
        "provider": provider or query["provider"],
        "variant": variant or query["variant"],
        "received_at": NOW.isoformat(),
    }


class EndlessSSE(httpx.AsyncByteStream):
    """先发出预置帧，再按间隔永久发送心跳直到被关闭（超时与释放测试用）。"""

    def __init__(self, frames: Sequence[bytes] = (), *, interval: float = 0.02) -> None:
        self._frames = list(frames)
        self._interval = interval
        self.closed = False
        self.heartbeats_sent = 0

    async def __aiter__(self) -> AsyncIterator[bytes]:
        for frame in self._frames:
            yield frame
        heartbeat = sse_frame("heartbeat", HEARTBEAT)
        while True:
            await asyncio.sleep(self._interval)
            self.heartbeats_sent += 1
            yield heartbeat

    async def aclose(self) -> None:
        self.closed = True


# ---------------------------------------------------------------------------
# 内存版 TapeHub
# ---------------------------------------------------------------------------


def json_response(request: httpx.Request, status: int, payload: Any) -> httpx.Response:
    return httpx.Response(status, json=payload, request=request)


def error_response(
    request: httpx.Request,
    status: int,
    code: str,
    message: str,
    *,
    details: dict[str, Any] | None = None,
) -> httpx.Response:
    return json_response(request, status, error_payload(code, message, details=details))


def echo_bars(request: httpx.Request) -> httpx.Response:
    """默认 bars：回显请求维度，返回 5 根 bar；复权价乘系数，使复权对比默认有差异。"""
    params = request.url.params
    factor = {"none": 1.0, "qfq": 0.9, "hfq": 1.1}[params["adjust"]]
    rows = bars(at(params["start"]), 5, close=10.0 * factor)
    return json_response(request, 200, bars_payload(params=params, bars=rows))


def echo_quote(request: httpx.Request) -> httpx.Response:
    return json_response(request, 200, quote_response_payload(request.url.params, quote_payload()))


def echo_stream(request: httpx.Request) -> httpx.Response:
    """默认 SSE：subscribed → 一条 quote → 心跳。"""
    params = request.url.params
    content = sse_frame("status", status_frame_payload(params)) + sse_frame(
        "quote", quote_frame_payload(params)
    )
    return httpx.Response(
        200,
        headers={"content-type": "text/event-stream"},
        content=content,
        request=request,
    )


def stream_response(
    request: httpx.Request, frames: Sequence[bytes], *, stream: EndlessSSE | None = None
) -> httpx.Response:
    """``text/event-stream`` 响应：有限内容或可持续到被关闭的流。"""
    if stream is not None:
        return httpx.Response(
            200, headers={"content-type": "text/event-stream"}, stream=stream, request=request
        )
    return httpx.Response(
        200,
        headers={"content-type": "text/event-stream"},
        content=b"".join(frames),
        request=request,
    )


async def _invoke(responder: Responder, request: httpx.Request) -> httpx.Response:
    result = responder(request)
    if isinstance(result, Awaitable):
        return await result
    return result


class FakeTapeHub:
    """内存版 TapeHub：记录请求，按路由返回可编程响应。"""

    def __init__(
        self, *, catalog: dict[str, Any] | None = None, health: dict[str, Any] | None = None
    ) -> None:
        self.requests: list[httpx.Request] = []
        self.health = copy.deepcopy(health if health is not None else HEALTH)
        self.catalog = copy.deepcopy(catalog if catalog is not None else catalog_payload(DEMO_VIEW))
        self.bars_responder: Responder = echo_bars
        self.quotes_responder: Responder = echo_quote
        self.stream_responder: Responder = echo_stream

    async def handle(self, request: httpx.Request) -> httpx.Response:
        self.requests.append(request)
        path = request.url.path
        if path == "/health":
            return json_response(request, 200, self.health)
        if path == "/v1/capabilities":
            return json_response(request, 200, self.catalog)
        if path == "/v1/market/bars":
            return await _invoke(self.bars_responder, request)
        if path == "/v1/market/quotes":
            return await _invoke(self.quotes_responder, request)
        if path == "/v1/market/quotes/stream":
            return await _invoke(self.stream_responder, request)
        raise AssertionError(f"意外的请求路径：{request.method} {path}")

    def transport(self) -> httpx.MockTransport:
        return httpx.MockTransport(self.handle)

    def client(self, **kwargs: Any) -> TapeHubClient:
        return TapeHubClient(BASE_URL, transport=self.transport(), **kwargs)

    def calls(self, path: str) -> list[dict[str, str]]:
        """某路径全部请求的查询参数（按调用顺序）。"""
        return [dict(request.url.params) for request in self.requests if request.url.path == path]

    def bars_calls(self) -> list[dict[str, str]]:
        return self.calls("/v1/market/bars")


# ---------------------------------------------------------------------------
# 目录与探针文件
# ---------------------------------------------------------------------------

_FIELDS = ["open", "high", "low", "close", "volume", "amount"]


def capability(data_type: str, **fields: Any) -> dict[str, Any]:
    """一条能力声明（默认：CN stock / 变体 demo / rest）。"""
    base: dict[str, Any] = {
        "markets": ["CN"],
        "asset_types": ["stock"],
        "delivery": ["rest"],
        "variants": ["demo"],
        "intervals": [],
        "adjustments": [],
        "fields": list(_FIELDS),
    }
    base.update(fields)
    return {"data_type": data_type, **base}


def interval(
    code: str, *, start: str | None = None, retention_days: int | None = None
) -> dict[str, Any]:
    return {
        "code": code,
        "history": {"start": start, "end": None, "retention_days": retention_days},
    }


DEMO_VIEW: dict[str, Any] = {
    "provider": "demo",
    "enabled": True,
    "runtime_status": "unknown",
    "default_variant": {"stock": "demo"},
    "capabilities": [
        capability("bars", intervals=[interval("PT1M", retention_days=30)], adjustments=["none"]),
        capability(
            "bars",
            intervals=[interval("P1D", start="2010-01-01T00:00:00+08:00")],
            adjustments=["none", "qfq", "hfq"],
        ),
        capability(
            "quotes",
            delivery=["rest", "sse"],
            fields=["timestamp", "last_price", "bid_price1", "ask_price1"],
        ),
    ],
}

MULTI_VIEW: dict[str, Any] = {
    "provider": "multi",
    "enabled": True,
    "runtime_status": "unknown",
    "default_variant": {"stock": "a"},
    "capabilities": [
        capability("bars", variants=["a"], intervals=[interval("P1D")], adjustments=["none"]),
        capability("bars", variants=["b"], intervals=[interval("P1D")], adjustments=["none"]),
        capability("quotes", variants=["a", "b"], fields=["timestamp", "last_price"]),
    ],
}


def catalog_payload(*views: dict[str, Any]) -> dict[str, Any]:
    """``GET /v1/capabilities`` 响应。"""
    return {
        "data": list(views),
        "meta": {
            "request_id": "req_test",
            "generated_at": NOW.isoformat(),
            "catalog_version": "v1",
        },
    }


def view(document: dict[str, Any] | None) -> ProviderView | None:
    return None if document is None else ProviderView.model_validate(document)


def merge(base: dict[str, Any], override: dict[str, Any]) -> dict[str, Any]:
    """递归合并字典（覆盖值为 None 表示删除该键），返回新对象。"""
    result = copy.deepcopy(base)
    for key, value in override.items():
        if value is None:
            result.pop(key, None)
        elif isinstance(value, dict) and isinstance(result.get(key), dict):
            result[key] = merge(result[key], value)
        else:
            result[key] = copy.deepcopy(value)
    return result


def probe_document(**overrides: Any) -> dict[str, Any]:
    """最小可用的探针文件（内存字典形态）：单目标、声明展开、极小节流。"""
    base: dict[str, Any] = {
        "probe": "demo",
        "version": 1,
        "pacing": {"call_interval_s": 0.001, "timeout_s": 5.0, "max_calls": 500},
        "targets": {
            "stock": {
                "instrument": INSTRUMENT,
                "window": {"start": "2025-01-01", "end": "2025-12-31"},
                "min_bars": 3,
                "required_fields": ["close", "volume"],
            }
        },
        "chain": {
            "include_declared": True,
            "skip": [],
            "stream": {"first_status_timeout_s": 0.3, "first_quote_timeout_s": 0.3},
        },
        "raw": [],
        "connection": [],
    }
    return merge(base, overrides)


DEFAULT_VIEW = object()  # 哨兵：区分「缺省用 DEMO_VIEW」与「显式传 None（目录中没有该 Provider）」


ViewArg = dict[str, Any] | None | object


def plan_for(
    document: dict[str, Any],
    provider_view: ViewArg = DEFAULT_VIEW,
    *,
    case_ids: list[str] | None = None,
) -> ProviderPlan:
    """按目录视图展开执行计划；显式传入 ``provider_view=None`` 表示目录中没有该 Provider。"""
    resolved: dict[str, Any] | None = (
        DEMO_VIEW if provider_view is DEFAULT_VIEW else cast("dict[str, Any] | None", provider_view)
    )
    plan = build_plan(ProbeFile.model_validate(document), view(resolved), today=NOW.date())
    return filter_plan(plan, case_ids) if case_ids else plan


async def run_provider_in_loop(
    fake: FakeTapeHub,
    document: dict[str, Any],
    provider_view: ViewArg = DEFAULT_VIEW,
    *,
    env: dict[str, str] | None = None,
    case_ids: list[str] | None = None,
) -> ProviderResult:
    """在当前事件循环里跑完一个 Provider 段（取消类测试自行创建任务）。"""
    client = fake.client()
    try:
        context = build_context(
            plan_for(document, provider_view, case_ids=case_ids),
            client,
            env_lookup=lambda name: (env or {}).get(name),
        )
        return await run_provider_probe(context)
    finally:
        await client.aclose()


def run_provider(
    fake: FakeTapeHub,
    document: dict[str, Any],
    provider_view: ViewArg = DEFAULT_VIEW,
    *,
    env: dict[str, str] | None = None,
    case_ids: list[str] | None = None,
) -> ProviderResult:
    """在独立事件循环里跑完一个 Provider 段（与 CLI 的段隔离方式一致）。"""
    return asyncio.run(
        run_provider_in_loop(fake, document, provider_view, env=env, case_ids=case_ids)
    )


def case_of(result: ProviderResult, case_id: str) -> CaseResult:
    for case in result.cases:
        if case.case_id == case_id:
            return case
    raise AssertionError(f"结果中没有 case {case_id!r}；现有：{[c.case_id for c in result.cases]}")


def verdicts(result: ProviderResult) -> dict[str, str]:
    return {case.case_id: case.verdict for case in result.cases}
