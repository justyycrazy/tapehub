"""探针分析算法：null 率、序列对比、历史深度搜索与日历工具。

所有算法只作用于传入的数据与 ``WindowFetch`` 异步闭包，不依赖执行器与任何
SDK，便于离线单测；调用预算由闭包调用方控制，预算耗尽抛出 ``BudgetExhausted``。
历史深度的判定纪律见 docs/probes.md。
"""

from __future__ import annotations

import calendar
import datetime as dt
from collections.abc import Callable, Iterable, Sequence
from dataclasses import dataclass, field
from typing import Literal, Protocol, TypedDict, cast, final

# 声明值对齐的日历边界粒度 → 网格步长（月数）
SNAP_STEPS_MONTHS: dict[str, int] = {"month": 1, "quarter": 3, "half_year": 6}
DEFAULT_SNAP = "month"

HistoryOutcome = Literal["converged", "no_data", "floor_hit", "budget_exhausted", "not_converged"]


class BudgetExhausted(Exception):
    """探针调用预算耗尽。"""


class PartialWindow(Exception):
    """上游截断使历史起点无法确定。"""


class BarLike(Protocol):
    @property
    def timestamp(self) -> dt.datetime: ...


@final
class WindowBars(list[BarLike]):
    __hash__ = None

    def __init__(self, values: Iterable[BarLike] = (), *, partial: bool = False) -> None:
        super().__init__(values)
        self.partial = partial


class WindowFetch(Protocol):
    """窗口查询闭包：返回窗口内的 bar（duck typing：需有 ``timestamp`` 属性）。"""

    async def __call__(self, start: dt.datetime, end: dt.datetime) -> Sequence[BarLike]: ...


def null_rates(bars: Sequence[BarLike], fields: Sequence[str]) -> dict[str, float]:
    """逐字段统计 null 占比（空列表返回 0.0，避免除零歧义）。"""
    total = len(bars)
    if total == 0:
        return dict.fromkeys(fields, 0.0)
    return {name: sum(getattr(bar, name, None) is None for bar in bars) / total for name in fields}


@dataclass(frozen=True, slots=True)
class SeriesCompare:
    """两序列按 timestamp 对齐后的价格对比结果。"""

    field: str
    compared: int
    identical: bool
    max_abs_diff: float
    # 首个出现分歧的时间戳（不一致排查的入口，None 表示一致或无重叠）
    first_divergence: dt.datetime | None = None
    # 判定所用绝对容差；max_abs_diff 始终如实记录全部差异的最大幅度
    tolerance: float = 0.0

    @property
    def overlapped(self) -> bool:
        return self.compared > 0

    def as_dict(self) -> dict[str, object]:
        return {
            "field": self.field,
            "compared": self.compared,
            "identical": self.identical,
            "max_abs_diff": self.max_abs_diff,
            "tolerance": self.tolerance,
            "first_divergence": (
                self.first_divergence.isoformat() if self.first_divergence is not None else None
            ),
        }


def compare_price_series(
    a: Sequence[BarLike], b: Sequence[BarLike], field_name: str, *, tolerance: float = 0.0
) -> SeriesCompare:
    """按 timestamp 交集对比指定字段；双方任一为 null 的 bar 不参与对比。

    ``tolerance`` 为绝对容差：差异不超过容差的 bar 不判分歧（``identical``
    保持 True），用于消化跨源小数位精度等表示层差异；``max_abs_diff`` 仍如实
    记录全部差异的最大幅度。
    """
    left = {bar.timestamp: cast(int | float | None, getattr(bar, field_name, None)) for bar in a}
    compared = 0
    identical = True
    max_diff = 0.0
    first_divergence: dt.datetime | None = None
    for bar in b:
        if bar.timestamp not in left:
            continue
        other = left[bar.timestamp]
        value = cast(int | float | None, getattr(bar, field_name, None))
        if other is None or value is None:
            continue
        compared += 1
        diff = abs(other - value)
        max_diff = max(max_diff, diff)
        if diff > tolerance:
            identical = False
            if first_divergence is None:
                first_divergence = bar.timestamp
    return SeriesCompare(
        field=field_name,
        compared=compared,
        identical=identical,
        max_abs_diff=max_diff,
        first_divergence=first_divergence,
        tolerance=tolerance,
    )


@dataclass(slots=True)
class HistoryDepthResult:
    """历史深度探针结果。

    - ``outcome``：收敛 / 无数据 / 触底 / 预算中断 / 未收敛；
    - ``first_bar``：首根**实测**（二分模式 = 验证窗返回首根；全量模式 = 精确最早 bar）；
    - ``earliest_estimate``：首个不早于首根实测的日历边界，仅为收敛中间产物，
      不参与判定；
    - ``approx=False`` 仅全量模式；``complete=False`` 表示预算耗尽提前停止。
    """

    outcome: HistoryOutcome
    earliest_estimate: dt.datetime | None
    first_bar: dt.datetime | None
    approx: bool
    snap: str
    probes: list[dict[str, object]] = field(default_factory=list)
    calls_used: int = 0
    complete: bool = True


def add_months(base: dt.datetime, months: int) -> dt.datetime:
    """从 base 推进 months 个日历月（日 clamp 到目标月末，时刻与时区保留）。"""
    total = base.year * 12 + (base.month - 1) + months
    year, month_zero = divmod(total, 12)
    month = month_zero + 1
    day = min(base.day, calendar.monthrange(year, month)[1])
    return base.replace(year=year, month=month, day=day)


def month_end(value: dt.datetime) -> dt.datetime:
    """value 所在日历月的月末（含当日末 23:59:59.999999）。"""
    return add_months(value.replace(day=1), 1) - dt.timedelta(microseconds=1)


def next_boundary(value: dt.datetime, snap: str = DEFAULT_SNAP) -> dt.datetime:
    """首个 ≥ value 的日历边界（value 恰在边界上时返回 value 本身）。"""
    boundary = value.replace(month=1, day=1, hour=0, minute=0, second=0, microsecond=0)
    step = SNAP_STEPS_MONTHS[snap]
    while boundary < value:
        boundary = add_months(boundary, step)
    return boundary


def grid_points(
    start: dt.datetime, end: dt.datetime, snap: str = DEFAULT_SNAP
) -> list[dt.datetime]:
    """``[start, end)`` 内的日历边界点（升序；start 恰为边界时含 start）。"""
    points: list[dt.datetime] = []
    boundary = next_boundary(start, snap)
    while boundary < end:
        points.append(boundary)
        boundary = add_months(boundary, SNAP_STEPS_MONTHS[snap])
    return points


def era_windows(
    earliest: dt.datetime, latest: dt.datetime, era_step_years: int
) -> list[tuple[dt.datetime, dt.datetime]]:
    """从 earliest 到 latest 按 N 年一档切窗口（末档可能不满），升序。"""
    eras: list[tuple[dt.datetime, dt.datetime]] = []
    year = earliest.year
    while year < latest.year:
        next_year = year + era_step_years
        eras.append(
            (
                earliest.replace(year=year, month=1, day=1),
                earliest.replace(year=next_year, month=1, day=1),
            )
        )
        year = next_year
    if not eras:
        eras.append((earliest, latest))
    return eras


class _ResultCommon(TypedDict):
    approx: bool
    snap: str
    probes: list[dict[str, object]]


def _result(
    outcome: HistoryOutcome,
    estimate: dt.datetime | None,
    first_bar: dt.datetime | None,
    *,
    approx: bool,
    snap: str,
    probes: list[dict[str, object]],
    calls: int,
    complete: bool = True,
) -> HistoryDepthResult:
    return HistoryDepthResult(
        outcome=outcome,
        earliest_estimate=estimate,
        first_bar=first_bar,
        approx=approx,
        snap=snap,
        probes=probes,
        calls_used=calls,
        complete=complete,
    )


async def run_history_depth(
    fetch: WindowFetch,
    *,
    earliest: dt.datetime,
    latest: dt.datetime,
    era_step_years: int = 5,
    max_calls: int = 24,
    snap: str = DEFAULT_SNAP,
    on_step: Callable[[dict[str, object]], None] | None = None,
) -> HistoryDepthResult:
    """纪元回溯 + 日历边界网格二分搜索最早可用窗口。

    1. 按 ``era_step_years`` 年一档自新向旧回溯，扫到第一个**空档**为止；
       最后一个非空档记为锚点；
    2. 在锚点纪元内的日历边界网格上二分（``snap`` 粒度），谓词为「边界起点
       窗口非空」（单调性依赖数据大体连续的假设），收敛到最小非空边界 B*：
       B* 之前全部边界窗逐窗实测无数据，B* 窗口实测有数据；
    3. ``first_bar`` 为 B* 验证窗返回首根，``earliest_estimate`` = 首个 ≥ 首根
       实测的日历边界。

    全部纪元都有数据即**触底**（``floor_hit``）：搜索空间撞墙而非实测库底。
    ``on_step`` 为可选的逐步回调，每轮探测后收到与 ``probes`` 同一条目的引用。
    """
    probes: list[dict[str, object]] = []
    calls = 0

    async def probe(
        start: dt.datetime, end: dt.datetime, phase: str
    ) -> tuple[bool, dt.datetime | None]:
        nonlocal calls
        if calls >= max_calls:
            raise BudgetExhausted()
        calls += 1
        bars = await fetch(start, end)
        entry: dict[str, object] = {
            "phase": phase,
            "start": start.isoformat(),
            "end": end.isoformat(),
            "count": len(bars),
            "partial": bool(getattr(bars, "partial", False)),
        }
        probes.append(entry)
        if on_step is not None:
            on_step(entry)
        if entry["partial"]:
            raise PartialWindow()
        return len(bars) > 0, (bars[0].timestamp if len(bars) else None)

    common: _ResultCommon = {"approx": True, "snap": snap, "probes": probes}

    eras = era_windows(earliest, latest, era_step_years)
    first_empty: dt.datetime | None = None
    anchor: tuple[dt.datetime, dt.datetime] | None = None
    try:
        for era_start, era_end in reversed(eras):
            window = (era_start, min(era_end, latest))
            if (await probe(*window, "era"))[0]:
                anchor = window  # 持续更新：最终为最旧的非空档
            else:
                first_empty = era_start
                break
    except BudgetExhausted:
        return _result("budget_exhausted", None, None, calls=calls, complete=False, **common)
    except PartialWindow:
        return _result("not_converged", None, None, calls=calls, complete=False, **common)

    if anchor is None:
        # 最新档也为空：整个回溯区间无数据
        return _result("no_data", None, None, calls=calls, **common)
    if first_empty is None:
        # 所有档都有数据：最早可用点不晚于 earliest（触底，下限不回填）
        return _result("floor_hit", earliest, None, calls=calls, **common)

    grid = grid_points(anchor[0], anchor[1], snap)
    if not grid:
        # 锚点纪元内无网格点：如实报告未收敛
        return _result("not_converged", None, None, calls=calls, **common)

    step_months = SNAP_STEPS_MONTHS[snap]

    def window_end(boundary: dt.datetime) -> dt.datetime:
        return min(add_months(boundary, step_months), latest)

    # 网格二分：lo=-1 表示 anchor_start 之前全部边界窗已被空档纪元覆盖实测为空；
    # hi 初值取网格末点（锚点纪元实测有数据，连续性假设下尾部窗口非空，未验证）
    lo = -1
    hi = len(grid) - 1
    hi_verified = False
    first_bar: dt.datetime | None = None
    try:
        while hi - lo > 1:
            mid = (lo + hi) // 2
            hit, bar_ts = await probe(grid[mid], window_end(grid[mid]), "bisect")
            if hit:
                hi = mid
                hi_verified = True
                first_bar = bar_ts
            else:
                lo = mid
        if not hi_verified:
            hit, bar_ts = await probe(grid[hi], window_end(grid[hi]), "verify")
            if not hit:
                # 连续性假设被打破（锚点纪元有数据但尾部网格窗全空）：如实报告未收敛
                return _result("not_converged", None, None, calls=calls, **common)
            first_bar = bar_ts
    except PartialWindow:
        return _result("not_converged", None, None, calls=calls, complete=False, **common)
    except BudgetExhausted:
        # 预算中断：已验证非空边界的候选照常产出（约定不回填）
        declared = next_boundary(first_bar, snap) if first_bar is not None else None
        return _result(
            "budget_exhausted", declared, first_bar, calls=calls, complete=False, **common
        )

    # first_bar ∈ [B*, B*+步长) → 估计值 = B*（首根恰在边界）或 B*+步长
    assert first_bar is not None
    return _result("converged", next_boundary(first_bar, snap), first_bar, calls=calls, **common)


async def read_earliest_bar(
    fetch: WindowFetch,
    *,
    earliest: dt.datetime,
    latest: dt.datetime,
    snap: str = DEFAULT_SNAP,
) -> HistoryDepthResult:
    """单次全窗口调用直接读取最早 bar（声明抽验快路径）。

    公共链路按 timestamp 升序分页，``offset=0`` 的首页首根即窗口内最早 bar，
    因此一次调用可得到候选首根；若响应声明 ``partial``，记录该事实并返回
    ``not_converged``，不得把截断页首根当成真实库底。
    """
    bars = list(await fetch(earliest, latest))
    entry: dict[str, object] = {
        "phase": "spot-check",
        "start": earliest.isoformat(),
        "end": latest.isoformat(),
        "count": len(bars),
    }
    entry["partial"] = bool(getattr(bars, "partial", False))
    if entry["partial"]:
        return HistoryDepthResult(
            outcome="not_converged",
            earliest_estimate=None,
            first_bar=None,
            approx=True,
            snap=snap,
            probes=[entry],
            calls_used=1,
            complete=False,
        )
    first_bar = bars[0].timestamp if bars else None
    return HistoryDepthResult(
        outcome="converged" if bars else "no_data",
        earliest_estimate=next_boundary(first_bar, snap) if first_bar else None,
        first_bar=first_bar,
        approx=False,
        snap=snap,
        probes=[entry],
        calls_used=1,
        complete=True,
    )


def history_declaration_compat(declared: dt.datetime | None, first_bar: dt.datetime | None) -> str:
    """history 声明相容性的日历月粒度方向判定：只看 first_bar 实测首根。

    - 相同月 → ``compatible``；
    - 首根月 > 声明月 → ``over_claim``（声明承诺区间内实测无数据，走「复探差异
      处置」：报告并等待人工确认是否回填）；
    - 首根月 < 声明月 → ``under_claim``（保守成立）；
    - 任一输入缺失 → ``unknown``（未声明或未测出首根，不判定）。
    """
    if declared is None or first_bar is None:
        return "unknown"
    declared_month = (declared.year, declared.month)
    first_bar_month = (first_bar.year, first_bar.month)
    if first_bar_month == declared_month:
        return "compatible"
    if first_bar_month > declared_month:
        return "over_claim"
    return "under_claim"
