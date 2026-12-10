"""analysis 单元测试：序列对比、日历工具与历史深度搜索的全部分支。

历史深度用合成数据闭包构造已知库底，覆盖收敛、无数据、触底、预算中断与未收敛。
"""

from __future__ import annotations

import asyncio
import datetime as dt
import json
from types import SimpleNamespace
from typing import Any

import pytest

from support import at, bar
from tapehub_probes import analysis
from tapehub_probes.analysis import (
    SNAP_STEPS_MONTHS,
    add_months,
    compare_price_series,
    era_windows,
    grid_points,
    history_declaration_compat,
    month_end,
    next_boundary,
    null_rates,
    read_earliest_bar,
    run_history_depth,
)
from tapehub_probes.executor import Bar, CallError

LATEST = at("2026-11-24T10:00:00+08:00")
EARLIEST = at("1980-01-01T00:00:00+08:00")
DAY = dt.timedelta(days=1)
FLOOR = at("1995-03-10T00:00:00+08:00")
STAMPS = ["2025-01-02T00:00:00+08:00", "2025-01-03T00:00:00+08:00", "2025-01-06T00:00:00+08:00"]

FIELD_NAMES = ("open", "high", "low", "close", "volume", "amount")


def run(coro: Any) -> Any:
    """在独立事件循环里执行协程。"""
    return asyncio.run(coro)


def point(timestamp: dt.datetime, **values: Any) -> SimpleNamespace:
    return SimpleNamespace(**{"timestamp": timestamp, **dict.fromkeys(FIELD_NAMES), **values})


def series(timestamps: list[str], value: float) -> list[SimpleNamespace]:
    return [point(at(stamp), close=value) for stamp in timestamps]


# ---------------------------------------------------------------------------
# 序列对比与 null 率
# ---------------------------------------------------------------------------


def test_compare_identical_series() -> None:
    result = compare_price_series(series(STAMPS, 10.0), series(STAMPS, 10.0), "close")
    assert result.identical and result.overlapped and result.compared == 3
    assert result.max_abs_diff == 0.0 and result.first_divergence is None


def test_compare_detects_difference_and_first_divergence() -> None:
    left = series(STAMPS, 10.0)
    right = [
        point(at(STAMPS[0]), close=10.0),
        point(at(STAMPS[1]), close=10.5),
        point(at(STAMPS[2]), close=9.0),
    ]
    result = compare_price_series(left, right, "close")
    assert not result.identical
    assert result.max_abs_diff == pytest.approx(1.0)
    assert result.first_divergence == at(STAMPS[1])


def test_absolute_tolerance_keeps_verdict_but_records_diff() -> None:
    left = series(STAMPS, 10.0)
    right = [
        point(at(STAMPS[0]), close=10.0),
        point(at(STAMPS[1]), close=10.004),
        point(at(STAMPS[2]), close=9.996),
    ]
    within = compare_price_series(left, right, "close", tolerance=0.01)
    assert within.identical and within.tolerance == 0.01
    assert within.max_abs_diff == pytest.approx(0.004) and within.first_divergence is None
    beyond = compare_price_series(left, right, "close", tolerance=0.001)
    assert not beyond.identical and beyond.first_divergence == at(STAMPS[1])


def test_only_timestamp_intersection_is_compared() -> None:
    result = compare_price_series(series(STAMPS[:2], 10.0), series(STAMPS[1:], 11.0), "close")
    assert result.compared == 1 and result.max_abs_diff == pytest.approx(1.0)


def test_no_overlap_means_nothing_compared() -> None:
    disjoint = compare_price_series(series(STAMPS[:1], 10.0), series(STAMPS[2:], 10.0), "close")
    empty = compare_price_series([], [], "close")
    for result in (disjoint, empty):
        assert result.compared == 0 and not result.overlapped


def test_null_on_either_side_is_skipped() -> None:
    left = [point(at(STAMPS[0]), close=None), point(at(STAMPS[1]), close=10.0)]
    right = [point(at(STAMPS[0]), close=10.0), point(at(STAMPS[1]), close=None)]
    assert compare_price_series(left, right, "close").compared == 0


def test_compare_as_dict_is_json_safe() -> None:
    payload = compare_price_series(series(STAMPS, 10.0), series(STAMPS, 12.0), "close").as_dict()
    assert payload["first_divergence"] == STAMPS[0]
    assert payload["max_abs_diff"] == pytest.approx(2.0)
    json.dumps(payload)


def test_null_rates() -> None:
    rows = [
        point(at(STAMPS[0]), close=1.0, volume=None),
        point(at(STAMPS[1]), close=None, volume=2.0),
    ]
    assert null_rates(rows, ["close", "volume", "amount"]) == {
        "close": 0.5,
        "volume": 0.5,
        "amount": 1.0,
    }
    assert null_rates([], ["close"]) == {"close": 0.0}


def test_public_bar_shape_is_accepted_by_analysis() -> None:
    """执行器产出的公共 Bar（pydantic 模型）可直接参与对比。"""
    rows = [Bar.model_validate(bar(at(stamp), close=10.0)) for stamp in STAMPS]
    assert compare_price_series(rows, rows, "close").identical
    assert null_rates(rows, ["amount"]) == {"amount": 1.0}


# ---------------------------------------------------------------------------
# 日历工具
# ---------------------------------------------------------------------------


def test_add_months_clamps_day_to_month_end() -> None:
    assert add_months(at("2025-01-31T10:30:00+08:00"), 1) == at("2025-02-28T10:30:00+08:00")
    assert add_months(at("2024-01-31T00:00:00+08:00"), 1) == at("2024-02-29T00:00:00+08:00")
    assert add_months(at("2025-12-15T00:00:00+08:00"), 1) == at("2026-01-15T00:00:00+08:00")
    assert add_months(at("2025-03-31T00:00:00+08:00"), -1) == at("2025-02-28T00:00:00+08:00")


def test_month_end_and_next_boundary() -> None:
    assert month_end(at("2025-02-10T00:00:00+08:00")) == at("2025-02-28T23:59:59.999999+08:00")
    assert month_end(at("2025-12-10T00:00:00+08:00")) == at("2025-12-31T23:59:59.999999+08:00")
    assert next_boundary(at("2025-03-10T00:00:00+08:00")) == at("2025-04-01T00:00:00+08:00")
    assert next_boundary(at("2025-03-01T00:00:00+08:00")) == at("2025-03-01T00:00:00+08:00")
    assert next_boundary(at("2025-02-01T00:00:00+08:00"), "quarter") == at(
        "2025-04-01T00:00:00+08:00"
    )
    assert next_boundary(at("2025-08-01T00:00:00+08:00"), "half_year") == at(
        "2026-01-01T00:00:00+08:00"
    )
    assert set(SNAP_STEPS_MONTHS) == {"month", "quarter", "half_year"}


def test_grid_points_follow_snap_step() -> None:
    start, end = at("2025-01-15T00:00:00+08:00"), at("2025-05-01T00:00:00+08:00")
    assert grid_points(start, end) == [
        at("2025-02-01T00:00:00+08:00"),
        at("2025-03-01T00:00:00+08:00"),
        at("2025-04-01T00:00:00+08:00"),
    ]
    assert grid_points(at("2025-01-01T00:00:00+08:00"), end, "quarter") == [
        at("2025-01-01T00:00:00+08:00"),
        at("2025-04-01T00:00:00+08:00"),
    ]
    assert grid_points(at("2025-02-01T00:00:00+08:00"), end, "half_year") == []


def test_era_windows() -> None:
    eras = era_windows(EARLIEST, LATEST, 5)
    assert len(eras) == 10 and eras[0] == (EARLIEST, at("1985-01-01T00:00:00+08:00"))
    assert eras[-1] == (at("2025-01-01T00:00:00+08:00"), at("2030-01-01T00:00:00+08:00"))
    single = era_windows(at("2025-02-01T00:00:00+08:00"), at("2025-03-01T00:00:00+08:00"), 5)
    assert single == [(at("2025-02-01T00:00:00+08:00"), at("2025-03-01T00:00:00+08:00"))]


def test_history_declaration_compat_matrix() -> None:
    declared = at("2010-01-15T00:00:00+08:00")
    assert history_declaration_compat(declared, at("2010-01-02T00:00:00+08:00")) == "compatible"
    assert history_declaration_compat(declared, at("2010-01-31T00:00:00+08:00")) == "compatible"
    assert history_declaration_compat(declared, at("2010-06-01T00:00:00+08:00")) == "over_claim"
    assert history_declaration_compat(declared, at("2009-12-31T00:00:00+08:00")) == "under_claim"
    assert history_declaration_compat(None, declared) == "unknown"
    assert history_declaration_compat(declared, None) == "unknown"


# ---------------------------------------------------------------------------
# 历史深度搜索
# ---------------------------------------------------------------------------


def dataset(*ranges: tuple[dt.datetime, dt.datetime]) -> Any:
    """合成数据闭包：各 ``[floor, until]`` 区间的并集内有数据；每个窗口返回至多 3 根 bar。"""
    if not ranges:
        raise ValueError("至少需要一个数据区间")

    async def fetch(start: dt.datetime, end: dt.datetime) -> list[SimpleNamespace]:
        for floor, until in ranges:
            first, last = max(start, floor), min(end, until)
            if first <= last:
                return [
                    point(first + DAY * index) for index in range(min((last - first).days + 1, 3))
                ]
        return []

    return fetch


def continuous(floor: dt.datetime) -> Any:
    """从 ``floor`` 起一直连续到当前的数据。"""
    return dataset((floor, LATEST))


def recorded(fetch: Any) -> tuple[Any, list[tuple[dt.datetime, dt.datetime]]]:
    calls: list[tuple[dt.datetime, dt.datetime]] = []

    async def wrapper(start: dt.datetime, end: dt.datetime) -> list[SimpleNamespace]:
        calls.append((start, end))
        return await fetch(start, end)

    return wrapper, calls


async def depth(fetch: Any, **overrides: Any) -> analysis.HistoryDepthResult:
    options: dict[str, Any] = {
        "earliest": EARLIEST,
        "latest": LATEST,
        "era_step_years": 5,
        "max_calls": 24,
    }
    options.update(overrides)
    return await run_history_depth(fetch, **options)


# 从 1980 起按 5 年回溯到 2026：2025…1995 共 8 个非空纪元，1990 为首个空纪元；
# 锚点纪元 [1995, 2000) 的 60 个月网格上二分走 6 步：1997-06 → 1996-03 → 1995-07
# → 1995-03（命中）→ 1995-01（空）→ 1995-02（空）
ERA_CALLS = 8
BISECT_CALLS = 6
B_STAR = at("1995-03-01T00:00:00+08:00")


def test_history_depth_converges_to_measured_floor() -> None:
    fetch, calls = recorded(continuous(FLOOR))
    steps: list[dict[str, Any]] = []
    result = run(depth(fetch, on_step=steps.append))
    assert result.outcome == "converged" and result.complete and result.approx
    assert result.first_bar == FLOOR
    assert result.earliest_estimate == at("1995-04-01T00:00:00+08:00")
    assert result.calls_used == ERA_CALLS + BISECT_CALLS
    assert len(calls) == len(steps) == len(result.probes) == result.calls_used
    phases = [probe["phase"] for probe in result.probes]
    assert phases.count("era") == ERA_CALLS and phases.count("bisect") == BISECT_CALLS
    # B* 之前的网格窗（1995-01、1995-02）被逐窗实测为空，B* 自身实测有数据
    probed = {start for start, _end in calls}
    assert {at("1995-01-01T00:00:00+08:00"), at("1995-02-01T00:00:00+08:00"), B_STAR} <= probed


def test_history_depth_floor_hit_reports_no_first_bar() -> None:
    result = run(depth(continuous(at("1900-01-01T00:00:00+08:00"))))
    assert result.outcome == "floor_hit" and result.complete
    assert result.first_bar is None and result.earliest_estimate == EARLIEST
    assert result.calls_used == 10  # 全部 10 个纪元都有数据，未测出真实库底


def test_history_depth_no_data_in_search_range() -> None:
    result = run(depth(continuous(at("2027-01-01T00:00:00+08:00"))))
    assert result.outcome == "no_data" and result.first_bar is None
    assert result.earliest_estimate is None and result.calls_used == 1


def test_history_depth_gap_before_present_is_reported_as_no_data() -> None:
    """纪元回溯自新向旧、遇首个空档即停（数据大体连续到当前是前提）：
    旧纪元有数据而新纪元全空的断档形态不会被当作库底，如实报 no_data。"""
    stale = dataset((at("1995-01-05T00:00:00+08:00"), at("1996-06-01T00:00:00+08:00")))
    result = run(depth(stale))
    assert result.outcome == "no_data" and result.first_bar is None


def test_history_depth_not_converged_when_tail_window_is_empty() -> None:
    """锚点纪元有数据但其尾部网格窗全空：连续性假设被打破，报未收敛而不给估计。"""
    gapped = dataset(
        (FLOOR, at("1995-06-01T00:00:00+08:00")),
        (at("2000-01-05T00:00:00+08:00"), LATEST),
    )
    result = run(depth(gapped))
    assert result.outcome == "not_converged" and result.complete
    assert result.first_bar is None and result.earliest_estimate is None
    assert result.probes[-1]["phase"] == "verify"


def test_history_depth_budget_exhausted_in_era_phase() -> None:
    fetch, calls = recorded(continuous(FLOOR))
    result = run(depth(fetch, max_calls=3))
    assert result.outcome == "budget_exhausted" and not result.complete
    assert result.first_bar is None and result.earliest_estimate is None
    assert result.calls_used == 3 == len(calls)


def test_history_depth_budget_exhausted_after_verified_hit() -> None:
    fetch, calls = recorded(continuous(FLOOR))
    result = run(depth(fetch, max_calls=ERA_CALLS + 1))
    assert result.outcome == "budget_exhausted" and not result.complete
    assert result.calls_used == ERA_CALLS + 1 == len(calls)
    # 二分首个探测点（1997-06）命中后被预算打断：候选首根如实保留，但不构成回填建议；
    # 估计值是首个不早于首根的日历边界——首根本身就在边界上
    assert result.first_bar == at("1997-06-01T00:00:00+08:00")
    assert result.earliest_estimate == at("1997-06-01T00:00:00+08:00")


@pytest.mark.parametrize(
    "snap,expected",
    [("month", "1995-04-01"), ("quarter", "1995-04-01"), ("half_year", "1995-07-01")],
)
def test_history_depth_estimate_follows_snap(snap: str, expected: str) -> None:
    result = run(depth(continuous(FLOOR), snap=snap))
    assert result.outcome == "converged" and result.snap == snap
    assert result.first_bar == FLOOR
    assert result.earliest_estimate == at(f"{expected}T00:00:00+08:00")


@pytest.mark.parametrize("max_calls", [1, 2, 5, 12, 24])
def test_history_depth_never_exceeds_its_call_budget(max_calls: int) -> None:
    fetch, calls = recorded(continuous(FLOOR))
    run(depth(fetch, max_calls=max_calls))
    assert len(calls) <= max_calls


def test_history_depth_propagates_api_errors() -> None:
    async def failing(start: dt.datetime, end: dt.datetime) -> list[SimpleNamespace]:
        raise CallError(code="UPSTREAM_TIMEOUT", message="timed out")

    with pytest.raises(CallError):
        run(depth(failing))


def test_read_earliest_bar_reads_head_of_window() -> None:
    result = run(read_earliest_bar(continuous(FLOOR), earliest=EARLIEST, latest=LATEST))
    assert result.outcome == "converged" and result.approx is False
    assert result.first_bar == FLOOR and result.calls_used == 1
    empty = run(
        read_earliest_bar(
            continuous(at("2027-01-01T00:00:00+08:00")), earliest=EARLIEST, latest=LATEST
        )
    )
    assert empty.outcome == "no_data" and empty.first_bar is None


def test_history_depth_does_not_use_partial_page_as_floor() -> None:
    async def fetch(start: dt.datetime, end: dt.datetime) -> Any:
        return analysis.WindowBars([SimpleNamespace(timestamp=start)], partial=True)

    result = asyncio.run(
        run_history_depth(
            fetch,
            earliest=at("2020-01-01T00:00:00+08:00"),
            latest=at("2026-01-01T00:00:00+08:00"),
            era_step_years=5,
        )
    )
    assert result.outcome == "not_converged"
    assert result.first_bar is None and not result.complete
    assert result.probes[0]["partial"] is True
