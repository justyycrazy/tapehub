"""由 Go sibling 契约调用的离线 DTO/mapper 驱动器。"""

import json
import sys
from datetime import datetime
from pathlib import Path
from types import SimpleNamespace

from fastapi.testclient import TestClient

from tapehub_adapter_akshare.request_mapper import build_request as build_akshare_request
from tapehub_adapter_akshare.response_mapper import to_standard_bars as akshare_bars
from tapehub_adapter_baostock.request_mapper import build_request as build_baostock_request
from tapehub_adapter_baostock.response_mapper import to_standard_bars as baostock_bars
from tapehub_adapter_common.app import _error_body, create_app
from tapehub_adapter_common.base import BaseAdapter
from tapehub_adapter_common.errors import (
    ConcurrencyLimitError,
    InvalidRequestError,
    ProviderDisabledError,
    ProviderNotImplementedError,
    QuoteNotReadyError,
    UnsupportedCapabilityError,
    UpstreamError,
    UpstreamRateLimitedError,
    UpstreamTimeoutError,
)
from tapehub_adapter_common.models import (
    ADAPTER_PROTOCOL_VERSION,
    BarQuery,
    BarsResult,
    HeartbeatFrame,
    Quote,
    QuoteFrame,
    QuoteQuery,
    QuoteResult,
    StatusFrame,
)
from tapehub_adapter_common.registration import RegistrationResponse
from tapehub_adapter_common.stream import encode_frame
from tapehub_adapter_tqsdk.request_mapper import build_request as build_tqsdk_request
from tapehub_adapter_tqsdk.request_mapper import quote_symbol
from tapehub_adapter_tqsdk.response_mapper import to_standard_bars as tqsdk_bars
from tapehub_adapter_tqsdk.response_mapper import to_standard_quote

GOLDEN = json.loads(
    (
        Path(__file__).resolve().parents[3]
        / "gateway"
        / "contracts"
        / "adapter_v1"
        / "golden"
        / "protocol.json"
    ).read_text(encoding="utf-8")
)
ERROR_TYPES = {
    "INVALID_REQUEST": InvalidRequestError,
    "UNSUPPORTED_CAPABILITY": UnsupportedCapabilityError,
    "PROVIDER_DISABLED": ProviderDisabledError,
    "PROVIDER_NOT_IMPLEMENTED": ProviderNotImplementedError,
    "QUOTE_NOT_READY": QuoteNotReadyError,
    "UPSTREAM_RATE_LIMITED": UpstreamRateLimitedError,
    "CONCURRENCY_LIMIT": ConcurrencyLimitError,
    "UPSTREAM_TIMEOUT": UpstreamTimeoutError,
    "UPSTREAM_ERROR": UpstreamError,
}

AKSHARE_ROW = {
    "日期": "2026-01-05",
    "开盘": "10",
    "最高": "11",
    "最低": "9",
    "收盘": "10.5",
    "成交量": "100",
    "成交额": "1000",
    "振幅": "1",
    "涨跌幅": "2",
    "涨跌额": "0.5",
    "换手率": "3",
    "date": "2026-01-05",
    "open": "10",
    "high": "11",
    "low": "9",
    "close": "10.5",
    "volume": "100",
    "amount": "1000",
    "outstanding_share": "1000",
    "turnover": "3",
    "hold": "10",
    "settle": "10",
}
BAOSTOCK_ROW = {
    "date": "2026-01-05",
    "time": "20260105093500123",
    "open": "10",
    "high": "11",
    "low": "9",
    "close": "10.5",
    "volume": "100",
    "amount": "1000",
    "preclose": "9.5",
    "turn": "1",
    "pctChg": "2",
    "tradestatus": "1",
    "isST": "0",
    "peTTM": "5",
    "pbMRQ": "1",
    "psTTM": "1",
    "pcfNcfTTM": "1",
}
TQSDK_ROW = {
    "datetime": 1767542400000000000,
    "open": 10,
    "high": 11,
    "low": 9,
    "close": 10.5,
    "volume": 100,
    "open_oi": 10,
    "close_oi": 11,
}
TQSDK_QUOTE = {
    "datetime": "2026-01-05T09:30:00",
    "last_price": 10.5,
    "volume": 100,
    "amount": 1000,
    "bid_price1": 10.4,
    "bid_volume1": 2,
    "ask_price1": 10.6,
    "ask_volume1": 3,
    "open_interest": 10,
}


def operation_case(case: dict) -> dict:
    try:
        provider = case["provider"]
        query = case["query"]
        if provider == "akshare":
            parsed = BarQuery(**query)
            request = build_akshare_request(parsed.operation, parsed)
            bars = akshare_bars(parsed.operation, [AKSHARE_ROW])
        elif provider == "baostock":
            parsed = BarQuery(**query)
            request = build_baostock_request(parsed.operation, parsed)
            bars = baostock_bars(parsed.asset_type, parsed.interval, [BAOSTOCK_ROW])
        elif provider == "tqsdk" and query["operation"] == "get_kline_serial":
            parsed = BarQuery(**query)
            request = build_tqsdk_request(parsed)
            bars = tqsdk_bars([TQSDK_ROW])
        elif provider == "tqsdk" and query["operation"] == "get_quote":
            parsed = QuoteQuery(**query)
            request = {"symbol": quote_symbol(parsed)}
            quote = to_standard_quote(TQSDK_QUOTE)
            return {"id": case["id"], "ok": bool(request) and quote.timestamp.tzinfo is not None}
        else:
            return {"id": case["id"], "ok": False, "error": "unknown provider/operation"}
        return {"id": case["id"], "ok": bool(request) and len(bars) == 1}
    except Exception as exc:
        return {"id": case["id"], "ok": False, "error": type(exc).__name__}


def frame_data(frame) -> dict:
    lines = encode_frame(frame).decode().splitlines()
    return {
        "event": lines[0].removeprefix("event: "),
        "data": json.loads(lines[1].removeprefix("data: ")),
    }


def protocol_result(payload: dict) -> dict:
    go_registration = RegistrationResponse.model_validate(payload["go_registration"])
    with TestClient(create_app("tapehub-akshare-adapter", BaseAdapter("akshare"))) as client:
        health = client.get("/health").json()
    errors = []
    for item in GOLDEN["errors"]:
        error = ERROR_TYPES[item["code"]](
            "synthetic contract error",
            details={"provider": "akshare", "symbol": "CN-SSE-600000", "raw": "hidden"},
        )
        request = SimpleNamespace(state=SimpleNamespace(request_id="req_contract"))
        errors.append(
            {
                "status": error.status,
                "body": _error_body(request, error.code, error.message, error.details),
            }
        )
    quote = Quote.model_validate(GOLDEN["quote"]["quote"])
    frames = []
    for item in GOLDEN["frames"]:
        if item["event"] == "heartbeat":
            frames.append(frame_data(HeartbeatFrame.model_validate(item["data"])))
        else:
            frames.append(frame_data(StatusFrame.model_validate(item["data"])))
        if item["data"].get("status") == "subscribed":
            frames.append(frame_data(QuoteFrame(quote=quote)))
    return {
        "protocol_version": ADAPTER_PROTOCOL_VERSION,
        "health": health,
        "registration_request": GOLDEN["registration"],
        "registration": RegistrationResponse.model_validate(
            GOLDEN["registration_response"]
        ).model_dump(mode="json"),
        "go_registration_accepted": go_registration.registration_id == "reg_go_contract",
        "bars": BarsResult.model_validate(GOLDEN["bars"]).model_dump(mode="json"),
        "quote": QuoteResult(quote=quote).model_dump(mode="json"),
        "errors": errors,
        "frames": frames,
    }


def main() -> None:
    mode = sys.argv[1]
    payload = json.load(sys.stdin)
    if mode == "operations":
        result = [operation_case(case) for case in payload]
    elif mode == "protocol":
        result = protocol_result(payload)
    elif mode == "window":
        result = []
        for case in payload:
            query = BarQuery.model_validate(case["query"])
            moment = datetime.fromisoformat(case["timestamp"])
            result.append({"id": case["id"], "accepted": query.contains_bar(moment)})
    else:
        raise ValueError(f"unknown mode {mode}")
    print(json.dumps(result, ensure_ascii=False, allow_nan=False))


if __name__ == "__main__":
    main()
