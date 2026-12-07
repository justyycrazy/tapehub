"""公共 API 契约测试：探针的严格模型必须与 TapeHub 公共契约逐项一致。

直接解析同仓 ``gateway/docs/api.md``（只读，不 import 任何 TapeHub 源码）；文档是示例与
请求行的唯一一份拷贝。只读取代码块与表格——请求行、示例 JSON、SSE 帧表与状态表、
错误码表——不匹配散文；文档缺失即失败。词表与枚举对照 public_v1 夹具，
见 test_public_vocabulary.py。

全部测试零外网：响应经 ``httpx.MockTransport`` 由内存版 TapeHub 提供。
"""

from __future__ import annotations

import asyncio
import copy
import dataclasses
import json
import re
import typing
from collections.abc import Callable
from datetime import datetime
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, urlsplit

import httpx
import pytest
from pydantic import ValidationError

from support import FakeTapeHub, error_response, json_response, quote_payload
from tapehub_probes.catalog import HealthResponse, ProviderView, load_snapshot
from tapehub_probes.executor import (
    ApiError,
    Bar,
    BarsData,
    BarsMeta,
    BarsRequest,
    BarsResponse,
    ContractViolation,
    ErrorEnvelope,
    HeartbeatFrame,
    Quote,
    QuoteData,
    QuoteFrame,
    QuoteMeta,
    QuoteRequest,
    SseDecoder,
    StatusFrame,
    StreamStatus,
    TapeHubClient,
    bars_violations,
    decode_frame,
)
from tapehub_probes.redact import SecretMasker
from tapehub_probes.schema import ASSET_TYPES, BEIJING, validate_interval

ROOT = Path(__file__).resolve().parents[2]
DOC = ROOT.parent / "gateway" / "docs" / "api.md"
SAMPLE = ROOT / "tests" / "fixtures" / "catalog_sample.json"


# ---------------------------------------------------------------------------
# 文档解析（只读）与调用辅助
# ---------------------------------------------------------------------------


@dataclasses.dataclass(frozen=True)
class Documented:
    """文档给出的示例与请求行；文档是它们唯一的一份拷贝。"""

    health: dict[str, Any]
    bars: dict[str, Any]
    error: dict[str, Any]
    bars_request: str
    quotes_request: str
    stream_request: str
    stream_headers: list[str]


@pytest.fixture(scope="module")
def doc() -> str:
    assert DOC.is_file(), f"缺少公共 API 契约文档：{DOC}"
    return DOC.read_text(encoding="utf-8")


@pytest.fixture(scope="module")
def examples(doc: str) -> Documented:
    def json_example(title: str) -> dict[str, Any]:
        (block,) = fenced(section(doc, title), "json")
        return json.loads(block)

    def request_line(title: str) -> str:
        (line,) = request_lines(section(doc, title))
        return line

    stream_lines = [
        line.strip()
        for block in fenced(section(doc, "实时快照流（SSE）"), "http")
        for line in block.splitlines()
        if line.strip()
    ]
    return Documented(
        health=json_example("健康检查"),
        bars=json_example("历史 K 线"),
        error=json_example("错误处理"),
        bars_request=request_line("历史 K 线"),
        quotes_request=request_line("实时快照"),
        stream_request=next(line for line in stream_lines if line.startswith("GET ")),
        stream_headers=[line for line in stream_lines if not line.startswith("GET ")],
    )


def section(text: str, title: str) -> str:
    """``<title>`` 标题到下一个同级或更高级标题之间的正文。"""
    start = re.search(rf"^(#{{2,6}})[ \t]+{re.escape(title)}[ \t]*$", text, re.M)
    assert start, f"契约文档缺少标题：{title}"
    end = re.search(rf"^#{{2,{len(start[1])}}} ", text[start.end() :], re.M)
    return text[start.end() : start.end() + end.start()] if end else text[start.end() :]


def fenced(text: str, language: str) -> list[str]:
    return re.findall(rf"^```{language}[ \t]*\n(.*?)^```[ \t]*$", text, re.M | re.S)


def request_lines(text: str) -> list[str]:
    return [
        line.strip()
        for block in fenced(text, "http")
        for line in block.splitlines()
        if line.startswith("GET ")
    ]


def tables(text: str) -> list[list[list[str]]]:
    """章节内各 Markdown 表格的单元格（去掉分隔行，保留表头）。"""
    result: list[list[list[str]]] = []
    rows: list[list[str]] = []
    for line in text.splitlines():
        if not line.startswith("|"):
            if rows:
                result.append(rows)
                rows = []
            continue
        cells = [cell.strip() for cell in line.strip("|").split("|")]
        if all(set(cell) <= set("-: ") for cell in cells):
            continue
        rows.append(cells)
    if rows:
        result.append(rows)
    assert result, "契约文档中的表格不见了"
    return result


def table(text: str) -> list[list[str]]:
    """章节里的第一张表格。"""
    return tables(text)[0]


def table_with_header(text: str, *header: str) -> list[list[str]]:
    """表头与 ``header`` 一致的那张表格。"""
    for rows in tables(text):
        if rows[0] == list(header):
            return rows
    raise AssertionError(f"契约文档缺少表格：{' | '.join(header)}")


def untick(cell: str) -> str:
    return cell.strip().removeprefix("`").removesuffix("`")


def backticks(text: str, pattern: str = r"`([A-Za-z0-9_-]+)`") -> list[str]:
    return re.findall(pattern, text)


def query_of(line: str) -> dict[str, str]:
    """请求行里的查询参数（单值）；``+`` 是时区偏移的字面量而非空格。"""
    query = urlsplit(line.removeprefix("GET ")).query.replace("+", "%2B")
    return {key: values[0] for key, values in parse_qs(query).items()}


def documented_bars_request(examples: Documented) -> BarsRequest:
    """文档示例请求：可选参数取文档给出的缺省（stock 缺省 qfq；variant 与 Provider 同名）。"""
    params = query_of(examples.bars_request)
    return BarsRequest(
        provider=params["provider"],
        asset_type=params["asset_type"],
        instrument=params["instrument"],
        interval=params["interval"],
        start=datetime.fromisoformat(params["start"]),
        end=datetime.fromisoformat(params["end"]),
        adjust="qfq",
        variant="ths",
        limit=int(params["limit"]),
        offset=int(params["offset"]),
    )


def stream_request(examples: Documented) -> QuoteRequest:
    params = query_of(examples.stream_request)
    return QuoteRequest(
        provider=params["provider"],
        asset_type=params["asset_type"],
        instrument=params["instrument"],
        variant="tiingo",
    )


def call[T](
    fake: FakeTapeHub, operation: Callable[[TapeHubClient], Any], *, api_key: str | None = None
) -> T:
    """在独立事件循环里对内存版 TapeHub 执行一次操作。"""

    async def go() -> T:
        client = fake.client(api_key=api_key) if api_key else fake.client()
        try:
            return await operation(client)
        finally:
            await client.aclose()

    return asyncio.run(go())


def rejecting(status: int, code: str, message: str) -> Callable[[httpx.Request], httpx.Response]:
    def responder(request: httpx.Request) -> httpx.Response:
        return error_response(request, status, code, message)

    return responder


# ---------------------------------------------------------------------------
# 健康检查
# ---------------------------------------------------------------------------


def test_document_health_example_matches_the_contract_model(examples: Documented) -> None:
    parsed = HealthResponse.model_validate(examples.health)
    assert (parsed.status, parsed.service, parsed.api_version) == ("ok", "tapehub", "v1")


def test_health_is_fetched_without_parameters_and_failure_is_not_fatal() -> None:
    fake = FakeTapeHub()
    health, note = call(fake, lambda client: client.health())
    assert health is not None and health.version and note is None
    assert [(r.method, r.url.path) for r in fake.requests] == [("GET", "/health")]

    broken = FakeTapeHub(health={"oops": True})
    health, note = call(broken, lambda client: client.health())
    assert health is None and note is not None and "CONTRACT_VIOLATION" in note


# ---------------------------------------------------------------------------
# 历史 K 线
# ---------------------------------------------------------------------------


def test_document_bars_example_matches_the_strict_response_model(examples: Documented) -> None:
    parsed = BarsResponse.model_validate(examples.bars)
    assert [bar.close for bar in parsed.data.bars] == [10.05]
    # 字段集与文档示例逐项一致：不多不少
    assert set(examples.bars) == set(BarsResponse.model_fields)
    assert set(examples.bars["data"]) == set(BarsData.model_fields)
    assert set(examples.bars["meta"]) == set(BarsMeta.model_fields)
    assert set(examples.bars["data"]["bars"][0]) == set(Bar.model_fields)


def test_document_bars_example_is_a_consistent_response(examples: Documented) -> None:
    """示例必须是一份自洽的响应：归属与计数校验对它不报违背。"""
    parsed = BarsResponse.model_validate(examples.bars)
    assert bars_violations(parsed, documented_bars_request(examples)) == []


def test_bars_contract_has_no_total_field(examples: Documented) -> None:
    """文档：结果按 timestamp 升序后切片，「不返回 total」——出现即契约违背。"""
    payload = copy.deepcopy(examples.bars)
    payload["meta"]["total"] = 1000
    with pytest.raises(ValidationError):
        BarsResponse.model_validate(payload)


def test_non_finite_numbers_are_rejected_not_coerced(examples: Documented) -> None:
    """文档：缺失、NaN、Inf 统一为 JSON null，不用 0 冒充——出现 NaN 即契约违背。"""
    text = json.dumps(examples.bars)
    assert text.count('"close": 10.05') == 1
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: httpx.Response(
        200,
        text=text.replace('"close": 10.05', '"close": NaN'),
        headers={"content-type": "application/json"},
        request=request,
    )
    with pytest.raises(ContractViolation):
        call(fake, lambda client: client.bars(documented_bars_request(examples)))


def test_documented_bars_request_maps_onto_an_explicit_probe_request(examples: Documented) -> None:
    params = query_of(examples.bars_request)
    assert set(params) == {
        "provider",
        "asset_type",
        "instrument",
        "interval",
        "start",
        "end",
        "offset",
        "limit",
    }
    request = documented_bars_request(examples)
    # 文档里 adjust / variant 可选且有缺省值；探针恒显式携带，永不依赖服务端缺省
    assert set(request.params()) == set(params) | {"adjust", "variant"}
    assert request.params()["adjust"] == "qfq" and request.params()["variant"] == "ths"


def test_documented_bars_request_round_trips_through_the_public_api(examples: Documented) -> None:
    fake = FakeTapeHub()
    request = documented_bars_request(examples)
    response = call(fake, lambda client: client.bars(request))
    assert response.meta.provider == response.meta.variant == "ths"
    assert fake.bars_calls() == [request.params()]


@pytest.mark.parametrize(
    "change",
    [
        {"provider": "auto"},
        {"variant": "auto"},
        {"variant": ""},
        {"start": datetime(2026, 1, 1)},  # 纯日期 / 裸时间：没有时区偏移
        {"start": datetime(2026, 1, 31, tzinfo=BEIJING)},  # start 必须早于 end
        {"limit": 0},  # limit ≥ 1
        {"offset": -1},  # offset ≥ 0
    ],
)
def test_bars_request_enforces_documented_parameter_rules(
    examples: Documented, change: dict[str, Any]
) -> None:
    with pytest.raises(ValueError):
        dataclasses.replace(documented_bars_request(examples), **change)


# ---------------------------------------------------------------------------
# 实时快照
# ---------------------------------------------------------------------------


def test_quote_request_carries_only_the_documented_parameters(examples: Documented) -> None:
    assert set(query_of(examples.quotes_request)) == {"provider", "asset_type", "instrument"}
    request = QuoteRequest(
        provider="futunn", asset_type="stock", instrument="US-NASDAQ-AAPL", variant="futunn"
    )
    # 文档：快照参数只有 provider / asset_type / instrument / variant，
    # 无 interval、adjust、时间范围或分页
    assert set(request.params()) == {"provider", "asset_type", "instrument", "variant"}


def test_quote_response_envelope_matches_the_documented_fields() -> None:
    # 文档：data 包含 instrument、asset_type、quote；
    #       meta 包含 request_id、实际 provider/variant 和 received_at
    assert set(QuoteData.model_fields) == {"instrument", "asset_type", "quote"}
    assert set(QuoteMeta.model_fields) == {"request_id", "provider", "variant", "received_at"}


def test_quote_missing_book_levels_are_null_not_fabricated() -> None:
    """文档：五档盘口无数据时为 null，不编造。"""
    quote = Quote.model_validate(quote_payload())
    assert (quote.last_price, quote.bid_price1, quote.ask_price1) == (10.0, 9.99, 10.01)
    assert quote.bid_price5 is None and quote.ask_volume5 is None


def test_stream_quote_frame_is_isomorphic_to_the_snapshot_quote() -> None:
    """文档：quote 帧「与快照同构」。"""
    frame_quote = QuoteFrame.model_fields["quote"].annotation
    snapshot_quote = QuoteData.model_fields["quote"].annotation
    assert frame_quote is snapshot_quote


# ---------------------------------------------------------------------------
# 实时快照流（SSE）
# ---------------------------------------------------------------------------


def test_documented_stream_request_reaches_the_documented_path(examples: Documented) -> None:
    assert examples.stream_headers == ["Accept: text/event-stream"]
    params = query_of(examples.stream_request)
    request = stream_request(examples)
    fake = FakeTapeHub()

    async def collect(client: TapeHubClient) -> list[str]:
        async with client.quote_stream(request, connect_timeout=1.0) as stream:
            return [event.event async for event in stream.events()]

    assert call(fake, collect) == ["status", "quote"]
    (sent,) = fake.requests
    path = urlsplit(examples.stream_request.removeprefix("GET ")).path
    assert (sent.method, sent.url.path) == ("GET", path)
    assert dict(sent.url.params) == request.params()
    assert set(request.params()) == set(params) | {"variant"}
    assert sent.headers["accept"] == "text/event-stream"


def test_sse_frame_table_matches_contract_models(doc: str) -> None:
    header, *rows = table(section(doc, "实时快照流（SSE）"))
    assert header[:2] == ["event", "data"]
    models: dict[str, type] = {
        "status": StatusFrame,
        "quote": QuoteFrame,
        "heartbeat": HeartbeatFrame,
    }
    assert [row[0] for row in rows] == list(models)
    for event, cell, _meaning in rows:
        assert backticks(cell, r"`\{([a-z_,]+)\}`") == [",".join(models[event].model_fields)]


def test_sse_status_table_matches_stream_status(doc: str) -> None:
    _header, *rows = table_with_header(
        section(doc, "实时快照流（SSE）"), "status", "是否终态", "含义"
    )
    assert [untick(row[0]) for row in rows] == list(typing.get_args(StreamStatus))


def test_frame_layout_is_event_data_json_and_a_blank_line() -> None:
    decoder = SseDecoder()
    masker = SecretMasker()
    wire = (
        "event: status\n"
        'data: {"status":"subscribed","instrument":"GLOBAL-OTC-EURUSD",'
        '"asset_type":"forex","provider":"tiingo"}\n'
        "\n"
        "event: heartbeat\n"
        'data: {"type":"heartbeat","request_id":"req_1","ts":"2026-01-01T00:00:15+08:00"}\n'
        "\n"
    )
    events = []
    for line in wire.split("\n"):
        frame = decoder.feed(line)
        if frame is not None:
            events.append(decode_frame(frame[0], frame[1], masker))
    assert [(event.event, type(event.payload).__name__) for event in events] == [
        ("status", "StatusFrame"),
        ("heartbeat", "HeartbeatFrame"),
    ]


@pytest.mark.parametrize("status", list(typing.get_args(StreamStatus)))
def test_every_documented_status_value_decodes_as_a_status_frame(status: str) -> None:
    data = json.dumps(
        {
            "status": status,
            "instrument": "GLOBAL-OTC-EURUSD",
            "asset_type": "forex",
            "provider": "tiingo",
        }
    )
    event = decode_frame("status", data, SecretMasker())
    assert isinstance(event.payload, StatusFrame) and event.payload.status == status


# ---------------------------------------------------------------------------
# 错误处理
# ---------------------------------------------------------------------------


def test_document_error_example_round_trips_as_an_api_error(examples: Documented) -> None:
    envelope = ErrorEnvelope.model_validate(examples.error)
    assert envelope.error.code == "UNSUPPORTED_CAPABILITY"
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: json_response(request, 422, examples.error)
    with pytest.raises(ApiError) as info:
        call(fake, lambda client: client.bars(documented_bars_request(examples)))
    error = info.value
    assert (error.code, error.http_status, error.request_id) == (
        "UNSUPPORTED_CAPABILITY",
        422,
        "req_...",
    )
    assert error.kind == "api" and error.details == {}
    assert set(error.observation()) == {
        "error_type",
        "error_code",
        "http_status",
        "message",
        "request_id",
        "details",
    }


def test_every_documented_error_code_is_handled_uniformly(doc: str, examples: Documented) -> None:
    _header, *rows = table(section(doc, "错误处理"))
    assert len(rows) >= 15
    for code, status, _meaning in rows:
        fake = FakeTapeHub()
        fake.bars_responder = rejecting(int(status), code, f"{code}（合成消息）")
        with pytest.raises(ApiError) as info:
            call(fake, lambda client: client.bars(documented_bars_request(examples)))
        # 统一处理：HTTP 状态与错误码原样保留并可入证据，不向上抛上游原始异常
        assert (info.value.code, info.value.http_status) == (code, int(status))
        assert info.value.observation()["error_type"] == "api"


def test_non_envelope_error_body_is_a_contract_violation(examples: Documented) -> None:
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: httpx.Response(
        502, text="panic: upstream crashed", request=request
    )
    with pytest.raises(ContractViolation):
        call(fake, lambda client: client.bars(documented_bars_request(examples)))


def test_upstream_exception_text_and_credentials_do_not_pass_through(
    examples: Documented,
) -> None:
    """文档：SDK/上游原始异常和凭据不穿透 API；探针侧同样不得让它们进入证据。"""
    key = "sk-live-1234567890abcdef"
    fake = FakeTapeHub()
    fake.bars_responder = rejecting(
        502,
        "UPSTREAM_ERROR",
        f"Traceback (most recent call last): ... token=abcDEF0123456789 rejected for {key}; "
        "Authorization: Bearer qwertyuiop12345",
    )
    with pytest.raises(ApiError) as info:
        call(fake, lambda client: client.bars(documented_bars_request(examples)), api_key=key)
    text = json.dumps(info.value.observation(), ensure_ascii=False)
    for leaked in ("abcDEF0123456789", key, "qwertyuiop12345"):
        assert leaked not in text, leaked


# ---------------------------------------------------------------------------
# 请求规范：文档给出的 interval 示例与取值规则
# ---------------------------------------------------------------------------


def test_documented_interval_examples_are_accepted(doc: str) -> None:
    _header, *rows = table_with_header(section(doc, "interval"), "interval", "周期")
    assert rows
    for code, _period in rows:
        assert validate_interval(untick(code)) == untick(code)
    # 文档：不支持组合周期、P1Y 或超过月线的声明
    for code in ("P1Y", "P1M2D", "PT1H30M", "P2M", "P3M"):
        with pytest.raises(ValueError):
            validate_interval(code)
    # 文档：PT1M 与 P1M、PT1H 与 PT60M 是不同代码
    assert validate_interval("PT1M") != validate_interval("P1M")
    assert validate_interval("PT1H") != validate_interval("PT60M")


# ---------------------------------------------------------------------------
# 能力目录与认证
# ---------------------------------------------------------------------------


def test_catalog_is_read_from_the_documented_endpoint_without_filters(doc: str) -> None:
    first, second = request_lines(section(doc, "能力目录"))
    assert first.startswith("GET /v1/capabilities")
    assert second == "GET /v1/providers/ths/capabilities"
    fake = FakeTapeHub()
    call(fake, lambda client: client.capabilities())
    (sent,) = fake.requests
    # 不带过滤参数：探针需要完整目录来展开与判定
    assert (sent.method, sent.url.path, dict(sent.url.params)) == ("GET", "/v1/capabilities", {})


def test_provider_view_exposes_the_documented_fields() -> None:
    assert set(ProviderView.model_fields) == {
        "provider",
        "enabled",
        "runtime_status",
        "contract_status",
        "default_variant",
        "capabilities",
    }


def test_sample_catalog_honours_documented_delivery_semantics() -> None:
    """文档：quotes 的 delivery 声明公共交付形式，支持快照流的 Provider 同时包含 rest 与 sse。"""
    catalog = load_snapshot(SAMPLE)
    assert len(catalog.views) == len(catalog.ordered) > 0
    for view in catalog.ordered:
        assert set(view.default_variant) <= ASSET_TYPES, view.provider
        for capability in view.capabilities:
            if capability.data_type == "quotes":
                assert set(capability.delivery) <= {"rest", "sse"}, view.provider
                assert "sse" not in capability.delivery or "rest" in capability.delivery
            else:
                assert capability.delivery == ["rest"], view.provider


def test_api_key_travels_only_in_the_x_api_key_header(examples: Documented) -> None:
    key = "sk-test-1234567890"
    fake = FakeTapeHub()

    async def sweep(client: TapeHubClient) -> None:
        await client.health()
        await client.capabilities()
        await client.bars(documented_bars_request(examples))

    call(fake, sweep, api_key=key)
    assert [request.url.path for request in fake.requests] == [
        "/health",
        "/v1/capabilities",
        "/v1/market/bars",
    ]
    for request in fake.requests:
        assert request.headers["x-api-key"] == key
        assert key not in str(request.url)


def test_requests_without_api_key_carry_no_header() -> None:
    fake = FakeTapeHub()
    call(fake, lambda client: client.capabilities())
    assert "x-api-key" not in fake.requests[0].headers
