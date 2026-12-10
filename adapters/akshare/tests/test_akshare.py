import asyncio
import inspect
import sys
from typing import Any

import pytest
import requests
from akshare.exceptions import (
    APIError,
    DataParsingError,
    InvalidParameterError,
    NetworkError,
)
from akshare.utils.http import Push2RateLimitError
from fastapi.testclient import TestClient
from stub_akshare import SIGNATURES, StubAkshare

from tapehub_adapter_akshare import environment
from tapehub_adapter_akshare.adapter import AkshareAdapter
from tapehub_adapter_akshare.circuit import EastmoneyCircuit
from tapehub_adapter_akshare.request_mapper import build_request
from tapehub_adapter_akshare.response_mapper import OPERATIONS
from tapehub_adapter_common.app import create_app
from tapehub_adapter_common.errors import (
    InvalidRequestError,
    ProviderNotImplementedError,
    UnsupportedCapabilityError,
    UpstreamError,
    UpstreamRateLimitedError,
)
from tapehub_adapter_common.models import BarQuery


def query(**overrides: Any) -> BarQuery:
    values: dict[str, Any] = {
        "operation": "stock_zh_a_hist_em",
        "asset_type": "stock",
        "instrument": "CN-SSE-600000",
        "interval": "P1D",
        "start": "2026-01-01T00:00:00+08:00",
        "end": "2026-01-10T00:00:00+08:00",
        "adjust": "qfq",
        "variant": "eastmoney",
    }
    values.update(overrides)
    return BarQuery(**values)


def install(monkeypatch: pytest.MonkeyPatch, stub: StubAkshare) -> None:
    monkeypatch.setitem(sys.modules, "akshare", stub)


def em_rows(days: list[str]) -> list[dict[str, Any]]:
    return [
        {
            "日期": day,
            "开盘": 10.0,
            "最高": 10.3,
            "最低": 9.9,
            "收盘": 10.2,
            "成交量": 12345.0,
            "成交额": 12345678.0,
            "涨跌幅": 2.0,
            "换手率": 1.5,
            "未白名单字段": 99,
        }
        for day in days
    ]


def test_unspecified_options_fall_back_to_declared_defaults() -> None:
    service = AkshareAdapter()
    circuit = EastmoneyCircuit()

    assert service._thread_limiter.total_tokens == environment.MAX_INFLIGHT.default
    assert circuit._failure_threshold == environment.EASTMONEY_FAILURE_THRESHOLD.default
    assert circuit._cooldown_seconds == environment.EASTMONEY_COOLDOWN_SECONDS.default
    assert circuit._repeat_cooldown_seconds == environment.EASTMONEY_REPEAT_COOLDOWN_SECONDS.default
    assert (
        circuit._half_open_timeout_seconds
        == environment.EASTMONEY_HALF_OPEN_TIMEOUT_SECONDS.default
    )


def test_em_stock_mapping(monkeypatch: pytest.MonkeyPatch, stub: StubAkshare) -> None:
    install(monkeypatch, stub)
    stub.set_rows("stock_zh_a_hist_em", em_rows(["2026-01-01", "2026-01-02"]))
    result = asyncio.run(AkshareAdapter().fetch_bars(query()))
    operation, kwargs = stub.calls[0]
    assert operation == "stock_zh_a_hist_em"
    assert kwargs == {
        "symbol": "600000",
        "period": "daily",
        "start_date": "20260101",
        "end_date": "20260110",
        "adjust": "qfq",
    }
    assert result.bars[0].volume == 1234500.0
    assert result.bars[0].extensions == {"pct_change": 2.0, "turnover_rate": 1.5}
    assert result.partial is False


@pytest.mark.parametrize(
    ("variant", "operation", "symbol"),
    [
        ("sina", "stock_zh_a_hist_sina", "sh600000"),
        ("tencent", "stock_zh_a_hist_tx", "sh600000"),
    ],
)
def test_stock_variants(
    monkeypatch: pytest.MonkeyPatch,
    stub: StubAkshare,
    variant: str,
    operation: str,
    symbol: str,
) -> None:
    install(monkeypatch, stub)
    rows = [{"date": "2026-01-02", "open": 1, "high": 2, "low": 1, "close": 2, "volume": 10}]
    stub.set_rows(operation, rows)
    result = asyncio.run(AkshareAdapter().fetch_bars(query(operation=operation, variant=variant)))
    assert stub.calls[0][1]["symbol"] == symbol
    assert result.bars[0].volume == 10


def test_sina_bse_and_tencent_bse_boundary(
    monkeypatch: pytest.MonkeyPatch, stub: StubAkshare
) -> None:
    install(monkeypatch, stub)
    stub.set_rows("stock_zh_a_hist_sina", [])
    asyncio.run(
        AkshareAdapter().fetch_bars(
            query(operation="stock_zh_a_hist_sina", variant="sina", instrument="CN-BSE-920000")
        )
    )
    assert stub.calls[0][1]["symbol"] == "bj920000"
    with pytest.raises(UnsupportedCapabilityError):
        asyncio.run(
            AkshareAdapter().fetch_bars(
                query(operation="stock_zh_a_hist_tx", variant="tencent", instrument="CN-BSE-920000")
            )
        )


def test_etf_weekly_mapping(monkeypatch: pytest.MonkeyPatch, stub: StubAkshare) -> None:
    install(monkeypatch, stub)
    stub.set_rows("fund_etf_hist_em", em_rows(["2026-01-09"]))
    asyncio.run(
        AkshareAdapter().fetch_bars(
            query(
                operation="fund_etf_hist_em",
                asset_type="etf",
                instrument="CN-SZSE-159915",
                interval="P1W",
                adjust="none",
            )
        )
    )
    assert stub.calls[0][1] == {
        "symbol": "159915",
        "period": "weekly",
        "start_date": "20260101",
        "end_date": "20260110",
        "adjust": "",
    }


def test_index_variants(monkeypatch: pytest.MonkeyPatch, stub: StubAkshare) -> None:
    install(monkeypatch, stub)
    stub.set_rows("index_zh_hist_em", em_rows(["2026-01-02"]))
    eastmoney = asyncio.run(
        AkshareAdapter().fetch_bars(
            query(
                operation="index_zh_hist_em",
                asset_type="index",
                instrument="CN-SSE-000001",
                adjust="none",
            )
        )
    )
    assert eastmoney.bars[0].volume == 1234500
    stub.set_rows("index_zh_daily_sina", [{"date": "2026-01-02", "volume": 1234}])
    sina = asyncio.run(
        AkshareAdapter().fetch_bars(
            query(
                operation="index_zh_daily_sina",
                asset_type="index",
                instrument="CN-SSE-000001",
                adjust="none",
                variant="sina",
            )
        )
    )
    assert stub.calls[1][1] == {"symbol": "sh000001"}
    assert sina.bars[0].volume == 1234
    # 腾讯指数返回 volume/turnover/amount 三列，volume 已换算为股；
    # 必须取 volume 列，不能把成交额当成成交量
    stub.set_rows(
        "index_zh_daily_tx",
        [{"date": "2026-01-02", "volume": 5000000, "turnover": 0.8, "amount": 987654321.0}],
    )
    tx = asyncio.run(
        AkshareAdapter().fetch_bars(
            query(
                operation="index_zh_daily_tx",
                asset_type="index",
                instrument="CN-SSE-000001",
                adjust="none",
                variant="tencent",
            )
        )
    )
    assert stub.calls[2][1] == {
        "symbol": "sh000001",
        "start_date": "20260101",
        "end_date": "20260110",
    }
    assert tx.bars[0].volume == 5000000
    assert tx.bars[0].amount is None
    assert tx.bars[0].extensions is None


def test_hk_and_us_mappings(monkeypatch: pytest.MonkeyPatch, stub: StubAkshare) -> None:
    install(monkeypatch, stub)
    for operation in ("stock_hk_hist_em", "stock_us_hist_em"):
        stub.set_rows(operation, em_rows(["2026-01-02", "2026-07-01"]))
    hk = asyncio.run(
        AkshareAdapter().fetch_bars(
            query(operation="stock_hk_hist_em", instrument="HK-HKEX-700", adjust="none")
        )
    )
    assert stub.calls[0][1]["symbol"] == "00700"
    assert hk.bars[0].timestamp.hour == 0
    us = asyncio.run(
        AkshareAdapter().fetch_bars(
            query(
                operation="stock_us_hist_em",
                instrument="US-NASDAQ-AAPL",
                adjust="none",
                end="2026-07-10T00:00:00+08:00",
            )
        )
    )
    assert stub.calls[1][1]["symbol"] == "105.AAPL"
    assert [bar.timestamp.hour for bar in us.bars] == [13, 12]


def test_futures_continuous_and_window_filter(
    monkeypatch: pytest.MonkeyPatch, stub: StubAkshare
) -> None:
    install(monkeypatch, stub)
    stub.set_rows(
        "futures_zh_daily_sina",
        [
            {"date": "2025-12-31", "close": 1},
            {"date": "2026-01-02", "close": 4005, "hold": 100000, "settle": 4004},
            {"date": "2026-02-01", "close": 2},
        ],
    )
    result = asyncio.run(
        AkshareAdapter().fetch_bars(
            query(
                operation="futures_zh_daily_sina",
                asset_type="continuous",
                instrument="CN-SHFE-RB",
                adjust="none",
                variant="sina",
            )
        )
    )
    assert stub.calls[0][1] == {"symbol": "RB0"}
    assert len(result.bars) == 1
    assert result.bars[0].extensions == {"hold": 100000.0, "settle": 4004.0}


def sample_queries() -> dict[str, BarQuery]:
    """覆盖全部 10 个 operation 的最小合法查询。"""
    return {
        "stock_zh_a_hist_em": query(),
        "stock_zh_a_hist_sina": query(
            operation="stock_zh_a_hist_sina", variant="sina", adjust="none"
        ),
        "stock_zh_a_hist_tx": query(
            operation="stock_zh_a_hist_tx", variant="tencent", adjust="none"
        ),
        "fund_etf_hist_em": query(
            operation="fund_etf_hist_em",
            asset_type="etf",
            instrument="CN-SZSE-159915",
            interval="P1W",
            adjust="none",
        ),
        "stock_hk_hist_em": query(
            operation="stock_hk_hist_em", instrument="HK-HKEX-700", adjust="none"
        ),
        "stock_us_hist_em": query(
            operation="stock_us_hist_em", instrument="US-NASDAQ-AAPL", adjust="none"
        ),
        "index_zh_hist_em": query(
            operation="index_zh_hist_em",
            asset_type="index",
            instrument="CN-SSE-000001",
            adjust="none",
        ),
        "index_zh_daily_sina": query(
            operation="index_zh_daily_sina",
            asset_type="index",
            instrument="CN-SSE-000001",
            adjust="none",
            variant="sina",
        ),
        "index_zh_daily_tx": query(
            operation="index_zh_daily_tx",
            asset_type="index",
            instrument="CN-SSE-000001",
            adjust="none",
            variant="tencent",
        ),
        "futures_zh_daily_sina": query(
            operation="futures_zh_daily_sina",
            asset_type="continuous",
            instrument="CN-SHFE-RB",
            adjust="none",
            variant="sina",
        ),
    }


def test_build_request_kwargs_bind_to_stub_signatures() -> None:
    """每个 operation 的请求参数都能绑定到桩上同名函数的声明签名。

    桩签名把 SDK 参数声明为必填，因此既校验参数名一致，也校验 mapper 显式传全。
    """
    stub = StubAkshare()
    for operation, bar_query in sample_queries().items():
        kwargs = build_request(operation, bar_query)
        signature = inspect.signature(getattr(stub, operation))
        signature.bind(**kwargs)


def test_real_sdk_operation_surface() -> None:
    """真实 akshare 1.20.70：10 个 operation 同名函数顶层存在且参数可绑定。

    CI 安装真实依赖时必须执行；本地未安装 akshare 时跳过，不能当成通过。
    """
    ak = pytest.importorskip("akshare")
    for operation, bar_query in sample_queries().items():
        func = getattr(ak, operation, None)
        assert func is not None, f"akshare lacks top-level function {operation!r}"
        kwargs = build_request(operation, bar_query)
        inspect.signature(func).bind(**kwargs)


def test_stub_rejects_unknown_operations() -> None:
    stub = StubAkshare()
    for name in ("stock_zh_a_hist", "stock_zh_a_daily", "stock_zh_index_daily", "exceptions__nope"):
        with pytest.raises(AttributeError):
            getattr(stub, name)
    assert set(SIGNATURES) == set(OPERATIONS)


def http_error(status: int) -> requests.exceptions.HTTPError:
    response = requests.Response()
    response.status_code = status
    return requests.exceptions.HTTPError(response=response)


def test_push2_rate_limit_type_opens_circuit_immediately(
    monkeypatch: pytest.MonkeyPatch, stub: StubAkshare
) -> None:
    install(monkeypatch, stub)
    stub.set_errors("stock_zh_a_hist_em", [Push2RateLimitError("limited")])
    adapter = AkshareAdapter()
    with pytest.raises(UpstreamRateLimitedError) as limited:
        asyncio.run(adapter.fetch_bars(query()))
    assert limited.value.details["retry_after"] > 0
    with pytest.raises(UpstreamRateLimitedError):
        asyncio.run(adapter.fetch_bars(query()))
    assert len(stub.calls) == 1


def test_eastmoney_rate_limit_circuit_and_half_open_recovery(
    monkeypatch: pytest.MonkeyPatch, stub: StubAkshare
) -> None:
    install(monkeypatch, stub)
    stub.set_errors("stock_zh_a_hist_em", [http_error(429)])
    now = [0.0]
    adapter = AkshareAdapter(clock=lambda: now[0])
    with pytest.raises(UpstreamRateLimitedError) as limited:
        asyncio.run(adapter.fetch_bars(query()))
    assert limited.value.details["retry_after"] == 300.0
    with pytest.raises(UpstreamRateLimitedError):
        asyncio.run(adapter.fetch_bars(query()))
    assert len(stub.calls) == 1
    now[0] = 300.0
    stub.set_rows("stock_zh_a_hist_em", em_rows(["2026-01-02"]))
    result = asyncio.run(adapter.fetch_bars(query()))
    assert len(result.bars) == 1
    assert len(stub.calls) == 2


def test_transport_circuit_stays_502_and_other_variants_bypass(
    monkeypatch: pytest.MonkeyPatch, stub: StubAkshare
) -> None:
    install(monkeypatch, stub)
    stub.set_errors(
        "stock_zh_a_hist_em",
        [requests.exceptions.ConnectionError("reset"), requests.exceptions.Timeout("slow")],
    )
    now = [0.0]
    adapter = AkshareAdapter(failure_threshold=2, clock=lambda: now[0])
    with pytest.raises(UpstreamError) as first:
        asyncio.run(adapter.fetch_bars(query()))
    assert "retry_after" not in first.value.details
    with pytest.raises(UpstreamError) as opened:
        asyncio.run(adapter.fetch_bars(query()))
    assert not isinstance(opened.value, UpstreamRateLimitedError)
    assert opened.value.details["reason"] == "eastmoney_circuit_open"
    assert opened.value.details["retry_after"] == 300.0
    with pytest.raises(UpstreamError):
        asyncio.run(adapter.fetch_bars(query()))
    assert len(stub.calls) == 2
    stub.set_errors("stock_zh_a_hist_sina", [requests.exceptions.ConnectionError("other variant")])
    with pytest.raises(UpstreamError) as other:
        asyncio.run(adapter.fetch_bars(query(operation="stock_zh_a_hist_sina", variant="sina")))
    assert "retry_after" not in other.value.details
    assert len(stub.calls) == 3


def test_unclassified_exceptions_do_not_open_circuit(
    monkeypatch: pytest.MonkeyPatch, stub: StubAkshare
) -> None:
    install(monkeypatch, stub)
    stub.set_errors("stock_zh_a_hist_em", [ValueError("bad data"), http_error(403)])
    adapter = AkshareAdapter(failure_threshold=1)
    for _ in range(2):
        with pytest.raises(UpstreamError) as error:
            asyncio.run(adapter.fetch_bars(query()))
        assert "retry_after" not in error.value.details
    stub.set_rows("stock_zh_a_hist_em", em_rows(["2026-01-02"]))
    assert len(asyncio.run(adapter.fetch_bars(query())).bars) == 1
    assert len(stub.calls) == 3


def test_invalid_parameter_maps_to_invalid_request(
    monkeypatch: pytest.MonkeyPatch, stub: StubAkshare
) -> None:
    """SDK 参数校验失败（起止顺序、无效代码等）各 variant 都返回 422。"""
    install(monkeypatch, stub)
    stub.set_errors("stock_zh_a_hist_tx", [InvalidParameterError("start > end")])
    with pytest.raises(InvalidRequestError) as error:
        asyncio.run(
            AkshareAdapter().fetch_bars(
                query(operation="stock_zh_a_hist_tx", variant="tencent", adjust="none")
            )
        )
    assert error.value.code == "INVALID_REQUEST"
    assert error.value.details["variant"] == "tencent"


def test_invalid_parameter_releases_half_open_probe() -> None:
    now = [0.0]
    adapter = AkshareAdapter(clock=lambda: now[0])
    adapter._circuit.record_rate_limited()
    now[0] = 300.0
    probe = adapter._circuit.before_request()
    error = adapter._upstream_error("eastmoney", InvalidParameterError("bad symbol"), probe)
    assert isinstance(error, InvalidRequestError)
    with pytest.raises(UpstreamError) as reopened:
        adapter._circuit.before_request()
    assert reopened.value.details["retry_after"] == 2400.0


def test_sdk_network_error_counts_as_transport_failure(
    monkeypatch: pytest.MonkeyPatch, stub: StubAkshare
) -> None:
    install(monkeypatch, stub)
    stub.set_errors(
        "stock_zh_a_hist_em",
        [NetworkError("exhausted retries"), NetworkError("exhausted retries")],
    )
    now = [0.0]
    adapter = AkshareAdapter(failure_threshold=2, clock=lambda: now[0])
    with pytest.raises(UpstreamError) as first:
        asyncio.run(adapter.fetch_bars(query()))
    assert "retry_after" not in first.value.details
    with pytest.raises(UpstreamError) as opened:
        asyncio.run(adapter.fetch_bars(query()))
    assert opened.value.details["reason"] == "eastmoney_circuit_open"
    assert opened.value.details["retry_after"] == 300.0
    assert len(stub.calls) == 2


def test_api_and_parsing_errors_stay_upstream_error(
    monkeypatch: pytest.MonkeyPatch, stub: StubAkshare
) -> None:
    """APIError/DataParsingError 归为上游错误，不进入熔断计数。"""
    install(monkeypatch, stub)
    stub.set_errors(
        "stock_zh_a_hist_em",
        [APIError("status 502", status_code=502), DataParsingError("bad json")],
    )
    adapter = AkshareAdapter(failure_threshold=1)
    for _ in range(2):
        with pytest.raises(UpstreamError) as error:
            asyncio.run(adapter.fetch_bars(query()))
        assert "retry_after" not in error.value.details
    stub.set_rows("stock_zh_a_hist_em", em_rows(["2026-01-02"]))
    assert len(asyncio.run(adapter.fetch_bars(query())).bars) == 1
    assert len(stub.calls) == 3


def test_missing_sdk(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setitem(sys.modules, "akshare", None)
    with pytest.raises(ProviderNotImplementedError):
        asyncio.run(AkshareAdapter().fetch_bars(query()))


def test_http_contract_and_health(monkeypatch: pytest.MonkeyPatch, stub: StubAkshare) -> None:
    install(monkeypatch, stub)
    stub.set_rows("stock_zh_a_hist_em", em_rows(["2026-01-02"]))
    app = create_app("tapehub-akshare-adapter", AkshareAdapter())
    with TestClient(app) as client:
        health = client.get("/health")
        assert health.status_code == 200
        assert health.json()["api_version"] == "adapter_v1"
        assert stub.calls == []
        payload = query().model_dump(mode="json")
        response = client.post("/internal/v1/bars", json=payload)
        assert response.status_code == 200
        body = response.json()
        assert body["bars"][0]["volume"] == 1234500.0
        assert body["bars"][0]["extensions"]["pct_change"] == 2.0
        assert "provider" not in body
        invalid = client.post("/internal/v1/bars", json={**payload, "offset": 0})
        assert invalid.status_code == 422
        assert invalid.json()["error"]["code"] == "INVALID_REQUEST"
        stub.set_errors("stock_zh_a_hist_em", [http_error(429)])
        limited = client.post("/internal/v1/bars", json=payload)
        assert limited.status_code == 429
        assert limited.json()["error"]["code"] == "UPSTREAM_RATE_LIMITED"
        assert limited.json()["error"]["details"]["retry_after"] > 0
        calls = len(stub.calls)
        blocked = client.post("/internal/v1/bars", json=payload)
        assert blocked.status_code == 429
        assert len(stub.calls) == calls


def test_app_startup_self_check(monkeypatch: pytest.MonkeyPatch, stub: StubAkshare) -> None:
    """SDK 缺少已解析 operation 时启动必须失败，不能让容器带病健康。"""
    import importlib

    import tapehub_adapter_akshare.app as akshare_app

    install(monkeypatch, stub)
    module = importlib.reload(akshare_app)
    assert module.app is not None

    class MissingOpStub(StubAkshare):
        def __getattr__(self, operation: str) -> Any:
            if operation == "stock_hk_hist_em":
                raise AttributeError(operation)
            return super().__getattr__(operation)

    monkeypatch.setitem(sys.modules, "akshare", MissingOpStub())
    with pytest.raises(RuntimeError) as error:
        importlib.reload(akshare_app)
    assert "stock_hk_hist_em" in str(error.value)
    # 还原为完整桩并重载，避免把失败状态留在模块里
    install(monkeypatch, stub)
    importlib.reload(akshare_app)
