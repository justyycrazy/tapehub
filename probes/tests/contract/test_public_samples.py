"""公共 API 响应样本：probes 的严格模型必须接受网关的真实输出，
假 TapeHub 手搭的响应形状必须与之一致。
"""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest

from support import (
    HEALTH,
    HEARTBEAT,
    at,
    bar,
    bars_payload,
    error_payload,
    quote_frame_payload,
    quote_payload,
    quote_response_payload,
    status_frame_payload,
)
from tapehub_probes.catalog import CatalogResponse, HealthResponse
from tapehub_probes.executor import (
    BarsRequest,
    BarsResponse,
    ErrorEnvelope,
    QuoteResponse,
    SseDecoder,
    bars_violations,
    decode_frame,
)
from tapehub_probes.redact import SecretMasker

ROOT = Path(__file__).resolve().parents[2]
SAMPLES = ROOT.parent / "gateway" / "contracts" / "public_v1" / "golden"

# 样本由 gateway 的端到端测试按 api.md 的请求行产出，这里是与之对应的请求参数。
BARS_PARAMS: dict[str, str] = {
    "provider": "ths",
    "variant": "ths",
    "asset_type": "stock",
    "instrument": "CN-SSE-600000",
    "interval": "P1D",
    "offset": "0",
    "limit": "100",
}
QUOTE_PARAMS: dict[str, str] = {
    "provider": "futunn",
    "variant": "futunn",
    "asset_type": "stock",
    "instrument": "US-NASDAQ-AAPL",
}
STREAM_PARAMS: dict[str, str] = {
    "provider": "tiingo",
    "variant": "tiingo",
    "asset_type": "forex",
    "instrument": "GLOBAL-OTC-EURUSD",
}


def sample(name: str) -> Any:
    path = SAMPLES / f"{name}.json"
    assert path.is_file(), f"缺少公共 API 响应样本：{path}"
    return json.loads(path.read_text(encoding="utf-8"))


def json_type(value: Any) -> str:
    if isinstance(value, bool):
        return "bool"
    if isinstance(value, (int, float)):
        return "number"
    return type(value).__name__


def shape_diffs(expected: Any, actual: Any, path: str = "") -> list[str]:
    """比较两份 JSON 的形状并返回差异路径：对象的键集合必须一致，标量的 JSON 类型必须一致。

    任一侧为 null 只说明该处此刻没有值，不构成类型信息，不做要求；数组比较首元素。
    """
    if expected is None or actual is None:
        return []
    if isinstance(expected, dict) and isinstance(actual, dict):
        diffs = []
        for key in sorted(expected.keys() | actual.keys()):
            if key not in expected or key not in actual:
                diffs.append(f"{path}.{key} 只在一侧出现")
            else:
                diffs += shape_diffs(expected[key], actual[key], f"{path}.{key}")
        return diffs
    if isinstance(expected, list) and isinstance(actual, list):
        return shape_diffs(expected[0], actual[0], f"{path}[0]") if expected and actual else []
    return (
        []
        if json_type(expected) == json_type(actual)
        else [f"{path}：{json_type(expected)} 对 {json_type(actual)}"]
    )


def real_frames() -> list[tuple[str, str, str]]:
    """样本里的每一帧：(id, event, data 的 JSON 文本)。"""
    return [
        (f"{name}-{index}-{frame['event']}", frame["event"], json.dumps(frame["data"]))
        for name in ("stream", "stream_closed")
        for index, frame in enumerate(sample(name))
    ]


def test_strict_models_accept_real_responses() -> None:
    HealthResponse.model_validate(sample("health"))
    CatalogResponse.model_validate(sample("capabilities"))
    QuoteResponse.model_validate(sample("quote"))
    ErrorEnvelope.model_validate(sample("error"))
    parsed = BarsResponse.model_validate(sample("bars"))
    request = BarsRequest(
        provider="ths",
        asset_type="stock",
        instrument="CN-SSE-600000",
        interval="P1D",
        start=at("2026-01-01T00:00:00+08:00"),
        end=at("2026-01-31T00:00:00+08:00"),
        adjust="qfq",
        variant="ths",
        limit=100,
        offset=0,
    )
    assert bars_violations(parsed, request) == []


@pytest.mark.parametrize(
    ("event", "data"),
    [(event, data) for _id, event, data in real_frames()],
    ids=[item[0] for item in real_frames()],
)
def test_real_frames_decode_without_contract_violation(event: str, data: str) -> None:
    decoder = SseDecoder()
    decoded = []
    for line in f"event: {event}\ndata: {data}\n\n".split("\n"):
        frame = decoder.feed(line)
        if frame is not None:
            decoded.append(decode_frame(frame[0], frame[1], SecretMasker()))
    assert len(decoded) == 1 and decoded[0].event == event


def test_fake_hub_shapes_match_real_responses() -> None:
    bars = bars_payload(params=BARS_PARAMS, bars=[bar(at("2026-01-01T00:00:00+08:00"))])
    quote = quote_response_payload(QUOTE_PARAMS, quote_payload())
    error = error_payload("UPSTREAM_ERROR", "failed.", details={"provider": "ths"})
    assert shape_diffs(bars, sample("bars"), "bars") == []
    assert shape_diffs(quote, sample("quote"), "quote") == []
    assert shape_diffs(error, sample("error"), "error") == []
    assert shape_diffs(HEALTH, sample("health"), "health") == []


def test_fake_hub_frame_shapes_match_real_frames() -> None:
    status, quote, heartbeat = (frame["data"] for frame in sample("stream"))
    closed = sample("stream_closed")[0]["data"]
    assert shape_diffs(status_frame_payload(STREAM_PARAMS), status, "status") == []
    assert shape_diffs(quote_frame_payload(STREAM_PARAMS), quote, "quote") == []
    assert shape_diffs(HEARTBEAT, heartbeat, "heartbeat") == []
    # 终态比首帧多一个 reason，其余字段相同
    assert set(closed) == set(status_frame_payload(STREAM_PARAMS)) | {"reason"}
    assert shape_diffs({key: closed[key] for key in status}, status, "stream_closed") == []
