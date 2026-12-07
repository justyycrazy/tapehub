"""公共 API 契约测试：探针的严格模型必须与 TapeHub 公共契约（api.md）逐项一致。

两层保障：

- 字面基线：文档里的示例原样抄录为常量，任何检出环境下都执行；
- 漂移检测：直接解析同仓 ``gateway/docs/api.md``（只读，不 import 任何 TapeHub 源码），
  把词表、错误码表、SSE 帧表与示例 JSON 对照框架常量；文档缺失即失败。

全部测试零外网：响应经 ``httpx.MockTransport`` 由内存版 TapeHub 提供。
"""

from __future__ import annotations

import asyncio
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
from tapehub_probes.schema import (
    ADJUSTS,
    ASSET_TYPES,
    BEIJING,
    MARKET_EXCHANGES,
    OPTION_EXCHANGES,
    validate_interval,
)

ROOT = Path(__file__).resolve().parents[2]
DOC = ROOT.parent / "gateway" / "docs" / "api.md"
SAMPLE = ROOT / "tests" / "fixtures" / "catalog_sample.json"

# ---------------------------------------------------------------------------
# 字面基线：文档示例原样抄录
# ---------------------------------------------------------------------------

HEALTH_EXAMPLE = """{
  "status": "ok",
  "service": "tapehub",
  "version": "0.2.0",
  "api_version": "v1",
  "timestamp": "2026-01-01T00:00:00+08:00"
}"""

BARS_EXAMPLE = """{
  "data": {
    "instrument": "CN-SSE-600000",
    "asset_type": "stock",
    "interval": "P1D",
    "bars": [{
      "timestamp": "2026-01-05T00:00:00+08:00",
      "open": 10.0, "high": 10.1, "low": 9.9, "close": 10.05,
      "volume": 1000000.0, "amount": 10050000.0,
      "extensions": null
    }]
  },
  "meta": {
    "request_id": "req_...",
    "provider": "ths",
    "variant": "ths",
    "source_time": null,
    "received_at": "2026-01-01T00:00:00+08:00",
    "offset": 0, "limit": 100, "count": 20, "partial": false
  },
  "warnings": []
}"""

ERROR_EXAMPLE = """{
  "error": {
    "code": "UNSUPPORTED_CAPABILITY",
    "message": "Requested capability is not supported by the provider.",
    "request_id": "req_...",
    "details": {}
  }
}"""

BARS_REQUEST_LINE = (
    "GET /v1/market/bars?provider=ths&asset_type=stock&instrument=CN-SSE-600000"
    "&interval=P1D&start=2026-01-01T00:00:00+08:00&end=2026-01-31T00:00:00+08:00"
    "&offset=0&limit=100"
)
QUOTES_REQUEST_LINE = (
    "GET /v1/market/quotes?provider=futunn&asset_type=stock&instrument=US-NASDAQ-AAPL"
)
STREAM_REQUEST_LINE = (
    "GET /v1/market/quotes/stream?provider=tiingo&asset_type=forex&instrument=GLOBAL-OTC-EURUSD"
)
STREAM_ACCEPT = "Accept: text/event-stream"

ASSET_TYPE_VOCABULARY = [
    "stock",
    "index",
    "etf",
    "contract",
    "continuous",
    "weighted-index",
    "commodity-option",
    "index-option",
    "etf-option",
    "forex",
    "crypto",
]
INTERVAL_EXAMPLES = ["PT1S", "PT1M", "PT1H", "P1D", "P1W", "P1M"]


# ---------------------------------------------------------------------------
# 文档解析（只读）与调用辅助
# ---------------------------------------------------------------------------


@pytest.fixture(scope="module")
def doc() -> str:
    assert DOC.is_file(), f"缺少公共 API 契约文档：{DOC}"
    return DOC.read_text(encoding="utf-8")


def section(text: str, title: str) -> str:
    """``## title`` 到下一个二级标题之间的正文。"""
    match = re.search(rf"^## {re.escape(title)}[ \t]*$(.*?)(?=^## |\Z)", text, re.M | re.S)
    assert match, f"契约文档缺少二级标题：{title}"
    return match[1]


def fenced(text: str, language: str) -> list[str]:
    return re.findall(rf"^```{language}[ \t]*\n(.*?)^```[ \t]*$", text, re.M | re.S)


def request_lines(text: str) -> list[str]:
    return [
        line.strip()
        for block in fenced(text, "http")
        for line in block.splitlines()
        if line.startswith("GET ")
    ]


def table(text: str) -> list[list[str]]:
    """章节里第一张 Markdown 表格的单元格（去掉分隔行，保留表头）。"""
    rows: list[list[str]] = []
    for line in text.splitlines():
        if not line.startswith("|"):
            if rows:
                break
            continue
        cells = [cell.strip() for cell in line.strip("|").split("|")]
        if all(set(cell) <= set("-: ") for cell in cells):
            continue
        rows.append(cells)
    assert rows, "契约文档中的表格不见了"
    return rows


def phrase(text: str, pattern: str) -> str:
    """取文档中某个句子（锚定稳定措辞）；找不到说明文档结构已变，需要人工复核契约。"""
    match = re.search(pattern, text, re.M)
    assert match, f"契约文档中找不到：{pattern}"
    return match[1]


def backticks(text: str, pattern: str = r"`([A-Za-z0-9_-]+)`") -> list[str]:
    return re.findall(pattern, text)


def as_sets(pairs: list[tuple[str, str]]) -> dict[str, set[str]]:
    return {key: set(names.split("/")) for key, names in pairs}


def query_of(line: str) -> dict[str, str]:
    """请求行里的查询参数（单值）；``+`` 是时区偏移的字面量而非空格。"""
    query = urlsplit(line.removeprefix("GET ")).query.replace("+", "%2B")
    return {key: values[0] for key, values in parse_qs(query).items()}


def documented_bars_request() -> BarsRequest:
    """文档示例请求：可选参数取文档给出的缺省（stock 缺省 qfq；variant 与 Provider 同名）。"""
    params = query_of(BARS_REQUEST_LINE)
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


def stream_request() -> QuoteRequest:
    params = query_of(STREAM_REQUEST_LINE)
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


def test_health_example_is_accepted_as_deployment_evidence() -> None:
    parsed = HealthResponse.model_validate(json.loads(HEALTH_EXAMPLE))
    assert (parsed.status, parsed.service, parsed.api_version) == ("ok", "tapehub", "v1")


def test_document_health_example_matches_the_contract_model(doc: str) -> None:
    (block,) = fenced(section(doc, "健康检查"), "json")
    assert HealthResponse.model_validate(json.loads(block)).service == "tapehub"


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


def test_bars_example_is_accepted_by_the_strict_response_model() -> None:
    example = json.loads(BARS_EXAMPLE)
    parsed = BarsResponse.model_validate(example)
    assert [bar.close for bar in parsed.data.bars] == [10.05]
    # 字段集与文档示例逐项一致：不多不少
    assert set(example) == set(BarsResponse.model_fields)
    assert set(example["data"]) == set(BarsData.model_fields)
    assert set(example["meta"]) == set(BarsMeta.model_fields)
    assert set(example["data"]["bars"][0]) == set(Bar.model_fields)


def test_document_bars_example_matches_the_contract_model(doc: str) -> None:
    (block,) = fenced(section(doc, "历史 K 线"), "json")
    BarsResponse.model_validate(json.loads(block))


def test_bars_contract_has_no_total_field() -> None:
    """文档：结果按 timestamp 升序后切片，「不返回 total」——出现即契约违背。"""
    payload = json.loads(BARS_EXAMPLE)
    payload["meta"]["total"] = 1000
    with pytest.raises(ValidationError):
        BarsResponse.model_validate(payload)


def test_abbreviated_document_example_is_caught_by_count_check() -> None:
    """文档示例只展示 1 根 bar 却写 ``count: 20``：结构合法，但归属校验必须指出计数不符。"""
    parsed = BarsResponse.model_validate(json.loads(BARS_EXAMPLE))
    violations = bars_violations(parsed, documented_bars_request())
    assert len(violations) == 1 and "meta.count" in violations[0]


def test_non_finite_numbers_are_rejected_not_coerced() -> None:
    """文档：缺失、NaN、Inf 统一为 JSON null，不用 0 冒充——出现 NaN 即契约违背。"""
    assert '"close": 10.05' in BARS_EXAMPLE
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: httpx.Response(
        200,
        text=BARS_EXAMPLE.replace('"close": 10.05', '"close": NaN'),
        headers={"content-type": "application/json"},
        request=request,
    )
    with pytest.raises(ContractViolation):
        call(fake, lambda client: client.bars(documented_bars_request()))


def test_documented_bars_request_maps_onto_an_explicit_probe_request() -> None:
    params = query_of(BARS_REQUEST_LINE)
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
    request = documented_bars_request()
    # 文档里 adjust / variant 可选且有缺省值；探针恒显式携带，永不依赖服务端缺省
    assert set(request.params()) == set(params) | {"adjust", "variant"}
    assert request.params()["adjust"] == "qfq" and request.params()["variant"] == "ths"


def test_documented_bars_request_round_trips_through_the_public_api() -> None:
    fake = FakeTapeHub()
    request = documented_bars_request()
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
def test_bars_request_enforces_documented_parameter_rules(change: dict[str, Any]) -> None:
    with pytest.raises(ValueError):
        dataclasses.replace(documented_bars_request(), **change)


# ---------------------------------------------------------------------------
# 实时快照
# ---------------------------------------------------------------------------


def test_quote_request_carries_only_the_documented_parameters() -> None:
    assert set(query_of(QUOTES_REQUEST_LINE)) == {"provider", "asset_type", "instrument"}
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


def test_stream_request_matches_documented_path_and_accept_header() -> None:
    parts = urlsplit(STREAM_REQUEST_LINE.removeprefix("GET "))
    request = stream_request()
    fake = FakeTapeHub()

    async def collect(client: TapeHubClient) -> list[str]:
        async with client.quote_stream(request, connect_timeout=1.0) as stream:
            return [event.event async for event in stream.events()]

    assert call(fake, collect) == ["status", "quote"]
    (sent,) = fake.requests
    assert (sent.method, sent.url.path) == ("GET", parts.path)
    assert dict(sent.url.params) == request.params()
    assert set(request.params()) == set(query_of(STREAM_REQUEST_LINE)) | {"variant"}
    assert sent.headers["accept"] == "text/event-stream"


def test_stream_request_in_document_carries_accept_header(doc: str) -> None:
    (block,) = fenced(section(doc, "实时快照流（SSE）"), "http")
    lines = [line.strip() for line in block.splitlines() if line.strip()]
    assert lines == [STREAM_REQUEST_LINE, STREAM_ACCEPT]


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
    # 文档列出的 status 取值与框架接受的集合完全一致
    assert backticks(rows[0][2], r"`([a-z_]+)`") == list(typing.get_args(StreamStatus))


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


def test_error_envelope_example_round_trips_as_an_api_error() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: json_response(request, 422, json.loads(ERROR_EXAMPLE))
    with pytest.raises(ApiError) as info:
        call(fake, lambda client: client.bars(documented_bars_request()))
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


def test_document_error_example_matches_the_contract_model(doc: str) -> None:
    (block,) = fenced(section(doc, "错误处理"), "json")
    envelope = ErrorEnvelope.model_validate(json.loads(block))
    assert envelope.error.code == "UNSUPPORTED_CAPABILITY"


def test_every_documented_error_code_is_handled_uniformly(doc: str) -> None:
    _header, *rows = table(section(doc, "错误处理"))
    assert len(rows) >= 15
    for code, status, _meaning in rows:
        fake = FakeTapeHub()
        fake.bars_responder = rejecting(int(status), code, f"{code}（合成消息）")
        with pytest.raises(ApiError) as info:
            call(fake, lambda client: client.bars(documented_bars_request()))
        # 统一处理：HTTP 状态与错误码原样保留并可入证据，不向上抛上游原始异常
        assert (info.value.code, info.value.http_status) == (code, int(status))
        assert info.value.observation()["error_type"] == "api"


def test_non_envelope_error_body_is_a_contract_violation() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: httpx.Response(
        502, text="panic: upstream crashed", request=request
    )
    with pytest.raises(ContractViolation):
        call(fake, lambda client: client.bars(documented_bars_request()))


def test_upstream_exception_text_and_credentials_do_not_pass_through() -> None:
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
        call(fake, lambda client: client.bars(documented_bars_request()), api_key=key)
    text = json.dumps(info.value.observation(), ensure_ascii=False)
    for leaked in ("abcDEF0123456789", key, "qwertyuiop12345"):
        assert leaked not in text, leaked


# ---------------------------------------------------------------------------
# 请求规范：词表与取值
# ---------------------------------------------------------------------------


def test_asset_type_vocabulary_baseline() -> None:
    assert set(ASSET_TYPES) == set(ASSET_TYPE_VOCABULARY)
    assert len(ASSET_TYPE_VOCABULARY) == len(ASSET_TYPES)


def test_asset_type_vocabulary_matches_contract_doc(doc: str) -> None:
    found = backticks(phrase(doc, r"^(必填，不根据代码推断。合法值：.+)$"))
    assert set(found) == set(ASSET_TYPES) and len(found) == len(ASSET_TYPES)


def test_market_exchange_vocabulary_matches_contract_doc(doc: str) -> None:
    listed = phrase(doc, r"^(公共接口可用的 market/exchange 以 `standard_instruments` 为准：.+?)。")
    found = as_sets(re.findall(r"([A-Z]+)（([A-Z/]+)）", listed))
    assert found == {market: set(names) for market, names in MARKET_EXCHANGES.items()}


def test_option_exchange_rules_match_contract_doc(doc: str) -> None:
    found = as_sets(re.findall(r"`([a-z-]+)` 仅 ([A-Z/]+)", doc))
    assert found == {asset: set(names) for asset, names in OPTION_EXCHANGES.items()}


def test_adjust_values_match_contract_doc(doc: str) -> None:
    listed = phrase(doc, r"^合法值为 (.+?)。")
    assert backticks(listed) == list(ADJUSTS)


def test_interval_examples_accepted_and_unsupported_forms_rejected(doc: str) -> None:
    listed = phrase(doc, r"^使用单分量 ISO 8601 Duration，如(.+?)。")
    assert backticks(listed) == INTERVAL_EXAMPLES
    for code in INTERVAL_EXAMPLES:
        assert validate_interval(code) == code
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


def test_api_key_travels_only_in_the_x_api_key_header() -> None:
    key = "sk-test-1234567890"
    fake = FakeTapeHub()

    async def sweep(client: TapeHubClient) -> None:
        await client.health()
        await client.capabilities()
        await client.bars(documented_bars_request())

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
