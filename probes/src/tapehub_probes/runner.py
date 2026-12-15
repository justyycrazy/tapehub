"""探针运行编排：预算、节流、各类型判定与中断处理。

chain case 经 ``TapeHubClient`` 走公共 API，raw / connection 经 ``raw`` 模块在本进程执行；
预算层级、判定语义与中断处置见 docs/probes.md。
"""

from __future__ import annotations

import asyncio
import datetime as dt
import itertools
import logging
import statistics
import time
from collections.abc import AsyncIterator, Awaitable
from dataclasses import dataclass
from typing import SupportsInt, cast, final

from tapehub_probes import analysis
from tapehub_probes.analysis import BudgetExhausted
from tapehub_probes.catalog import HistoryDecl
from tapehub_probes.errors import SectionInterrupted
from tapehub_probes.executor import (
    DEFAULT_PAGE_LIMIT,
    Bar,
    BarsRequest,
    BarsResponse,
    CallError,
    CallTimeout,
    ContractViolation,
    QuoteFrame,
    QuoteRequest,
    StatusFrame,
    StreamEvent,
    TapeHubClient,
    TransportFailure,
    count_non_beijing,
    quote_field_report,
    quote_violations,
)
from tapehub_probes.loader import ChainCase, ConnectionPlan, ProviderPlan, RawPlan
from tapehub_probes.raw import (
    BUDGET_EXHAUSTED_REASON,
    EnvLookup,
    check_local_requires,
    env_reference_name,
    run_connection_case,
    run_raw_case,
)
from tapehub_probes.redact import SecretMasker, redact, truncate
from tapehub_probes.report import (
    CaseResult,
    ProviderResult,
    json_safe,
    make_case,
    sample_bars,
    sample_quote,
    view_payload,
)
from tapehub_probes.schema import (
    BAR_FIELDS,
    BEIJING,
    QUOTE_PRICE_FIELDS,
    CaseKind,
    CaseVerdict,
    ConnectionCaseSpec,
    ProbeFile,
    StreamSpec,
)

logger = logging.getLogger(__name__)

# 子步骤日志里错误文本的展示截断（证据 observation 仍按 300 保留）
_STEP_ERROR_TEXT_LIMIT = 200
# 历史深度每条 case 写入证据的探测记录条数上限
_PROBE_LOG_LIMIT = 80

INTERRUPTED_REASON = "运行被中断，本 case 未执行或未完成"
_COMPAT_TEXT = {
    "over_claim": "over-claim（实测首根晚于声明，需人工确认）",
    "under_claim": "under-claim（保守成立）",
    "compatible": "相容",
    "unknown": "无声明可对照",
}


def _ms(started: float) -> float:
    return round((time.perf_counter() - started) * 1000, 1)


def _observation_int(value: object) -> int:
    return int(cast(str | SupportsInt, value))


def _log_step(kind: str, case_id: str, detail: str, *, level: int = logging.INFO) -> None:
    """case 内子步骤日志行：每次真实调用一行，只含计数 / 耗时 / 异常摘要。"""
    logger.log(level, "  [step     ] %-18s %s %s", kind, case_id, detail)


def _log_life(
    phase: str, kind: str, case_id: str, detail: str = "", *, level: int = logging.INFO
) -> None:
    suffix = f" {detail}" if detail else ""
    logger.log(level, "  [%-9s] %-18s %s%s", phase, kind, case_id, suffix)


def _error_detail(error: dict[str, object]) -> str:
    text = truncate(str(error.get("message", "")), _STEP_ERROR_TEXT_LIMIT)
    return f"{error.get('error_type')}/{error.get('error_code')}: {text}"


@final
class Budget:
    """Provider 文件级调用预算：公共 API 操作与本地 SDK 调用合计领取。"""

    def __init__(self, max_calls: int) -> None:
        self.max_calls = max_calls
        self.public_api_ops = 0
        self.local_sdk_calls = 0
        self.release_calls = 0

    @property
    def used(self) -> int:
        return self.public_api_ops + self.local_sdk_calls

    @property
    def remaining(self) -> int:
        return max(0, self.max_calls - self.used)

    @property
    def exhausted(self) -> bool:
        return self.remaining <= 0

    def take(self, kind: str, count: int = 1) -> bool:
        """一次性领取 ``count`` 次预算：要么全部领取，要么不领，绝不超领。"""
        if count > self.remaining:
            return False
        if kind == "public":
            self.public_api_ops += count
        else:
            self.local_sdk_calls += count
        return True

    def snapshot(self) -> dict[str, object]:
        return {
            "max_calls": self.max_calls,
            "public_api_ops": self.public_api_ops,
            "local_sdk_calls": self.local_sdk_calls,
            "release_calls": self.release_calls,
        }


@final
class Pacer:
    """相邻两次预算化调用之间的最小间隔（可取消）。

    以高精度单调时钟计量，并在醒来后复核到期时刻；原因见 docs/probes.md「预算与节流」。
    """

    def __init__(self, interval_s: float) -> None:
        self.interval_s = interval_s
        self._next_at: float | None = None

    async def wait(self) -> None:
        while self._next_at is not None:
            delay = self._next_at - time.perf_counter()
            if delay <= 0:
                break
            await asyncio.sleep(delay)
        self._next_at = time.perf_counter() + self.interval_s


@dataclass
class RunContext:
    """单 Provider 探针段的共享状态（同时满足 ``raw.LocalContext`` 协议）。"""

    probe: ProbeFile
    plan: ProviderPlan
    client: TapeHubClient
    budget: Budget
    pacer: Pacer
    page_limit: int
    stream: StreamSpec
    masker: SecretMasker
    env_lookup: EnvLookup
    connection_remaining: int
    prerequisites: dict[str, dict[str, bool | None]]

    @property
    def timeout_s(self) -> float:
        return self.probe.pacing.timeout_s

    def lookup_env(self, name: str) -> str | None:
        return self.env_lookup(name)

    async def take_public(self) -> bool:
        if not self.budget.take("public"):
            return False
        await self.pacer.wait()
        return True

    async def take_local(self, count: int = 1) -> bool:
        if not self.budget.take("local", count):
            return False
        await self.pacer.wait()
        return True


def local_env_names(probe: ProbeFile) -> list[str]:
    """收集本地前提及 kwargs 中引用的环境变量名，供所有输出路径登记脱敏。"""
    names: list[str] = []

    def add(name: str) -> None:
        if name not in names:
            names.append(name)

    def collect(value: object) -> None:
        if (name := env_reference_name(value)) is not None:
            add(name)
        elif isinstance(value, dict):
            for item in cast(dict[object, object], value).values():
                collect(item)
        elif isinstance(value, (list, tuple)):
            for item in cast(list[object] | tuple[object, ...], value):
                collect(item)

    for case in (*probe.raw, *probe.connection):
        for name in case.requires.env:
            add(name)
        collect(case.model_dump())
    return names


def _merge_prerequisites(
    target: dict[str, dict[str, bool | None]], status: dict[str, dict[str, bool | None]]
) -> None:
    for group in ("extras", "env"):
        bucket = target.setdefault(group, {})
        for name, value in (status.get(group) or {}).items():
            _ = bucket.setdefault(name, value)


def build_context(
    plan: ProviderPlan, client: TapeHubClient, *, env_lookup: EnvLookup
) -> RunContext:
    probe = plan.probe
    chain = probe.chain
    # 本地凭据值一并登记到脱敏器：raw / connection 的异常文本与样本不得泄露
    local_secrets = [value for name in local_env_names(probe) if (value := env_lookup(name))]
    masker = SecretMasker([*client.masker.secrets, *local_secrets])
    client.masker = masker
    return RunContext(
        probe=probe,
        plan=plan,
        client=client,
        budget=Budget(probe.pacing.max_calls),
        pacer=Pacer(probe.pacing.call_interval_s),
        page_limit=chain.page_limit if chain is not None else DEFAULT_PAGE_LIMIT,
        stream=chain.stream if chain is not None else StreamSpec(),
        masker=masker,
        env_lookup=env_lookup,
        connection_remaining=probe.connection_budget.max_instances,
        prerequisites={"extras": {}, "env": {}},
    )


# ---------------------------------------------------------------------------
# 结果构造
# ---------------------------------------------------------------------------


def _base_result(case: ChainCase, ops: int = 0) -> CaseResult:
    return make_case(
        case.case_id,
        case.kind,
        CaseVerdict.SKIPPED,
        "",
        dims=case.dims(),
        observation={"annotations": list(case.annotations)},
        public_api_ops=ops,
    )


def _update(case: CaseResult, verdict: CaseVerdict, reason: str, **changes: object) -> CaseResult:
    return case.model_copy(update={"verdict": verdict.value, "reason": reason, **changes})


def _budget(case: CaseResult) -> CaseResult:
    return _update(case, CaseVerdict.SKIPPED, BUDGET_EXHAUSTED_REASON)


def _failed(case: CaseResult, reason: str, error: dict[str, object] | None = None) -> CaseResult:
    return _update(
        case, CaseVerdict.FAILED, reason, observation={**case.observation, "error": error}
    )


def _item_identity(
    group: str, item: ChainCase | RawPlan | ConnectionPlan
) -> tuple[str, str, dict[str, str]]:
    """工作项的 (case id, 类型, 维度)，用于未执行与框架异常的结果。"""
    if group == "chain":
        assert isinstance(item, ChainCase)
        return item.case_id, item.kind.value, item.dims()
    assert not isinstance(item, ChainCase)
    spec = item.spec
    dims: dict[str, str] = {"module": spec.module, "purpose": spec.purpose}
    if group == "connection":
        assert isinstance(spec, ConnectionCaseSpec)
        dims["rounds"] = str(spec.rounds)
        dims["concurrent"] = str(spec.concurrent)
    return spec.id, group, dims


@dataclass(slots=True)
class _FetchOutcome:
    response: BarsResponse | None = None
    error: dict[str, object] | None = None
    budget_exhausted: bool = False


async def _timed[T](ctx: RunContext, call: Awaitable[T]) -> T:
    """强制套用探针文件的单次调用超时：不依赖 HTTP 客户端自身的超时配置。"""
    try:
        async with asyncio.timeout(ctx.timeout_s):
            return await call
    except TimeoutError as exc:
        raise CallTimeout(code="TIMEOUT", message="请求超时", masker=ctx.masker) from exc


def _bars_request(
    ctx: RunContext,
    case: ChainCase,
    start: dt.datetime,
    end: dt.datetime,
    *,
    adjust: str | None = None,
    variant: str | None = None,
    limit: int | None = None,
) -> BarsRequest:
    """公共 bars 请求：provider 与 variant 恒显式携带，永不使用 auto。"""
    assert case.interval is not None, "bars case 必须携带 interval"
    return BarsRequest(
        provider=ctx.plan.provider,
        asset_type=case.asset_type,
        instrument=case.instrument,
        interval=case.interval,
        start=start,
        end=end,
        adjust=adjust or case.adjust or "none",
        variant=variant or case.variant,
        limit=limit or ctx.page_limit,
    )


async def fetch_bars(
    ctx: RunContext,
    case: ChainCase,
    start: dt.datetime,
    end: dt.datetime,
    *,
    adjust: str | None = None,
    variant: str | None = None,
) -> _FetchOutcome:
    """领取预算后执行一次公共 bars 调用；返回响应或安全错误表示。"""
    if not await ctx.take_public():
        return _FetchOutcome(budget_exhausted=True)
    request = _bars_request(ctx, case, start, end, adjust=adjust, variant=variant)
    try:
        response = await _timed(ctx, ctx.client.bars(request))
    except CallError as exc:
        return _FetchOutcome(error=exc.observation())
    return _FetchOutcome(response=response)


def _make_fetch(ctx: RunContext, case: ChainCase, counter: dict[str, int]) -> analysis.WindowFetch:
    """分析探针共用的窗口查询闭包：预算耗尽抛 ``BudgetExhausted``，API 失败抛 ``CallError``。"""

    async def fetch(start: dt.datetime, end: dt.datetime) -> analysis.WindowBars:
        if start >= end:
            raise CallError(
                code="INVALID_WINDOW", message="窗口起点必须早于终点", masker=ctx.masker
            )
        if not await ctx.take_public():
            raise BudgetExhausted()
        counter["calls"] += 1
        response = await _timed(ctx, ctx.client.bars(_bars_request(ctx, case, start, end)))
        return analysis.WindowBars(response.data.bars, partial=response.meta.partial)

    return fetch


# ---------------------------------------------------------------------------
# chain case：availability / quote / stream
# ---------------------------------------------------------------------------


def _case_window(case: ChainCase) -> tuple[dt.datetime, dt.datetime]:
    assert case.window_start is not None and case.window_end is not None
    return case.window_start, case.window_end


async def _run_availability(ctx: RunContext, case: ChainCase) -> CaseResult:
    started = time.perf_counter()
    start, end = _case_window(case)
    outcome = await fetch_bars(ctx, case, start, end)
    ops = 0 if outcome.budget_exhausted else 1
    base = _base_result(case, ops).model_copy(update={"duration_ms": _ms(started)})
    if outcome.budget_exhausted:
        return _budget(base)
    if outcome.error is not None:
        _log_step(case.kind.value, case.case_id, _error_detail(outcome.error))
        return _failed(base, f"公共 API 调用失败：{outcome.error['error_code']}", outcome.error)
    assert outcome.response is not None
    bars = outcome.response.data.bars
    rates = analysis.null_rates(bars, list(BAR_FIELDS))
    non_beijing = count_non_beijing([bar.timestamp for bar in bars])
    observation = {
        **base.observation,
        "count": len(bars),
        "first_timestamp": bars[0].timestamp.isoformat() if bars else None,
        "last_timestamp": bars[-1].timestamp.isoformat() if bars else None,
        "partial": outcome.response.meta.partial,
        "limit": outcome.response.meta.limit,
        "source_time": (
            outcome.response.meta.source_time.isoformat()
            if outcome.response.meta.source_time is not None
            else None
        ),
        "received_at": outcome.response.meta.received_at.isoformat(),
        "request_id": outcome.response.meta.request_id,
        "warnings": [
            truncate(redact(text, ctx.masker), 200) for text in outcome.response.warnings[:5]
        ],
        "null_rates": rates,
        "non_beijing_timestamps": non_beijing,
        "declared_history_start": (
            case.declared_history.start.isoformat()
            if case.declared_history is not None and case.declared_history.start is not None
            else None
        ),
        "samples": sample_bars(bars),
    }
    base = base.model_copy(update={"observation": observation})
    if not bars:
        return _update(base, CaseVerdict.FAILED, "声明能力窗口内返回 0 根 bar")
    if case.min_bars is not None and len(bars) < case.min_bars:
        return _update(base, CaseVerdict.FAILED, f"count {len(bars)} < min_bars {case.min_bars}")
    if all(rates.get(name) == 1.0 for name in ("open", "high", "low", "close")):
        return _update(base, CaseVerdict.FAILED, "全部 bar 的 OHLC 价格均为 null")
    all_null = [name for name in case.required_fields if rates.get(name) == 1.0]
    if all_null:
        return _update(
            base, CaseVerdict.FAILED, f"required_fields 在全部 bar 中均为 null：{all_null}"
        )
    if non_beijing:
        return _update(
            base,
            CaseVerdict.SUSPECT,
            f"bars 可用，但 {non_beijing} 根时间戳不是 +08:00 偏移"
            + "（公共契约要求全市场行情时间为北京时间）",
        )
    return _update(base, CaseVerdict.CONFIRMED, "可用性确认")


async def _run_quote(ctx: RunContext, case: ChainCase) -> CaseResult:
    started = time.perf_counter()
    if not await ctx.take_public():
        return _budget(_base_result(case))
    base = _base_result(case, 1)
    request = QuoteRequest(
        provider=ctx.plan.provider,
        asset_type=case.asset_type,
        instrument=case.instrument,
        variant=case.variant,
    )
    try:
        response = await _timed(ctx, ctx.client.quotes(request))
    except CallError as exc:
        error = exc.observation()
        _log_step(case.kind.value, case.case_id, _error_detail(error))
        return _failed(
            base.model_copy(update={"duration_ms": _ms(started)}),
            f"公共 API 调用失败：{error['error_code']}",
            error,
        )
    quote = response.data.quote
    observation = {
        **base.observation,
        "quote": sample_quote(quote),
        **quote_field_report(quote, case.declared_fields),
        "received_at": response.meta.received_at.isoformat(),
        "request_id": response.meta.request_id,
    }
    base = base.model_copy(update={"duration_ms": _ms(started), "observation": observation})
    if not any(getattr(quote, name) is not None for name in QUOTE_PRICE_FIELDS):
        return _update(
            base,
            CaseVerdict.FAILED,
            "快照无可用价格：last_price / bid_price1 / ask_price1 全为 null",
        )
    return _update(base, CaseVerdict.CONFIRMED, "快照可用性确认")


@final
class _StreamFailure(Exception):
    """SSE 验证在某个步骤失败：``step`` 标明建连 / 首状态 / 首 quote / 归属 / 帧。"""

    def __init__(self, step: str, message: str) -> None:
        super().__init__(message)
        self.step = step
        self.message = message


async def _run_stream(ctx: RunContext, case: ChainCase) -> CaseResult:
    """验证 SSE 快照流：建流 → 首业务状态 subscribed → 期限内收到有效 quote → 主动取消并释放。"""
    started = time.perf_counter()
    if not await ctx.take_public():
        return _budget(_base_result(case))
    base = _base_result(case, 1)
    config = ctx.stream
    request = QuoteRequest(
        provider=ctx.plan.provider,
        asset_type=case.asset_type,
        instrument=case.instrument,
        variant=case.variant,
    )
    stream = ctx.client.quote_stream(request, connect_timeout=ctx.timeout_s)
    observation: dict[str, object] = dict(base.observation)
    failure: _StreamFailure | None = None
    error: dict[str, object] | None = None
    events: AsyncIterator[StreamEvent] | None = None
    heartbeats = 0
    try:
        try:
            _ = await stream.__aenter__()
        except CallError as exc:
            error = exc.observation()
            status = f"（HTTP {exc.http_status}）" if exc.http_status is not None else ""
            failure = _StreamFailure("connect", f"SSE 建立失败：{exc.code}{status}：{exc.message}")
        if failure is None:
            observation["http_status"] = stream.status
            events = stream.events()
            step = "status"
            try:
                async with asyncio.timeout(config.first_status_timeout_s):
                    while True:
                        event = await anext(events)
                        if event.event == "heartbeat":
                            heartbeats += 1
                            continue
                        if event.event == "status":
                            assert isinstance(event.payload, StatusFrame)
                            if event.payload.status == "subscribed":
                                break
                        status = getattr(event.payload, "status", None)
                        reason = cast(str | None, getattr(event.payload, "reason", None))
                        safe_reason = truncate(redact(reason, ctx.masker), 200) if reason else ""
                        suffix = f"，reason={safe_reason}" if safe_reason else ""
                        raise _StreamFailure(
                            "status",
                            f"首个业务状态应为 subscribed，实际 {event.event}={status}{suffix}",
                        )
                observation["subscribed_ms"] = _ms(started)
                step = "quote"
                async with asyncio.timeout(config.first_quote_timeout_s):
                    ready = True
                    while True:
                        event = await anext(events)
                        if event.event == "heartbeat":
                            heartbeats += 1
                            continue
                        if event.event == "quote" and ready:
                            break
                        if event.event == "status":
                            assert isinstance(event.payload, StatusFrame)
                            status = event.payload.status
                            if status == "stream_closed":
                                reason = event.payload.reason or "unknown"
                                safe_reason = truncate(redact(reason, ctx.masker), 200)
                                raise _StreamFailure("quote", f"流提前终结，reason={safe_reason}")
                            if status in ("recycling", "upstream_disconnected"):
                                ready = False
                                continue
                            if status == "subscribed" and not ready:
                                ready = True
                                continue
                        raise _StreamFailure(
                            "quote", f"subscribed 之后收到未恢复的 {event.event} 事件而非 quote"
                        )
                observation["first_quote_ms"] = _ms(started)
            except TimeoutError as exc:
                limit = (
                    config.first_status_timeout_s
                    if step == "status"
                    else config.first_quote_timeout_s
                )
                wanted = "首个业务状态 subscribed" if step == "status" else "首个 quote"
                raise _StreamFailure(
                    step, f"{limit:g} 秒内未收到{wanted}（心跳 {heartbeats} 帧）"
                ) from exc
            except StopAsyncIteration as exc:
                raise _StreamFailure(step, "流在验证完成前被服务端结束（EOF）") from exc
            except CallError as exc:
                error = exc.observation()
                if isinstance(exc, ContractViolation):
                    step, message = "frame", f"SSE 帧不符合公共契约：{exc.message}"
                elif isinstance(exc, CallTimeout):
                    step, message = "timeout", f"SSE 调用超时：{exc.message}"
                elif isinstance(exc, TransportFailure):
                    step, message = "transport", f"SSE 传输失败：{exc.message}"
                else:
                    step, message = "call", f"SSE 调用失败（{exc.code}）：{exc.message}"
                raise _StreamFailure(step, message) from exc
            assert isinstance(event.payload, QuoteFrame)
            frame = event.payload
            violations = quote_violations(
                request,
                provider=frame.provider,
                variant=frame.variant,
                instrument=frame.instrument,
                asset_type=frame.asset_type,
            )
            if violations:
                raise _StreamFailure("attribution", "quote 帧归属不符：" + "；".join(violations))
            observation["quote"] = sample_quote(frame.quote)
            observation.update(quote_field_report(frame.quote, case.declared_fields))
    except _StreamFailure as exc:
        failure = exc
    finally:
        # 步骤 5：主动取消并释放连接（取消路径同样执行）
        if events is not None:
            await events.aclose()
        await stream.__aexit__(None, None, None)
        observation["released"] = stream.released and stream.release_error is None
        if stream.release_error:
            observation["release_error"] = stream.release_error
    observation["heartbeats"] = heartbeats
    base = base.model_copy(update={"duration_ms": _ms(started), "observation": observation})
    if failure is not None:
        return _failed(
            base,
            f"SSE 流验证失败（{failure.step}）：{failure.message}",
            error,
        )
    if not observation["released"]:
        return _failed(base, "SSE 流验证失败（release）：连接释放失败")
    return _update(base, CaseVerdict.CONFIRMED, "SSE 流可用：subscribed → 首 quote → 已主动释放")


# ---------------------------------------------------------------------------
# chain case：分析探针
# ---------------------------------------------------------------------------


async def _run_adjust_diff(ctx: RunContext, case: ChainCase) -> CaseResult:
    started = time.perf_counter()
    base = _base_result(case)
    series: dict[str, list[Bar]] = {}
    ops = 0
    start, end = _case_window(case)
    for label, adjust in (("baseline", case.adjust), ("compared", case.compared_adjust)):
        assert adjust is not None
        outcome = await fetch_bars(ctx, case, start, end, adjust=adjust)
        if outcome.budget_exhausted:
            return _budget(
                base.model_copy(update={"public_api_ops": ops, "duration_ms": _ms(started)})
            )
        ops += 1
        if outcome.error is not None:
            _log_step(case.kind.value, case.case_id, _error_detail(outcome.error))
            return _failed(
                base.model_copy(update={"public_api_ops": ops, "duration_ms": _ms(started)}),
                f"{label}（adjust={adjust}）抓取失败：{outcome.error['error_code']}",
                outcome.error,
            )
        assert outcome.response is not None
        series[label] = list(outcome.response.data.bars)
        _log_step(case.kind.value, case.case_id, f"{label}({adjust}) → {len(series[label])} bars")
    fields = case.compare_fields or ("close",)
    compares = [
        analysis.compare_price_series(series["baseline"], series["compared"], name)
        for name in fields
    ]
    observation = {
        **base.observation,
        "baseline_adjust": case.adjust,
        "compared_adjust": case.compared_adjust,
        "baseline_count": len(series["baseline"]),
        "compared_count": len(series["compared"]),
        "compares": [item.as_dict() for item in compares],
    }
    base = base.model_copy(
        update={"public_api_ops": ops, "duration_ms": _ms(started), "observation": observation}
    )
    if any(not item.overlapped for item in compares):
        return _update(
            base, CaseVerdict.SUSPECT, "无可对比的重叠时间戳（双方均为非 null 的 bar 数为 0）"
        )
    if all(item.identical for item in compares):
        return _update(base, CaseVerdict.SUSPECT, "adjust_no_op_suspect：复权序列与不复权完全一致")
    return _update(base, CaseVerdict.CONFIRMED, "复权生效：复权序列与不复权存在差异")


def expected_start(
    declared: HistoryDecl | None, today: dt.date
) -> tuple[dt.datetime | None, str | None]:
    """由目录声明推出的「预期最早可查点」及其类型：``start`` 或滚动保留天数。"""
    if declared is None:
        return None, None
    if declared.start is not None:
        return declared.start.astimezone(BEIJING), "start"
    if declared.retention_days is not None:
        anchor = today - dt.timedelta(days=declared.retention_days)
        return dt.datetime(anchor.year, anchor.month, anchor.day, tzinfo=BEIJING), "retention_days"
    return None, None


def _history_observation(
    result: analysis.HistoryDepthResult,
    *,
    path: str,
    common: dict[str, object],
    expected: dt.datetime | None,
) -> dict[str, object]:
    return {
        **common,
        "outcome": result.outcome,
        "path": path,
        "first_bar": result.first_bar.isoformat() if result.first_bar else None,
        "earliest_estimate": (
            result.earliest_estimate.isoformat() if result.earliest_estimate else None
        ),
        "declaration_compat": analysis.history_declaration_compat(expected, result.first_bar),
        "approx": result.approx,
        "snap": result.snap,
        "calls_used": result.calls_used,
        "complete": result.complete,
        "probes": result.probes[:_PROBE_LOG_LIMIT],
    }


def history_reason(result: analysis.HistoryDepthResult, expected: dt.datetime | None) -> str:
    """历史深度的中文结论；触底 / 预算耗尽 / 未收敛一律不给回填建议。"""
    if result.outcome == "floor_hit":
        return "触底：搜索区间内全部纪元有数据，未测出真实库底；下轮调低 earliest 重探，不回填"
    if result.outcome == "no_data":
        return "搜索区间内无数据"
    if result.outcome == "not_converged":
        return "未收敛：锚点纪元有数据但尾部网格窗为空或无网格点；不形成回填建议"
    if result.outcome == "budget_exhausted":
        return f"子预算耗尽，搜索提前停止（已用 {result.calls_used} 次）；不形成回填建议"
    compat = analysis.history_declaration_compat(expected, result.first_bar)
    if compat == "over_claim":
        first_bar = result.first_bar.isoformat() if result.first_bar else "—"
        declared = expected.isoformat() if expected else "—"
        return (
            f"声明 over-claim：实测首根 {first_bar} 晚于声明 {declared}；"
            "按复探差异处置，仅报告并等待人工确认，不自动回填"
        )
    first_bar = result.first_bar.isoformat() if result.first_bar else "—"
    return f"实测首根 {first_bar}；声明复核：{_COMPAT_TEXT[compat]}（信息性，探针不自动回填）"


async def _run_history_depth(ctx: RunContext, case: ChainCase) -> CaseResult:
    started = time.perf_counter()
    base = _base_result(case)
    today = dt.datetime.now(BEIJING).date()
    earliest, window_end = _case_window(case)
    latest = min(window_end, dt.datetime.now(BEIJING))
    declared = case.declared_history
    if declared is not None and declared.end is not None:
        latest = min(latest, declared.end)
    expected, declared_kind = expected_start(declared, today)
    common: dict[str, object] = {
        "declared_start": expected.isoformat() if expected else None,
        "declared_kind": declared_kind,
        "declared_retention_days": declared.retention_days if declared else None,
        "declared_end": declared.end.isoformat() if declared and declared.end else None,
        "earliest": earliest.isoformat(),
        "latest": latest.isoformat(),
        "sub_budget": case.expected_calls,
    }
    if earliest >= latest:
        observation = {
            **base.observation,
            **common,
            "outcome": "no_search_space",
            "first_bar": None,
        }
        return _update(
            base.model_copy(update={"duration_ms": _ms(started), "observation": observation}),
            CaseVerdict.OBSERVE,
            "搜索区间为空（earliest 不早于 latest），未探测",
        )
    counter = {"calls": 0}
    fetch = _make_fetch(ctx, case, counter)
    step_no = 0

    def on_step(entry: dict[str, object]) -> None:
        nonlocal step_no
        step_no += 1
        _log_step(
            case.kind.value,
            case.case_id,
            f"{entry['phase']}#{step_no} [{entry['start']}, {entry['end']}] "
            + f"count={entry['count']}（预算 {ctx.budget.used}/{ctx.budget.max_calls}）",
        )

    spot_note: str | None = None
    spot_probes: list[dict[str, object]] = []
    try:
        if expected is not None and earliest <= expected:
            spot = await analysis.read_earliest_bar(
                fetch,
                earliest=earliest,
                latest=analysis.month_end(expected),
                snap=case.snap,
            )
            spot_probes = list(spot.probes)
            if spot.first_bar is not None:
                compat = analysis.history_declaration_compat(expected, spot.first_bar)
                if compat in ("compatible", "under_claim"):
                    observation = _history_observation(
                        spot, path="spot-check", common=common, expected=expected
                    )
                    kind_text = "起点" if declared_kind == "start" else "滚动保留"
                    label = (
                        "相容" if compat == "compatible" else "under-claim（声明是保守上界，成立）"
                    )
                    return _update(
                        base.model_copy(
                            update={
                                "public_api_ops": counter["calls"],
                                "duration_ms": _ms(started),
                                "observation": observation,
                            }
                        ),
                        CaseVerdict.OBSERVE,
                        f"声明抽验通过（{counter['calls']} 次调用）：实测首根 "
                        + f"{spot.first_bar.isoformat()}，与{kind_text}声明 {expected.isoformat()} "
                        + f"对比为 {label}；探针不自动回填",
                    )
            spot_note = "声明抽验未通过（over-claim 或窗口内无数据），已降级为纪元回溯 + 二分搜索"
        result = await analysis.run_history_depth(
            fetch,
            earliest=earliest,
            latest=latest,
            era_step_years=case.era_step_years,
            max_calls=case.expected_calls - counter["calls"],
            snap=case.snap,
            on_step=on_step,
        )
        result.probes[:0] = spot_probes
        result.calls_used = counter["calls"]
    except BudgetExhausted:
        return _budget(
            base.model_copy(
                update={"public_api_ops": counter["calls"], "duration_ms": _ms(started)}
            )
        )
    except CallError as exc:
        error = exc.observation()
        _log_step(case.kind.value, case.case_id, _error_detail(error))
        return _failed(
            base.model_copy(
                update={"public_api_ops": counter["calls"], "duration_ms": _ms(started)}
            ),
            f"公共 API 调用失败：{error['error_code']}",
            error,
        )
    observation = _history_observation(result, path="bisect", common=common, expected=expected)
    if spot_note:
        observation["spot_check"] = spot_note
    base = base.model_copy(
        update={
            "public_api_ops": counter["calls"],
            "duration_ms": _ms(started),
            "observation": observation,
        }
    )
    if result.outcome == "budget_exhausted" and ctx.budget.exhausted:
        return _budget(base)
    return _update(base, CaseVerdict.OBSERVE, history_reason(result, expected))


async def _run_limit_truncation(ctx: RunContext, case: ChainCase) -> CaseResult:
    started = time.perf_counter()
    if not await ctx.take_public():
        return _budget(_base_result(case))
    base = _base_result(case, 1)
    assert case.window_start is not None and case.window_end is not None
    limit = case.request_limit or ctx.page_limit
    request = _bars_request(ctx, case, case.window_start, case.window_end, limit=limit)
    try:
        response = await _timed(ctx, ctx.client.bars(request))
    except CallError as exc:
        details = exc.details or {}
        if exc.kind == "api" and exc.http_status == 422 and details.get("param") == "limit":
            # 目标 TapeHub 的公共 limit 上限低于请求值：这是公共链路的事实，不是失败
            observation = {
                **base.observation,
                "request_limit": limit,
                "limit_rejected": True,
                "error": exc.observation(),
            }
            return _update(
                base.model_copy(update={"duration_ms": _ms(started), "observation": observation}),
                CaseVerdict.OBSERVE,
                "目标 TapeHub 拒绝了请求的 limit（公共上限更低）；调低 request_limit 后重跑",
            )
        error = exc.observation()
        _log_step(case.kind.value, case.case_id, _error_detail(error))
        return _failed(
            base.model_copy(update={"duration_ms": _ms(started)}),
            f"公共 API 调用失败：{error['error_code']}",
            error,
        )
    bars = response.data.bars
    first = bars[0].timestamp if bars else None
    last = bars[-1].timestamp if bars else None
    observation = {
        **base.observation,
        "request_limit": limit,
        "limit_rejected": False,
        "limit": response.meta.limit,
        "count": len(bars),
        "partial": response.meta.partial,
        "window_start": case.window_start.isoformat(),
        "window_end": case.window_end.isoformat(),
        "first_timestamp": first.isoformat() if first else None,
        "last_timestamp": last.isoformat() if last else None,
        "count_equals_limit": len(bars) == response.meta.limit,
        "starts_after_window_start": first is not None and first > case.window_start,
        "ends_before_window_end": last is not None and last < case.window_end,
        "samples": sample_bars(bars),
        "note": "只描述公共链路的 count / partial / 窗口覆盖；count 受公共分页约束，"
        + "不能据此反推上游单次请求上限",
    }
    base = base.model_copy(update={"duration_ms": _ms(started), "observation": observation})
    if case.expect_partial is None:
        return _update(
            base, CaseVerdict.OBSERVE, "仅观察公共链路的截断行为（未设置 expect_partial）"
        )
    if response.meta.partial == case.expect_partial:
        return _update(
            base,
            CaseVerdict.CONFIRMED,
            f"公共链路 partial={case.expect_partial}，与预期一致",
        )
    return _update(
        base,
        CaseVerdict.SUSPECT,
        f"公共链路 partial={response.meta.partial}，"
        + f"与预期 expect_partial={case.expect_partial} 不符",
    )


async def _run_variant_consistency(ctx: RunContext, case: ChainCase) -> CaseResult:
    """跨 variant 一致性：同一查询在全部声明 variant 下的序列应当一致。"""
    started = time.perf_counter()
    base = _base_result(case)
    assert case.variants, "variant_consistency case 必须携带全部声明 variant"
    fields = case.compare_fields or ("close",)
    series: dict[str, list[Bar]] = {}
    ops = 0
    incomplete = False
    start, end = _case_window(case)
    for variant in case.variants:
        outcome = await fetch_bars(ctx, case, start, end, variant=variant)
        if outcome.budget_exhausted:
            incomplete = True
            _log_step(
                case.kind.value,
                case.case_id,
                f"variant={variant} → 预算耗尽",
                level=logging.DEBUG,
            )
            break
        ops += 1
        if outcome.error is not None:
            _log_step(
                case.kind.value, case.case_id, f"variant={variant} → {_error_detail(outcome.error)}"
            )
            return _failed(
                base.model_copy(update={"public_api_ops": ops, "duration_ms": _ms(started)}),
                f"variant {variant} 抓取失败：{outcome.error['error_code']}",
                outcome.error,
            )
        assert outcome.response is not None
        series[variant] = list(outcome.response.data.bars)
        _log_step(
            case.kind.value,
            case.case_id,
            f"variant={variant} → {len(series[variant])} bars",
        )
    if len(series) < 2:
        if incomplete and ctx.budget.exhausted:
            return _budget(
                base.model_copy(update={"public_api_ops": ops, "duration_ms": _ms(started)})
            )
        return _update(
            base.model_copy(update={"public_api_ops": ops, "duration_ms": _ms(started)}),
            CaseVerdict.SKIPPED,
            "不足两个 variant 返回数据，无从对比",
        )
    comparisons: list[dict[str, object]] = []
    for left, right in itertools.combinations(series, 2):
        for name in fields:
            item = analysis.compare_price_series(
                series[left], series[right], name, tolerance=case.tolerance
            ).as_dict()
            item["a"] = left
            item["b"] = right
            comparisons.append(item)
    per_variant = {
        name: {
            "count": len(bars),
            "first": bars[0].timestamp.isoformat() if bars else None,
            "last": bars[-1].timestamp.isoformat() if bars else None,
        }
        for name, bars in series.items()
    }
    observation = {
        **base.observation,
        "variants": per_variant,
        "fields": list(fields),
        "comparisons": comparisons,
        "incomplete": incomplete,
    }
    base = base.model_copy(
        update={"public_api_ops": ops, "duration_ms": _ms(started), "observation": observation}
    )
    if incomplete and ctx.budget.exhausted:
        return _budget(base)
    mismatched = [item for item in comparisons if not item["identical"]]
    no_overlap = [item for item in comparisons if item["compared"] == 0]
    if mismatched or no_overlap or incomplete:
        details: list[str] = []
        for item in mismatched:
            details.append(
                f"{item['a']} vs {item['b']} [{item['field']}] "
                + f"max_diff={cast(float, item['max_abs_diff']):.4g} "
                + f"first_at={item['first_divergence']}"
            )
        if no_overlap:
            details.append("部分 variant 对之间没有重叠的非 null 时间戳")
        if incomplete:
            details.append("预算耗尽导致未取齐全部 variant")
        return _update(base, CaseVerdict.SUSPECT, "跨 variant 不一致：" + "；".join(details))
    recorded = [
        cast(float, item["max_abs_diff"])
        for item in comparisons
        if cast(float, item["max_abs_diff"]) > 0
    ]
    if recorded:
        return _update(
            base,
            CaseVerdict.CONFIRMED,
            f"全部声明 variant 在容差 {case.tolerance:g} 内一致"
            + f"（记录到的最大差异 {max(recorded):.4g}）",
        )
    return _update(base, CaseVerdict.CONFIRMED, "全部声明 variant 对同一查询返回一致序列")


def _latency_observation(
    ctx: RunContext,
    case: ChainCase,
    timings: list[float],
    *,
    attempted: int,
    complete: bool,
) -> dict[str, object]:
    stats: dict[str, object] = {
        "mean_ms": None,
        "min_ms": None,
        "median_ms": None,
        "max_ms": None,
    }
    if timings:
        stats = {
            "mean_ms": round(statistics.fmean(timings), 3),
            "min_ms": min(timings),
            "median_ms": round(statistics.median(timings), 3),
            "max_ms": max(timings),
        }
    return {
        "annotations": list(case.annotations),
        "data_type": case.latency_data_type,
        "requested_calls": case.repeat,
        "attempted_calls": attempted,
        "successful_calls": len(timings),
        "complete": complete,
        "call_interval_s": ctx.probe.pacing.call_interval_s,
        "timings_ms": timings,
        "stats": stats,
        "timing_scope": "公共 API 调用与响应契约校验，不含 call_interval_s 限速等待",
    }


async def _run_latency(ctx: RunContext, case: ChainCase) -> CaseResult:
    """对同一公共请求顺序执行 N 次；限速等待不计入单次调用耗时。"""
    started = time.perf_counter()
    timings: list[float] = []
    for index in range(case.repeat):
        if not await ctx.take_public():
            observation = _latency_observation(ctx, case, timings, attempted=index, complete=False)
            return _budget(
                _base_result(case, index).model_copy(
                    update={"duration_ms": _ms(started), "observation": observation}
                )
            )
        call_started = time.perf_counter()
        try:
            if case.latency_data_type == "bars":
                assert case.window_start is not None and case.window_end is not None
                _ = await _timed(
                    ctx,
                    ctx.client.bars(_bars_request(ctx, case, case.window_start, case.window_end)),
                )
            else:
                _ = await _timed(
                    ctx,
                    ctx.client.quotes(
                        QuoteRequest(
                            provider=ctx.plan.provider,
                            asset_type=case.asset_type,
                            instrument=case.instrument,
                            variant=case.variant,
                        )
                    ),
                )
        except CallError as exc:
            error = exc.observation()
            _log_step(case.kind.value, case.case_id, _error_detail(error))
            observation = _latency_observation(
                ctx, case, timings, attempted=index + 1, complete=False
            )
            return _failed(
                _base_result(case, index + 1).model_copy(
                    update={"duration_ms": _ms(started), "observation": observation}
                ),
                f"第 {index + 1} 次公共 API 调用失败：{error['error_code']}",
                error,
            )
        elapsed = _ms(call_started)
        timings.append(elapsed)
        _log_step(case.kind.value, case.case_id, f"request#{index + 1} → {elapsed:.1f} ms")

    observation = _latency_observation(ctx, case, timings, attempted=case.repeat, complete=True)
    stats = cast(dict[str, float], observation["stats"])
    return _update(
        _base_result(case, case.repeat).model_copy(
            update={"duration_ms": _ms(started), "observation": observation}
        ),
        CaseVerdict.OBSERVE,
        f"完成 {case.repeat} 次 {case.latency_data_type} 调用："
        + f"平均 {stats['mean_ms']:.3f} ms，最大 {stats['max_ms']:.1f} ms"
        + f"（限速间隔 {ctx.probe.pacing.call_interval_s:g}s，不含限速等待）",
    )


# ---------------------------------------------------------------------------
# 本地 case：raw / connection
# ---------------------------------------------------------------------------


def _local_plan_skipped(
    group: str,
    item: RawPlan | ConnectionPlan,
    reason: str,
    status: dict[str, dict[str, bool | None]] | None = None,
) -> CaseResult:
    case_id, _kind, dims = _item_identity(group, item)
    observation: dict[str, object] = {}
    if status is not None:
        observation["prerequisites"] = status
    return make_case(
        case_id,
        CaseKind.RAW if group == "raw" else CaseKind.CONNECTION,
        CaseVerdict.SKIPPED,
        reason,
        dims=dims,
        observation=observation,
    )


async def _run_local(ctx: RunContext, group: str, item: RawPlan | ConnectionPlan) -> CaseResult:
    spec = item.spec
    status, missing = check_local_requires(
        spec.requires, lookup_env=ctx.env_lookup, probe_modules=True
    )
    _merge_prerequisites(ctx.prerequisites, status)
    if missing:
        return _local_plan_skipped(group, item, f"本地执行前提缺失：{', '.join(missing)}", status)
    if ctx.budget.exhausted:
        return _local_plan_skipped(group, item, BUDGET_EXHAUSTED_REASON, status)
    if group == "connection":
        assert isinstance(item, ConnectionPlan)
        if ctx.connection_remaining <= 0:
            return _local_plan_skipped(
                group,
                item,
                "connection 子预算耗尽"
                + f"（max_instances={ctx.probe.connection_budget.max_instances}）",
                status,
            )
        result = await run_connection_case(
            ctx, item.spec, remaining_instances=ctx.connection_remaining
        )
        ctx.connection_remaining -= _observation_int(result.observation.get("attempted", 0))
        ctx.budget.release_calls += _observation_int(
            result.observation.get("closed", 0)
        ) + _observation_int(result.observation.get("released_after_failure", 0))
    else:
        assert isinstance(item, RawPlan)
        result = await run_raw_case(ctx, item.spec)
        if result.observation.get("closed") is True:
            ctx.budget.release_calls += 1
    return result.model_copy(
        update={"observation": {**result.observation, "prerequisites": status}}
    )


# ---------------------------------------------------------------------------
# 段运行与 dry-run
# ---------------------------------------------------------------------------


WorkItem = tuple[str, ChainCase | RawPlan | ConnectionPlan]


def _work_items(plan: ProviderPlan) -> list[WorkItem]:
    """执行顺序：chain case → raw → connection（按 Provider 文件内的声明顺序）。"""
    items: list[WorkItem] = [("chain", case) for case in plan.chain_cases]
    items.extend(("raw", item) for item in plan.raw_cases)
    items.extend(("connection", item) for item in plan.connection_cases)
    return items


async def _run_chain(ctx: RunContext, case: ChainCase) -> CaseResult:
    if case.skipped:
        assert case.skip_reason is not None
        return _update(_base_result(case), CaseVerdict.SKIPPED, case.skip_reason)
    if ctx.budget.exhausted:
        return _budget(_base_result(case))
    handler = {
        CaseKind.AVAILABILITY: _run_availability,
        CaseKind.QUOTE: _run_quote,
        CaseKind.STREAM: _run_stream,
        CaseKind.ADJUST_DIFF: _run_adjust_diff,
        CaseKind.HISTORY_DEPTH: _run_history_depth,
        CaseKind.LIMIT_TRUNCATION: _run_limit_truncation,
        CaseKind.VARIANT_CONSISTENCY: _run_variant_consistency,
        CaseKind.LATENCY: _run_latency,
    }[case.kind]
    return await handler(ctx, case)


async def _run_item(
    ctx: RunContext, group: str, item: ChainCase | RawPlan | ConnectionPlan
) -> CaseResult:
    if group == "chain":
        assert isinstance(item, ChainCase)
        return await _run_chain(ctx, item)
    assert not isinstance(item, ChainCase)
    return await _run_local(ctx, group, item)


def _provider_result(
    ctx: RunContext, started_at: dt.datetime, results: list[CaseResult], aborted: str | None
) -> ProviderResult:
    view = ctx.plan.view
    budget = ctx.budget.snapshot()
    budget["connection_instances"] = (
        ctx.probe.connection_budget.max_instances - ctx.connection_remaining
    )
    budget["connection_max_instances"] = ctx.probe.connection_budget.max_instances
    return ProviderResult(
        provider=ctx.plan.provider,
        started_at=started_at,
        finished_at=dt.datetime.now(BEIJING),
        catalog_present=view is not None,
        catalog_enabled=view.enabled if view is not None else None,
        catalog_runtime_status=view.runtime_status if view is not None else None,
        catalog_contract_status=view.contract_status if view is not None else None,
        catalog_view=view_payload(view),
        chain_skip_reason=ctx.plan.chain_skip_reason,
        aborted=aborted,
        notes=ctx.probe.notes,
        warnings=list(ctx.plan.warnings),
        local_prerequisites=cast(dict[str, object], json_safe(ctx.prerequisites)),
        budget=budget,
        cases=results,
    )


async def run_provider_probe(ctx: RunContext) -> ProviderResult:
    """执行一个 Provider 的完整探针段；被中断时抛 ``SectionInterrupted``（携带部分结果）。"""
    started_at = dt.datetime.now(BEIJING)
    items = _work_items(ctx.plan)
    results: list[CaseResult] = []
    try:
        for group, item in items:
            case_id, kind, _dims = _item_identity(group, item)
            _log_life("RUN", kind, case_id)
            try:
                result = await _run_item(ctx, group, item)
            except CallError as exc:
                case_id, kind, dims = _item_identity(group, item)
                result = make_case(
                    case_id,
                    kind,
                    CaseVerdict.FAILED,
                    f"调用失败：{exc.code}",
                    dims=dims,
                    observation={"error": exc.observation()},
                )
            except Exception as exc:  # noqa: BLE001 - 单个 case 的框架异常只计入该 case
                result = _framework_error(group, item, exc, ctx.masker)
            results.append(result)
            level = logging.ERROR if result.is_failed else logging.INFO
            _log_life(
                result.verdict, kind, case_id, _progress_detail(result, ctx.budget), level=level
            )
            if result.is_failed:
                logger.error("  [failed   ] %s: %s", case_id, result.reason)
    except asyncio.CancelledError:
        # 停止领取新调用：尚未拿到结果的 case（含被打断的那一条）一律记 skipped
        for group, item in items[len(results) :]:
            case_id, kind, dims = _item_identity(group, item)
            results.append(
                make_case(case_id, kind, CaseVerdict.SKIPPED, INTERRUPTED_REASON, dims=dims)
            )
        raise SectionInterrupted(
            _provider_result(ctx, started_at, results, "interrupted")
        ) from None
    return _provider_result(ctx, started_at, results, None)


def _progress_detail(result: CaseResult, budget: Budget) -> str:
    seconds = (result.duration_ms or 0) / 1000
    return (
        f"(公共 {result.public_api_ops} / 本地 {result.local_sdk_calls} 调，{seconds:.1f}s，"
        f"预算 {budget.used}/{budget.max_calls})"
    )


def _framework_error(
    group: str, item: ChainCase | RawPlan | ConnectionPlan, exc: BaseException, masker: SecretMasker
) -> CaseResult:
    """单个 case 的框架异常：记为 failed（PROBE_ERROR），不拖垮整段。"""
    case_id, kind, dims = _item_identity(group, item)
    detail = truncate(redact(f"{type(exc).__name__}: {exc}", masker), 300)
    logger.error("case %s 执行异常：%s", case_id, detail)
    return make_case(
        case_id,
        kind,
        CaseVerdict.FAILED,
        f"探针执行异常：{detail}",
        dims=dims,
        observation={
            "error": {"error_type": "probe", "error_code": "PROBE_ERROR", "message": detail}
        },
    )


def dry_run_result(plan: ProviderPlan, *, env_lookup: EnvLookup | None = None) -> ProviderResult:
    """dry-run：只展开计划，零网络、零 SDK 导入、不调用 /health。"""
    now = dt.datetime.now(BEIJING)
    probe = plan.probe
    view = plan.view
    results: list[CaseResult] = []
    for case in plan.chain_cases:
        reason = f"dry-run：计划最多 {case.expected_calls} 次公共 API 操作"
        if case.skipped:
            assert case.skip_reason is not None
            reason += f"；将跳过：{case.skip_reason}"
        results.append(
            make_case(
                case.case_id,
                case.kind,
                CaseVerdict.SKIPPED,
                reason,
                dims=case.dims(),
                observation={
                    "planned_public_api_ops": case.expected_calls,
                    "would_skip": case.skipped,
                    "annotations": list(case.annotations),
                },
            )
        )
    prerequisites: dict[str, dict[str, bool | None]] = {"extras": {}, "env": {}}

    def _no_env(_name: str) -> None:
        return None

    lookup = env_lookup or _no_env
    for group, item in (
        *[("raw", entry) for entry in plan.raw_cases],
        *[("connection", entry) for entry in plan.connection_cases],
    ):
        status, missing = check_local_requires(
            item.spec.requires, lookup_env=lookup, probe_modules=False
        )
        _merge_prerequisites(prerequisites, status)
        reason = f"dry-run：计划 {item.expected_calls} 次本地 SDK 调用"
        if group == "connection":
            assert isinstance(item, ConnectionPlan)
            reason += f"（{item.instances} 个客户端实例）"
        if missing:
            reason += f"；将跳过：本地执行前提缺失 {', '.join(missing)}"
        case_id, kind, dims = _item_identity(group, item)
        results.append(
            make_case(
                case_id,
                kind,
                CaseVerdict.SKIPPED,
                reason,
                dims=dims,
                observation={
                    "planned_local_sdk_calls": item.expected_calls,
                    "prerequisites": status,
                },
            )
        )
    budget: dict[str, object] = {
        "max_calls": probe.pacing.max_calls,
        "public_api_ops": 0,
        "local_sdk_calls": 0,
        "release_calls": 0,
        "planned_public_api_ops": plan.planned_public_api_ops(),
        "planned_local_sdk_calls": plan.planned_local_sdk_calls(),
        "connection_max_instances": probe.connection_budget.max_instances,
        "connection_instances": 0,
        "planned_instances": plan.planned_instances(),
    }
    return ProviderResult(
        provider=plan.provider,
        started_at=now,
        finished_at=now,
        catalog_present=view is not None,
        catalog_enabled=view.enabled if view is not None else None,
        catalog_runtime_status=view.runtime_status if view is not None else None,
        catalog_contract_status=view.contract_status if view is not None else None,
        catalog_view=view_payload(view),
        chain_skip_reason=plan.chain_skip_reason,
        notes=probe.notes,
        warnings=list(plan.warnings),
        local_prerequisites=dict(prerequisites),
        budget=budget,
        cases=results,
    )
