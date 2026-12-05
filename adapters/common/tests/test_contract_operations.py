"""operation 样本：gateway manifest 的每个 operation 组合都能被请求 mapper 接受。"""

import copy

import pytest
from contract_fixtures import load

from tapehub_adapter_akshare.request_mapper import build_request as build_akshare_request
from tapehub_adapter_akshare.response_mapper import to_standard_bars as akshare_bars
from tapehub_adapter_baostock.request_mapper import build_request as build_baostock_request
from tapehub_adapter_baostock.response_mapper import to_standard_bars as baostock_bars
from tapehub_adapter_common.models import BarQuery, QuoteQuery
from tapehub_adapter_tqsdk.request_mapper import build_request as build_tqsdk_request
from tapehub_adapter_tqsdk.request_mapper import quote_symbol
from tapehub_adapter_tqsdk.response_mapper import to_standard_bars as tqsdk_bars
from tapehub_adapter_tqsdk.response_mapper import to_standard_quote

CASES = load("operations")["cases"]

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


def operation_case(case: dict) -> bool:
    """请求 mapper 能为该样本构造上游请求，且 response mapper 能还原一行样本。"""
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
        return bool(request) and quote.timestamp.tzinfo is not None
    else:
        return False
    return bool(request) and len(bars) == 1


def accepts(case: dict) -> bool:
    """未知 operation 以异常形式被拒绝，统一折算为 False。"""
    try:
        return operation_case(case)
    except Exception:
        return False


@pytest.mark.parametrize("case", CASES, ids=lambda case: case["id"])
def test_operation_is_accepted(case: dict) -> None:
    assert accepts(case), case["id"]


def test_unknown_operation_is_rejected() -> None:
    case = copy.deepcopy(CASES[0])
    case["query"]["operation"] = "definitely_not_an_operation"
    assert not accepts(case)
