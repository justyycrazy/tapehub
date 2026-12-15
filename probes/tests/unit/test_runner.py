"""runner 单元测试：五种 verdict、预算与节流、超时、取消、资源释放与 dry-run。

全部经内存版 TapeHub 走完整的 runner 判定路径，零网络。
"""

from __future__ import annotations

import asyncio
import datetime as dt
import itertools
import time
from typing import Any

import httpx
import pytest

from support import (
    DEMO_VIEW,
    INSTRUMENT,
    MULTI_VIEW,
    EndlessSSE,
    FakeTapeHub,
    at,
    bars,
    bars_payload,
    capability,
    case_of,
    echo_bars,
    error_response,
    interval,
    json_response,
    merge,
    plan_for,
    probe_document,
    quote_frame_payload,
    quote_payload,
    quote_response_payload,
    run_provider,
    run_provider_in_loop,
    sse_frame,
    status_frame_payload,
    stream_response,
    verdicts,
)
from tapehub_probes import runner as runner_module
from tapehub_probes.catalog import ProviderView
from tapehub_probes.errors import ConfigError, SectionInterrupted
from tapehub_probes.raw import BUDGET_EXHAUSTED_REASON
from tapehub_probes.runner import (
    INTERRUPTED_REASON,
    Budget,
    Pacer,
    dry_run_result,
)
from tapehub_probes.schema import BEIJING

STOCK = "stock-P1D-none-demo"
QFQ = "stock-P1D-qfq-demo"
HFQ = "stock-P1D-hfq-demo"
QUOTE = "quote-stock-demo"
STREAM = "stream-stock-demo"
HISTORY = "history-depth-stock-P1D-demo"
LIMIT = "limit-stock-P1D-demo"
QUOTE_PARAMS = {
    "provider": "demo",
    "asset_type": "stock",
    "instrument": INSTRUMENT,
    "variant": "demo",
}
WINDOW = {"start": "2025-01-01", "end": "2025-12-31"}
RAW_CASE = {
    "id": "raw-1",
    "module": "some_sdk",
    "requires": {"extras": ["some_sdk"], "env": ["TAPEHUB_PROBES_SOME_SDK_TOKEN"]},
    "call": [{"module_func": "fetch"}],
    "expect": {"status": "ok", "min_fields": ["code"]},
}


def run(coro: Any) -> Any:
    """在独立事件循环里执行协程。"""
    return asyncio.run(coro)


def analysis(**chain: Any) -> dict[str, Any]:
    """只含分析探针的探针文件（关闭声明展开，便于逐项断言）。"""
    return probe_document(chain={"include_declared": False, **chain})


def floor_responder(floor: dt.datetime) -> Any:
    """从 ``floor`` 起有数据的 bars 应答器（窗口整体早于 floor 时返回空）。"""

    def responder(request: httpx.Request) -> httpx.Response:
        params = request.url.params
        first, end = max(at(params["start"]), floor), at(params["end"])
        rows = (
            [row for row in bars(first, 5) if at(row["timestamp"]) <= end] if first <= end else []
        )
        return json_response(request, 200, bars_payload(params=params, bars=rows))

    return responder


def sse(*frames: bytes, stream: EndlessSSE | None = None) -> Any:
    return lambda request: stream_response(request, frames, stream=stream)


def subscribing(request: httpx.Request) -> list[bytes]:
    return [
        sse_frame("status", status_frame_payload(request.url.params)),
        sse_frame("quote", quote_frame_payload(request.url.params)),
    ]


# ---------------------------------------------------------------------------
# 预算与节流
# ---------------------------------------------------------------------------


def test_budget_never_over_claims() -> None:
    budget = Budget(max_calls=5)
    assert budget.take("public", 3) and budget.used == 3 and budget.remaining == 2
    assert not budget.take("public", 3) and budget.used == 3  # 不够则一次都不领
    assert budget.take("local", 2) and budget.exhausted
    assert not budget.take("public") and not budget.take("local")
    assert budget.snapshot() == {
        "max_calls": 5,
        "public_api_ops": 3,
        "local_sdk_calls": 2,
        "release_calls": 0,
    }


def test_pacer_enforces_minimum_interval() -> None:
    async def scenario() -> float:
        pacer = Pacer(0.05)
        started = time.perf_counter()
        for _ in range(4):
            await pacer.wait()
        return time.perf_counter() - started

    assert run(scenario()) >= 0.14  # 首次不等待，其后三次各 ≥ 0.05s


def test_pacer_rechecks_the_deadline_when_sleep_returns_early(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """``asyncio.sleep`` 可能提前返回（Windows 计时器粒度 15.625ms）：必须复核到期时刻。

    用假时钟与「多于一格的睡眠一律提前一格返回」的假 sleep 做确定性验证，不依赖
    真实计时。刻度取 1/64 秒（二进制可精确表示），避免浮点残差。
    """

    class Clock:
        ticks = 6_400_000  # 以 1/64 秒计：起点 100000.0

        def perf_counter(self) -> float:
            return self.ticks / 64

    clock = Clock()
    naps: list[float] = []
    real_sleep = asyncio.sleep

    async def coarse_sleep(delay: float) -> None:
        naps.append(delay)
        await real_sleep(0)
        steps = round(delay * 64)
        clock.ticks += steps if steps <= 1 else steps - 1

    monkeypatch.setattr(runner_module, "time", clock)
    monkeypatch.setattr(runner_module.asyncio, "sleep", coarse_sleep)

    async def scenario() -> None:
        pacer = Pacer(0.0625)  # 4 格
        await pacer.wait()  # 首次不等待
        await pacer.wait()
        await pacer.wait()

    run(scenario())
    # 第二次：睡 4 格却提前 1 格返回 → 复核后补睡 1 格才放行；第三次同理
    assert naps == [0.0625, 0.015625] * 2
    assert clock.ticks == 6_400_008  # 两次受节流的等待都恰好在到期时刻放行


def test_pacing_spaces_consecutive_public_calls() -> None:
    fake = FakeTapeHub()
    stamps: list[float] = []

    def responder(request: httpx.Request) -> httpx.Response:
        stamps.append(time.perf_counter())
        return echo_bars(request)

    fake.bars_responder = responder
    run_provider(fake, probe_document(pacing={"call_interval_s": 0.04, "timeout_s": 5.0}))
    gaps = [later - earlier for earlier, later in itertools.pairwise(stamps)]
    assert len(stamps) == 4 and all(gap >= 0.035 for gap in gaps)


# ---------------------------------------------------------------------------
# availability
# ---------------------------------------------------------------------------


def test_default_run_confirms_every_declared_case() -> None:
    fake = FakeTapeHub()
    result = run_provider(fake, probe_document())
    assert verdicts(result) == {
        "stock-PT1M-none-demo": "confirmed",
        STOCK: "confirmed",
        QFQ: "confirmed",
        HFQ: "confirmed",
        QUOTE: "confirmed",
        STREAM: "confirmed",
    }
    assert result.budget["public_api_ops"] == 6 and result.aborted is None and not result.has_failed
    # 真跑只打公共行情端点
    assert sorted({request.url.path for request in fake.requests}) == [
        "/v1/market/bars",
        "/v1/market/quotes",
        "/v1/market/quotes/stream",
    ]


def test_availability_confirmed_with_explicit_request_and_capped_samples() -> None:
    fake = FakeTapeHub()
    case = case_of(run_provider(fake, probe_document(), case_ids=[STOCK]), STOCK)
    assert case.verdict == "confirmed" and case.reason == "可用性确认"
    assert case.observation["count"] == 5 and len(case.observation["samples"]) == 3
    assert case.public_api_ops == 1 and case.local_sdk_calls == 0 and case.duration_ms is not None
    assert case.observation["non_beijing_timestamps"] == 0 and case.observation["partial"] is False
    assert case.dims["instrument"] == INSTRUMENT and case.dims["variant"] == "demo"
    call = fake.bars_calls()[0]
    assert call["provider"] == "demo" and call["variant"] == "demo" and call["adjust"] == "none"
    assert call["offset"] == "0" and call["limit"] == "500"
    assert (
        call["start"] == "2025-01-01T00:00:00+08:00"
        and call["end"] == "2025-12-31T23:59:59.999999+08:00"
    )


@pytest.mark.parametrize(
    "rows,fragment",
    [
        ([], "返回 0 根 bar"),
        (bars(at("2025-01-02T00:00:00+08:00"), 2), "count 2 < min_bars 3"),
        (bars(at("2025-01-02T00:00:00+08:00"), 5, volume=None), "required_fields"),
    ],
)
def test_availability_failures(rows: list[dict[str, Any]], fragment: str) -> None:
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: json_response(
        request, 200, bars_payload(params=request.url.params, bars=rows)
    )
    case = case_of(run_provider(fake, probe_document(), case_ids=[STOCK]), STOCK)
    assert case.verdict == "failed" and fragment in case.reason


def test_availability_api_error_is_failed_without_samples() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: error_response(
        request, 409, "PROVIDER_DISABLED", "Provider is disabled.", details={"provider": "demo"}
    )
    case = case_of(run_provider(fake, probe_document(), case_ids=[STOCK]), STOCK)
    assert case.verdict == "failed" and "PROVIDER_DISABLED" in case.reason
    assert case.observation["error"] == {
        "error_type": "api",
        "error_code": "PROVIDER_DISABLED",
        "http_status": 409,
        "message": "Provider is disabled.",
        "request_id": "req_test",
        "details": {"provider": "demo"},
    }
    assert "samples" not in case.observation  # 失败不留样本


def test_availability_timeout_is_failed() -> None:
    """runner 自己用探针文件的 pacing.timeout_s 约束每次调用，不依赖客户端配置。"""
    fake = FakeTapeHub()

    async def sleeping(request: httpx.Request) -> httpx.Response:
        await asyncio.sleep(0.3)
        return json_response(request, 200, bars_payload(params=request.url.params, bars=[]))

    fake.bars_responder = sleeping
    document = probe_document(pacing={"timeout_s": 0.05})
    case = case_of(run_provider(fake, document, case_ids=[STOCK]), STOCK)
    assert case.verdict == "failed" and "TIMEOUT" in case.reason
    assert case.observation["error"]["error_type"] == "timeout"


def test_availability_non_beijing_timestamps_are_suspect() -> None:
    fake = FakeTapeHub()

    def responder(request: httpx.Request) -> httpx.Response:
        rows = [
            {**row, "timestamp": at(row["timestamp"]).astimezone(dt.UTC).isoformat()}
            for row in bars(at("2025-01-02T00:00:00+08:00"), 5)
        ]
        return json_response(
            request,
            200,
            bars_payload(params=request.url.params, bars=rows, partial=True, warnings=["截断"]),
        )

    fake.bars_responder = responder
    case = case_of(run_provider(fake, probe_document(), case_ids=[STOCK]), STOCK)
    assert case.verdict == "suspect" and "时间戳" in case.reason
    assert case.observation["partial"] is True and case.observation["warnings"] == ["截断"]
    assert case.observation["non_beijing_timestamps"] == 5


# ---------------------------------------------------------------------------
# quote / stream
# ---------------------------------------------------------------------------


def test_quote_confirmed_and_null_prices_failed() -> None:
    fake = FakeTapeHub()
    case = case_of(run_provider(fake, probe_document(), case_ids=[QUOTE]), QUOTE)
    assert case.verdict == "confirmed"
    assert case.observation["populated_fields"] == [
        "timestamp",
        "last_price",
        "bid_price1",
        "ask_price1",
        "volume",
    ]
    assert case.observation["undeclared_populated_fields"] == ["volume"]
    assert case.observation["quote"]["last_price"] == 10.0 and case.public_api_ops == 1
    assert set(fake.calls("/v1/market/quotes")[0]) == {
        "provider",
        "asset_type",
        "instrument",
        "variant",
    }

    fake.quotes_responder = lambda request: json_response(
        request,
        200,
        quote_response_payload(
            request.url.params, quote_payload(last_price=None, bid_price1=None, ask_price1=None)
        ),
    )
    case = case_of(run_provider(fake, probe_document(), case_ids=[QUOTE]), QUOTE)
    assert case.verdict == "failed" and "全为 null" in case.reason


def test_quote_null_volume_does_not_fail() -> None:
    fake = FakeTapeHub()
    fake.quotes_responder = lambda request: json_response(
        request, 200, quote_response_payload(request.url.params, quote_payload(volume=None))
    )
    assert (
        case_of(run_provider(fake, probe_document(), case_ids=[QUOTE]), QUOTE).verdict
        == "confirmed"
    )


def test_quote_api_error_is_failed() -> None:
    fake = FakeTapeHub()
    fake.quotes_responder = lambda request: error_response(
        request, 408, "QUOTE_NOT_READY", "Quote not ready."
    )
    case = case_of(run_provider(fake, probe_document(), case_ids=[QUOTE]), QUOTE)
    assert case.verdict == "failed" and "QUOTE_NOT_READY" in case.reason


def stream_case(fake: FakeTapeHub, **stream: Any) -> Any:
    document = probe_document(chain={"stream": stream}) if stream else probe_document()
    return case_of(run_provider(fake, document, case_ids=[STREAM]), STREAM)


def test_stream_confirmed_releases_connection() -> None:
    fake = FakeTapeHub()
    case = stream_case(fake)
    assert case.verdict == "confirmed" and case.public_api_ops == 1
    assert case.observation["http_status"] == 200 and case.observation["released"] is True
    assert (
        case.observation["subscribed_ms"] is not None
        and case.observation["first_quote_ms"] is not None
    )
    # 首个有效 quote 到手即主动取消：其后的心跳帧不再读取
    assert case.observation["quote"]["last_price"] == 10.0 and case.observation["heartbeats"] == 0
    request = fake.calls("/v1/market/quotes/stream")
    assert set(request[0]) == {"provider", "asset_type", "instrument", "variant"}
    assert fake.requests[0].headers["accept"] == "text/event-stream"


def test_stream_fails_when_first_business_status_is_not_subscribed() -> None:
    fake = FakeTapeHub()
    fake.stream_responder = sse(
        sse_frame("status", status_frame_payload(QUOTE_PARAMS, "upstream_disconnected"))
    )
    case = stream_case(fake)
    assert (
        case.verdict == "failed"
        and "（status）" in case.reason
        and "upstream_disconnected" in case.reason
    )
    assert case.observation["released"] is True


def test_stream_reports_terminal_close_reason() -> None:
    fake = FakeTapeHub()
    fake.stream_responder = sse(
        sse_frame("status", status_frame_payload(QUOTE_PARAMS)),
        sse_frame(
            "status",
            {
                **status_frame_payload(QUOTE_PARAMS, "stream_closed"),
                "reason": "provider_disabled",
            },
        ),
    )
    case = stream_case(fake)
    assert case.verdict == "failed" and "（quote）" in case.reason
    assert "provider_disabled" in case.reason
    assert case.observation["released"] is True


def test_stream_fails_when_no_status_arrives_in_time() -> None:
    fake = FakeTapeHub()
    endless = EndlessSSE([], interval=0.01)
    fake.stream_responder = sse(stream=endless)
    case = stream_case(fake, first_status_timeout_s=0.1, first_quote_timeout_s=0.1)
    assert case.verdict == "failed" and "未收到首个业务状态 subscribed" in case.reason
    assert case.observation["released"] is True and endless.closed is True


def test_stream_fails_when_no_quote_arrives_in_time() -> None:
    fake = FakeTapeHub()
    endless = EndlessSSE([sse_frame("status", status_frame_payload(QUOTE_PARAMS))], interval=0.01)
    fake.stream_responder = sse(stream=endless)
    case = stream_case(fake, first_status_timeout_s=0.1, first_quote_timeout_s=0.1)
    assert case.verdict == "failed" and "首个 quote" in case.reason
    assert case.observation["subscribed_ms"] is not None and case.observation["released"] is True
    assert endless.closed is True and endless.heartbeats_sent >= 2


def test_stream_fails_on_quote_attribution_mismatch() -> None:
    fake = FakeTapeHub()
    fake.stream_responder = sse(
        sse_frame("status", status_frame_payload(QUOTE_PARAMS)),
        sse_frame("quote", quote_frame_payload(QUOTE_PARAMS, provider="other")),
    )
    case = stream_case(fake)
    assert (
        case.verdict == "failed"
        and "（attribution）" in case.reason
        and "provider='other'" in case.reason
    )


def test_stream_fails_on_frame_contract_violation() -> None:
    fake = FakeTapeHub()
    fake.stream_responder = sse(b"event: tick\ndata: {}\n\n")
    case = stream_case(fake)
    assert (
        case.verdict == "failed"
        and "（frame）" in case.reason
        and "未知 SSE 事件类型" in case.reason
    )
    assert case.observation["released"] is True


def test_stream_fails_on_connect_errors() -> None:
    wrong_type = FakeTapeHub()
    wrong_type.stream_responder = lambda request: httpx.Response(
        200, json={"data": {}}, request=request
    )
    case = stream_case(wrong_type)
    assert (
        case.verdict == "failed"
        and "（connect）" in case.reason
        and "CONTRACT_VIOLATION" in case.reason
    )
    assert "text/event-stream" in case.reason and case.observation["released"] is True

    rejected = FakeTapeHub()
    rejected.stream_responder = lambda request: error_response(
        request, 422, "UNSUPPORTED_CAPABILITY", "Provider does not implement quote streaming."
    )
    case = stream_case(rejected)
    assert (
        case.verdict == "failed"
        and "UNSUPPORTED_CAPABILITY" in case.reason
        and "（HTTP 422）" in case.reason
    )


def test_stream_fails_when_server_closes_early() -> None:
    fake = FakeTapeHub()
    fake.stream_responder = sse(sse_frame("status", status_frame_payload(QUOTE_PARAMS)))
    case = stream_case(fake)
    assert (
        case.verdict == "failed" and "EOF" in case.reason and case.observation["released"] is True
    )


# ---------------------------------------------------------------------------
# adjust_diff
# ---------------------------------------------------------------------------


def adjust(**overrides: Any) -> dict[str, Any]:
    config: dict[str, Any] = {
        "targets": ["stock"],
        "window": WINDOW,
        "intervals": ["P1D"],
        "pairs": [["none", "qfq"], ["none", "hfq"]],
    }
    config.update(overrides)
    return analysis(adjust_diff=config)


def test_adjust_diff_confirmed_when_adjusted_series_differ() -> None:
    fake = FakeTapeHub()
    result = run_provider(fake, adjust())
    assert verdicts(result) == {
        "adjust-diff-stock-P1D-none-vs-qfq-demo": "confirmed",
        "adjust-diff-stock-P1D-none-vs-hfq-demo": "confirmed",
    }
    case = case_of(result, "adjust-diff-stock-P1D-none-vs-qfq-demo")
    compare = case.observation["compares"][0]
    assert compare["compared"] == 5 and compare["max_abs_diff"] == pytest.approx(1.0)
    assert case.observation["baseline_count"] == 5 and case.public_api_ops == 2
    assert [call["adjust"] for call in fake.bars_calls()] == ["none", "qfq", "none", "hfq"]


def test_adjust_diff_suspect_when_series_are_identical() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = floor_responder(at("1990-01-01T00:00:00+08:00"))
    case = run_provider(fake, adjust(pairs=[["none", "qfq"]])).cases[0]
    assert case.verdict == "suspect" and "adjust_no_op_suspect" in case.reason


def test_adjust_diff_suspect_when_series_do_not_overlap() -> None:
    def shifted(request: httpx.Request) -> httpx.Response:
        params = request.url.params
        offset = {"none": 0, "qfq": 40, "hfq": 80}[params["adjust"]]
        return json_response(
            request,
            200,
            bars_payload(
                params=params, bars=bars(at(params["start"]) + dt.timedelta(days=offset), 5)
            ),
        )

    fake = FakeTapeHub()
    fake.bars_responder = shifted
    case = run_provider(fake, adjust(pairs=[["none", "qfq"]])).cases[0]
    assert case.verdict == "suspect" and "无可对比的重叠时间戳" in case.reason


def test_adjust_diff_failed_when_either_side_errors() -> None:
    def failing_on_qfq(request: httpx.Request) -> httpx.Response:
        if request.url.params["adjust"] == "qfq":
            return error_response(request, 422, "UNSUPPORTED_CAPABILITY", "Not supported.")
        return echo_bars(request)

    fake = FakeTapeHub()
    fake.bars_responder = failing_on_qfq
    case = run_provider(fake, adjust(pairs=[["none", "qfq"]])).cases[0]
    assert (
        case.verdict == "failed"
        and "compared" in case.reason
        and "UNSUPPORTED_CAPABILITY" in case.reason
    )
    assert case.public_api_ops == 2


# ---------------------------------------------------------------------------
# variant_consistency
# ---------------------------------------------------------------------------


def consistency(**overrides: Any) -> dict[str, Any]:
    config: dict[str, Any] = {"targets": ["stock"], "window": WINDOW}
    config.update(overrides)
    return analysis(variant_consistency=config)


def by_variant(shift: dict[str, float]) -> Any:
    def responder(request: httpx.Request) -> httpx.Response:
        params = request.url.params
        offset = shift.get(params["variant"], 0.0)
        return json_response(
            request,
            200,
            bars_payload(params=params, bars=bars(at(params["start"]), 5, close=10.0 + offset)),
        )

    return responder


def test_variant_consistency_confirmed_when_variants_agree() -> None:
    case = run_provider(FakeTapeHub(), consistency(), MULTI_VIEW).cases[0]
    assert case.verdict == "confirmed" and case.public_api_ops == 2
    assert (
        case.observation["variants"]["a"]["count"] == 5
        and case.observation["variants"]["b"]["count"] == 5
    )


def test_variant_consistency_suspect_beyond_tolerance() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = by_variant({"b": 0.5})
    case = run_provider(fake, consistency(), MULTI_VIEW).cases[0]
    assert case.verdict == "suspect"
    assert "max_diff=0.5" in case.reason and "first_at=2025-01-01T00:00:00+08:00" in case.reason


def test_variant_consistency_confirmed_within_tolerance() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = by_variant({"b": 0.004})
    case = run_provider(fake, consistency(tolerance=0.01), MULTI_VIEW).cases[0]
    assert case.verdict == "confirmed" and "容差 0.01" in case.reason and "0.004" in case.reason


def test_variant_consistency_failed_on_error_and_skipped_on_budget() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: error_response(request, 502, "UPSTREAM_ERROR", "boom")
    case = run_provider(fake, consistency(), MULTI_VIEW).cases[0]
    assert case.verdict == "failed" and "UPSTREAM_ERROR" in case.reason

    fake = FakeTapeHub()
    document = merge(consistency(), {"pacing": {"max_calls": 1}})
    case = run_provider(fake, document, MULTI_VIEW).cases[0]
    assert case.verdict == "skipped" and case.reason == BUDGET_EXHAUSTED_REASON
    assert len(fake.bars_calls()) == 1


# ---------------------------------------------------------------------------
# history_depth
# ---------------------------------------------------------------------------


def history(**overrides: Any) -> dict[str, Any]:
    config: dict[str, Any] = {"targets": ["stock"], "earliest": "2000-01-01", "intervals": ["P1D"]}
    config.update(overrides)
    return analysis(history_depth=config)


def history_case(fake: FakeTapeHub, **overrides: Any) -> Any:
    return run_provider(fake, history(**overrides)).cases[0]


def test_history_depth_spot_check_passes_with_single_call() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = floor_responder(at("2010-01-05T00:00:00+08:00"))
    case = history_case(fake)
    assert (
        case.verdict == "observe" and "声明抽验通过" in case.reason and "不自动回填" in case.reason
    )
    observation = case.observation
    assert (
        observation["first_bar"] == "2010-01-05T00:00:00+08:00"
        and observation["outcome"] == "converged"
    )
    assert observation["path"] == "spot-check" and observation["declaration_compat"] == "compatible"
    assert (
        observation["declared_start"] == "2010-01-01T00:00:00+08:00"
        and observation["declared_kind"] == "start"
    )
    assert observation["earliest_estimate"] == "2010-02-01T00:00:00+08:00"  # 估计值不参与判定
    assert case.public_api_ops == 1 and len(fake.bars_calls()) == 1


def test_history_depth_under_claim_is_observed_as_conservative() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = floor_responder(at("2009-06-01T00:00:00+08:00"))
    case = history_case(fake)
    assert case.verdict == "observe" and "under-claim" in case.reason
    assert case.observation["declaration_compat"] == "under_claim" and case.public_api_ops == 1


def test_history_depth_over_claim_falls_back_to_bisect_and_only_reports() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = floor_responder(at("2010-06-01T00:00:00+08:00"))
    case = history_case(fake)
    assert case.verdict == "observe" and "over-claim" in case.reason and "不自动回填" in case.reason
    assert case.observation["path"] == "bisect" and case.observation["outcome"] == "converged"
    assert case.observation["declaration_compat"] == "over_claim"
    assert case.observation["first_bar"] == "2010-06-01T00:00:00+08:00"
    assert case.observation["spot_check"] is not None
    assert case.public_api_ops > 1 and len(fake.bars_calls()) == case.public_api_ops
    assert {probe["phase"] for probe in case.observation["probes"]} <= {
        "spot-check",
        "era",
        "bisect",
        "verify",
    }


def test_history_depth_spot_check_consumes_case_sub_budget() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = floor_responder(at("2010-06-01T00:00:00+08:00"))
    case = history_case(fake, max_calls=1)
    assert case.verdict == "observe" and "子预算耗尽" in case.reason
    assert case.public_api_ops == 1 and len(fake.bars_calls()) == 1
    assert case.observation["calls_used"] == 1
    assert [probe["phase"] for probe in case.observation["probes"]] == ["spot-check"]


def test_history_depth_retention_declaration_is_checked_against_today() -> None:
    today = dt.datetime.now(BEIJING).date()
    floor = today - dt.timedelta(days=30)
    fake = FakeTapeHub()
    fake.bars_responder = floor_responder(
        dt.datetime(floor.year, floor.month, floor.day, tzinfo=BEIJING)
    )
    case = run_provider(fake, history(intervals=["PT1M"])).cases[0]
    assert case.case_id == "history-depth-stock-PT1M-demo" and case.verdict == "observe"
    assert case.observation["declared_kind"] == "retention_days"
    assert case.observation["declared_retention_days"] == 30 and case.public_api_ops == 1
    assert case.observation["declaration_compat"] == "compatible"


UNDECLARED_VIEW = merge(
    DEMO_VIEW,
    {
        "capabilities": [
            capability("bars", intervals=[interval("P1D")], adjustments=["none", "qfq", "hfq"])
        ]
    },
)


def test_history_depth_floor_hit_is_observed_without_backfill() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = floor_responder(at("1990-01-01T00:00:00+08:00"))
    result = run_provider(fake, history(), UNDECLARED_VIEW)
    case = case_of(result, HISTORY)
    assert case.verdict == "observe" and "触底" in case.reason and "不回填" in case.reason
    assert case.observation["outcome"] == "floor_hit" and case.observation["first_bar"] is None


def test_history_depth_no_data_is_observed() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: json_response(
        request, 200, bars_payload(params=request.url.params, bars=[])
    )
    case = case_of(run_provider(fake, history(), UNDECLARED_VIEW), HISTORY)
    assert case.verdict == "observe" and "无数据" in case.reason
    assert case.observation["outcome"] == "no_data"


def test_history_depth_api_error_is_failed() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: error_response(
        request, 504, "UPSTREAM_TIMEOUT", "timed out"
    )
    case = history_case(fake)
    assert case.verdict == "failed" and "UPSTREAM_TIMEOUT" in case.reason


@pytest.mark.parametrize(
    "file_budget,verdict,fragment",
    [
        (2, "skipped", BUDGET_EXHAUSTED_REASON),
        (3, "skipped", BUDGET_EXHAUSTED_REASON),
        (5, "observe", "子预算耗尽"),
    ],
)
def test_history_depth_file_budget_is_skipped_and_sub_budget_is_observed(
    file_budget: int, verdict: str, fragment: str
) -> None:
    """文件预算耗尽 → skipped；只有子预算（history.max_calls）耗尽才是 observe。"""
    fake = FakeTapeHub()
    fake.bars_responder = floor_responder(at("2010-06-01T00:00:00+08:00"))
    document = merge(history(max_calls=3), {"pacing": {"max_calls": file_budget}})
    result = run_provider(fake, document, UNDECLARED_VIEW)
    case = result.cases[0]
    assert case.verdict == verdict and fragment in case.reason
    # 实际发出的公共 API 操作数既不超过文件预算，也如实计入结果
    assert len(fake.bars_calls()) == result.budget["public_api_ops"] <= file_budget


# ---------------------------------------------------------------------------
# limit_truncation
# ---------------------------------------------------------------------------


def limit(**overrides: Any) -> dict[str, Any]:
    config: dict[str, Any] = {"targets": ["stock"], "interval": "P1D", "max_range": "P1Y"}
    config.update(overrides)
    return analysis(limit_truncation=config)


def test_limit_truncation_only_observes_the_public_chain() -> None:
    fake = FakeTapeHub()
    case = run_provider(fake, limit()).cases[0]
    assert case.case_id == LIMIT and case.verdict == "observe"
    assert "不能据此反推上游单次请求上限" in case.observation["note"]
    observation = case.observation
    assert observation["request_limit"] == 500 and observation["limit"] == 500
    assert observation["count"] == 5 and observation["partial"] is False
    assert observation["limit_rejected"] is False and observation["count_equals_limit"] is False
    assert observation["window_start"] == "2024-12-31T23:59:59.999999+08:00"
    call = fake.bars_calls()[0]
    assert call["limit"] == "500" and call["start"] == "2024-12-31T23:59:59.999999+08:00"


def test_limit_truncation_expect_partial() -> None:
    def truncated(request: httpx.Request) -> httpx.Response:
        rows = bars(at(request.url.params["start"]), 500, step=dt.timedelta(hours=1))
        return json_response(
            request, 200, bars_payload(params=request.url.params, bars=rows, partial=True)
        )

    fake = FakeTapeHub()
    fake.bars_responder = truncated
    assert run_provider(fake, limit(expect_partial=True)).cases[0].verdict == "confirmed"
    case = run_provider(fake, limit(expect_partial=False)).cases[0]
    assert case.verdict == "suspect" and case.observation["count_equals_limit"] is True


def test_limit_truncation_rejected_limit_is_observed() -> None:
    fake = FakeTapeHub()
    fake.bars_responder = lambda request: error_response(
        request,
        422,
        "INVALID_REQUEST",
        "Invalid request parameters.",
        details={"param": "limit", "reason": "exceeds max"},
    )
    case = run_provider(fake, limit(request_limit=100000)).cases[0]
    assert case.verdict == "observe" and case.observation["limit_rejected"] is True
    assert "拒绝" in case.reason and call_limit(fake) == "100000"


def call_limit(fake: FakeTapeHub) -> str:
    return fake.bars_calls()[0]["limit"]


# latency
# ---------------------------------------------------------------------------


def test_latency_repeats_identical_bars_calls_and_summarizes_timings() -> None:
    fake = FakeTapeHub()
    document = analysis(latency={"targets": ["stock"], "interval": "P1D", "repeat": 4})
    result = run_provider(fake, document)
    case = result.cases[0]
    assert case.verdict == "observe" and case.public_api_ops == 4
    assert "平均" in case.reason and "最大" in case.reason and "不含限速等待" in case.reason
    assert len(fake.bars_calls()) == 4
    assert all(call == fake.bars_calls()[0] for call in fake.bars_calls())
    observation = case.observation
    assert observation["requested_calls"] == observation["successful_calls"] == 4
    assert observation["complete"] is True and len(observation["timings_ms"]) == 4
    stats = observation["stats"]
    assert stats["min_ms"] <= stats["mean_ms"] <= stats["max_ms"]
    assert stats["min_ms"] <= stats["median_ms"] <= stats["max_ms"]
    assert result.budget["public_api_ops"] == 4


def test_latency_supports_quotes() -> None:
    fake = FakeTapeHub()
    document = analysis(latency={"targets": ["stock"], "data_type": "quotes", "repeat": 3})
    result = run_provider(fake, document)
    case = result.cases[0]
    assert case.verdict == "observe" and case.observation["data_type"] == "quotes"
    assert len(fake.calls("/v1/market/quotes")) == 3 and fake.bars_calls() == []


def test_latency_stops_on_first_call_error_and_keeps_prior_stats() -> None:
    fake = FakeTapeHub()
    calls = 0

    def fail_second(request: httpx.Request) -> httpx.Response:
        nonlocal calls
        calls += 1
        if calls == 2:
            return error_response(request, 502, "UPSTREAM_ERROR", "boom")
        return echo_bars(request)

    fake.bars_responder = fail_second
    document = analysis(latency={"targets": ["stock"], "interval": "P1D", "repeat": 4})
    case = run_provider(fake, document).cases[0]
    assert case.verdict == "failed" and case.public_api_ops == 2
    assert case.observation["attempted_calls"] == 2
    assert case.observation["successful_calls"] == 1
    assert case.observation["complete"] is False and len(case.observation["timings_ms"]) == 1
    assert calls == 2


def test_latency_budget_exhaustion_preserves_partial_observation() -> None:
    fake = FakeTapeHub()
    document = merge(
        analysis(latency={"targets": ["stock"], "interval": "P1D", "repeat": 3}),
        {"pacing": {"max_calls": 2}},
    )
    result = run_provider(fake, document)
    case = result.cases[0]
    assert case.verdict == "skipped" and case.reason == BUDGET_EXHAUSTED_REASON
    assert case.public_api_ops == 2 and case.observation["successful_calls"] == 2
    assert case.observation["complete"] is False
    assert len(fake.bars_calls()) == 2


# ---------------------------------------------------------------------------
# 预算、dry-run、框架异常、取消
# ---------------------------------------------------------------------------


def test_cases_after_budget_exhaustion_are_skipped_with_reason() -> None:
    fake = FakeTapeHub()
    result = run_provider(fake, probe_document(pacing={"max_calls": 3}))
    assert [case.verdict for case in result.cases] == ["confirmed"] * 3 + ["skipped"] * 3
    assert all(case.reason == BUDGET_EXHAUSTED_REASON for case in result.cases[3:])
    assert result.budget["public_api_ops"] == 3 and result.budget["max_calls"] == 3
    assert len(fake.requests) == 3 and not result.has_failed and result.aborted is None


def test_plan_level_skip_is_reported_without_calls() -> None:
    document = probe_document(chain={"skip": [{"case": QFQ, "reason": "已知缺口"}]})
    fake = FakeTapeHub()
    result = run_provider(fake, document)
    case = case_of(result, QFQ)
    assert case.verdict == "skipped" and case.reason == "explicit skip: 已知缺口"
    assert len(fake.requests) == 5


def test_dry_run_plans_without_client_or_sdk() -> None:
    plan = plan_for(probe_document(raw=[RAW_CASE]))
    result = dry_run_result(
        plan,
        env_lookup=lambda name: "configured" if name == "TAPEHUB_PROBES_SOME_SDK_TOKEN" else None,
    )
    assert result.cases and all(case.verdict == "skipped" for case in result.cases)
    assert all(case.reason.startswith("dry-run") for case in result.cases)
    assert result.budget["planned_public_api_ops"] == 6 and result.budget["public_api_ops"] == 0
    assert result.local_prerequisites == {
        "extras": {"some_sdk": None},  # dry-run 不探测模块安装情况
        "env": {"TAPEHUB_PROBES_SOME_SDK_TOKEN": True},
    }
    assert case_of(result, STOCK).observation["planned_public_api_ops"] == 1


def test_dry_run_reports_would_skip_reasons() -> None:
    document = probe_document(raw=[RAW_CASE], chain={"skip": [{"case": QFQ, "reason": "已知缺口"}]})
    result = dry_run_result(plan_for(document), env_lookup=lambda _name: None)
    skipped = case_of(result, QFQ)
    assert skipped.reason == "dry-run：计划最多 1 次公共 API 操作；将跳过：explicit skip: 已知缺口"
    raw = case_of(result, "raw-1")
    assert raw.reason == (
        "dry-run：计划 1 次本地 SDK 调用；将跳过：本地执行前提缺失 TAPEHUB_PROBES_SOME_SDK_TOKEN"
    )
    assert raw.observation["prerequisites"] == {
        "extras": {"some_sdk": None},
        "env": {"TAPEHUB_PROBES_SOME_SDK_TOKEN": False},
    }


def test_framework_error_in_one_case_does_not_abort_the_section(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    from tapehub_probes import runner

    original = runner._run_availability

    async def exploding(ctx: Any, case: Any) -> Any:
        if case.case_id == QFQ:
            raise RuntimeError("framework bug")
        return await original(ctx, case)

    monkeypatch.setattr(runner, "_run_availability", exploding)
    result = run_provider(FakeTapeHub(), probe_document())
    broken = case_of(result, QFQ)
    assert broken.verdict == "failed" and broken.reason.startswith("探针执行异常：RuntimeError")
    assert broken.observation["error"]["error_code"] == "PROBE_ERROR"
    assert (
        case_of(result, STOCK).verdict == "confirmed"
        and case_of(result, QUOTE).verdict == "confirmed"
    )
    assert result.aborted is None and result.has_failed
    assert all(record.exc_info is None for record in caplog.records)


def test_disabled_provider_skips_chain_but_local_prerequisites_are_still_checked() -> None:
    fake = FakeTapeHub()
    result = run_provider(
        fake, probe_document(raw=[RAW_CASE]), merge(DEMO_VIEW, {"enabled": False})
    )
    assert result.chain_skip_reason is not None and "disabled" in result.chain_skip_reason
    chain = [case for case in result.cases if case.kind != "raw"]
    assert chain and all(
        case.verdict == "skipped" and "provider disabled" in case.reason for case in chain
    )
    assert len(fake.requests) == 0
    raw = case_of(result, "raw-1")
    assert raw.verdict == "skipped" and "本地执行前提缺失" in raw.reason  # 本机未安装 some_sdk
    assert raw.observation["prerequisites"]["extras"] == {"some_sdk": False}


def test_config_error_from_plan_is_not_swallowed() -> None:
    document = probe_document(chain={"skip": [{"case": "ghost-case", "reason": "目录已变"}]})
    with pytest.raises(ConfigError, match="未命中"):
        plan_for(document, ProviderView.model_validate(DEMO_VIEW))


def test_cancellation_mid_stream_releases_and_marks_rest_skipped() -> None:
    fake = FakeTapeHub()
    endless = EndlessSSE([sse_frame("status", status_frame_payload(QUOTE_PARAMS))], interval=0.01)
    fake.stream_responder = sse(stream=endless)

    async def scenario() -> Any:
        task = asyncio.create_task(
            run_provider_in_loop(fake, probe_document(), case_ids=[STOCK, STREAM])
        )
        while not endless.heartbeats_sent:
            await asyncio.sleep(0.005)
        task.cancel()
        with pytest.raises(SectionInterrupted) as excinfo:
            await task
        return excinfo.value.result

    result = run(scenario())
    assert result.aborted == "interrupted"
    assert [(case.case_id, case.verdict) for case in result.cases] == [
        (STOCK, "confirmed"),
        (STREAM, "skipped"),
    ]
    assert result.cases[1].reason == INTERRUPTED_REASON
    assert endless.closed is True and result.budget["public_api_ops"] == 2


def test_cancellation_during_hanging_rest_call_stops_new_calls() -> None:
    fake = FakeTapeHub()
    second_started = asyncio.Event()

    async def responder(request: httpx.Request) -> httpx.Response:
        if len(fake.bars_calls()) >= 2:
            second_started.set()
            await asyncio.sleep(30)
        return echo_bars(request)

    fake.bars_responder = responder

    async def scenario() -> Any:
        task = asyncio.create_task(
            run_provider_in_loop(fake, probe_document(), case_ids=[STOCK, QFQ, HFQ])
        )
        await asyncio.wait_for(second_started.wait(), 5)
        task.cancel()
        with pytest.raises(SectionInterrupted) as excinfo:
            await task
        return excinfo.value.result

    result = run(scenario())
    assert [case.verdict for case in result.cases] == ["confirmed", "skipped", "skipped"]
    assert all(case.reason == INTERRUPTED_REASON for case in result.cases[1:])
    assert len(fake.bars_calls()) == 2  # 中断后不再领取新调用


@pytest.mark.parametrize("transition", ["recycling", "upstream_disconnected"])
def test_stream_allows_recovery_before_first_quote(transition: str) -> None:
    fake = FakeTapeHub()
    fake.stream_responder = sse(
        sse_frame("status", status_frame_payload(QUOTE_PARAMS)),
        sse_frame("status", status_frame_payload(QUOTE_PARAMS, transition)),
        sse_frame("status", status_frame_payload(QUOTE_PARAMS)),
        sse_frame("quote", quote_frame_payload(QUOTE_PARAMS)),
    )
    case = stream_case(fake)
    assert case.verdict == "confirmed", case.reason


def test_stream_rejects_quote_without_recovery_subscription() -> None:
    """过渡态之后未经恢复 subscribed 的 quote 不被接受：与 adapter 的恢复屏障互为对照。"""
    fake = FakeTapeHub()
    fake.stream_responder = sse(
        sse_frame("status", status_frame_payload(QUOTE_PARAMS)),
        sse_frame("status", status_frame_payload(QUOTE_PARAMS, "upstream_disconnected")),
        sse_frame("quote", quote_frame_payload(QUOTE_PARAMS)),
    )
    case = stream_case(fake)
    assert case.verdict == "failed" and "（quote）" in case.reason and "未恢复" in case.reason
    assert case.observation["released"] is True


def test_call_error_is_not_reported_as_framework_error(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from tapehub_probes import runner
    from tapehub_probes.executor import CallTimeout

    async def unavailable(_ctx: Any, _case: Any) -> Any:
        raise CallTimeout(code="TIMEOUT", message="request timed out")

    monkeypatch.setattr(runner, "_run_availability", unavailable)
    result = run_provider(FakeTapeHub(), probe_document())
    broken = case_of(result, STOCK)
    assert broken.verdict == "failed"
    assert broken.reason == "调用失败：TIMEOUT"
    assert broken.observation["error"]["error_code"] == "TIMEOUT"


def test_stream_transport_failure_reason_does_not_claim_contract_violation() -> None:
    def broken(request: httpx.Request) -> httpx.Response:
        async def content() -> Any:
            yield sse_frame("status", status_frame_payload(request.url.params))
            raise httpx.ReadError("stream broke", request=request)

        return httpx.Response(
            200,
            headers={"content-type": "text/event-stream"},
            content=content(),
            request=request,
        )

    fake = FakeTapeHub()
    fake.stream_responder = broken
    case = stream_case(fake)
    assert case.verdict == "failed"
    assert case.observation["error"]["error_code"] == "TRANSPORT"
    assert "传输失败" in case.reason
    assert "帧不符合公共契约" not in case.reason


def test_availability_warnings_use_the_context_secret_masker() -> None:
    secret = "known-probe-secret"
    fake = FakeTapeHub()
    client = fake.client
    fake.client = lambda **kwargs: client(api_key=secret, **kwargs)
    fake.bars_responder = lambda request: json_response(
        request,
        200,
        bars_payload(
            params=request.url.params,
            bars=bars(at("2025-01-02T00:00:00+08:00"), 5),
            warnings=[f"upstream echoed {secret}"],
        ),
    )
    case = case_of(run_provider(fake, probe_document(), case_ids=[STOCK]), STOCK)
    assert case.observation["warnings"] == ["upstream echoed ***"]
    assert secret not in str(case.model_dump())


@pytest.mark.parametrize("terminal", [False, True])
def test_stream_reason_uses_the_context_secret_masker(terminal: bool) -> None:
    secret = "known-stream-secret"
    fake = FakeTapeHub()
    client = fake.client
    fake.client = lambda **kwargs: client(api_key=secret, **kwargs)
    if terminal:
        fake.stream_responder = sse(
            sse_frame("status", status_frame_payload(QUOTE_PARAMS)),
            sse_frame(
                "status",
                {
                    **status_frame_payload(QUOTE_PARAMS, "stream_closed"),
                    "reason": f"upstream echoed {secret}",
                },
            ),
        )
    else:
        fake.stream_responder = sse(
            sse_frame(
                "status",
                {
                    **status_frame_payload(QUOTE_PARAMS, "upstream_disconnected"),
                    "reason": f"upstream echoed {secret}",
                },
            )
        )
    case = stream_case(fake)
    assert secret not in case.reason
    assert "upstream echoed ***" in case.reason
    assert case.observation["released"] is True
