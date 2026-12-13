"""探针文件加载、合法性校验与 chain case 展开。

展开只做静态计算：不访问网络、不导入任何 SDK、不读取环境；以目标服务的能力目录
（在线响应或离线快照）为唯一依据。探针文件格式、展开规则与目录粒度见 docs/probes.md。
"""

from __future__ import annotations

import dataclasses
import datetime as dt
import logging
from collections.abc import Callable
from dataclasses import dataclass, replace
from pathlib import Path
from typing import TypedDict, cast

import yaml
from pydantic import ValidationError

from tapehub_probes.catalog import Capability, HistoryDecl, ProviderView
from tapehub_probes.errors import ConfigError, format_validation_error
from tapehub_probes.schema import (
    BEIJING,
    AdjustDiffSpec,
    AssetType,
    CaseKind,
    ConnectionCaseSpec,
    HistoryDepthSpec,
    Instrument,
    LatencySpec,
    LimitTruncationSpec,
    ProbeFile,
    RawCaseSpec,
    TargetRef,
    TargetSpec,
    VariantConsistencySpec,
    parse_instrument,
    resolve_target,
    span_back,
)

logger = logging.getLogger(__name__)

# 目标到期临期告警窗口（天）：进入窗口即告警提示按轮换流程策划换码
EXPIRY_WARN_DAYS = 30


class _StrictLoader(yaml.SafeLoader):
    """拒绝重复键的 YAML loader：重复的 target / case 块不得被静默覆盖。"""


def _construct_mapping(
    loader: yaml.SafeLoader, node: yaml.Node, deep: bool = False
) -> dict[object, object]:
    mapping: dict[object, object] = {}
    construct_object = cast(Callable[..., object], loader.construct_object)
    pairs = cast(list[tuple[yaml.Node, yaml.Node]], node.value)
    for key_node, value_node in pairs:
        key = construct_object(key_node, deep=deep)
        if key in mapping:
            raise yaml.constructor.ConstructorError(
                None, None, f"duplicate key {key!r} in mapping", key_node.start_mark
            )
        mapping[key] = construct_object(value_node, deep=deep)
    return mapping


_StrictLoader.add_constructor(
    cast(str, yaml.resolver.BaseResolver.DEFAULT_MAPPING_TAG), _construct_mapping
)


@dataclass(frozen=True, slots=True)
class ResolvedTarget:
    """已解析的标准标的：键、引用、声明与标准代码。"""

    key: str
    ref: TargetRef
    spec: TargetSpec
    instrument: Instrument

    @property
    def market(self) -> str:
        return self.instrument.market


@dataclass(frozen=True, slots=True)
class ChainCase:
    """展开后的一条 chain 探针（含分析探针），执行前不做任何 IO。"""

    case_id: str
    kind: CaseKind
    asset_type: str
    target_key: str
    instrument: str
    market: str
    exchange: str
    variant: str
    # quotes/stream 无周期/复权维度（目录显式声明为空）
    interval: str | None = None
    adjust: str | None = None
    expected_calls: int = 1
    # 窗口是 bars 语义；quotes/stream 无窗口
    window_start: dt.datetime | None = None
    window_end: dt.datetime | None = None
    min_bars: int | None = None
    required_fields: tuple[str, ...] = ()
    # 目录该 capability 声明的字段（bars: bar 字段；quotes: quote 字段）
    declared_fields: tuple[str, ...] = ()
    declared_history: HistoryDecl | None = None
    era_step_years: int = 5
    snap: str = "month"
    tolerance: float = 0.0
    compared_adjust: str | None = None
    compare_fields: tuple[str, ...] = ()
    variants: tuple[str, ...] = ()
    request_limit: int | None = None
    expect_partial: bool | None = None
    latency_data_type: str | None = None
    repeat: int = 1
    expires: dt.date | None = None
    annotations: tuple[str, ...] = ()
    skip_reason: str | None = None

    @property
    def skipped(self) -> bool:
        return self.skip_reason is not None

    def dims(self) -> dict[str, str]:
        """证据中的维度（全部字符串，JSON 安全）。"""
        dims = {
            "asset_type": self.asset_type,
            "target": self.target_key,
            "market": self.market,
            "exchange": self.exchange,
            "instrument": self.instrument,
            "variant": self.variant,
        }
        if self.interval is not None:
            dims["interval"] = self.interval
        if self.adjust is not None:
            dims["adjust"] = self.adjust
        if self.compared_adjust is not None:
            dims["compared_adjust"] = self.compared_adjust
        if self.variants:
            dims["variants"] = ",".join(self.variants)
        return dims


@dataclass(frozen=True, slots=True)
class RawPlan:
    """展开后的一条 raw 探针：``expected_calls`` 是预算化的本地 SDK 调用数。"""

    spec: RawCaseSpec
    expected_calls: int


@dataclass(frozen=True, slots=True)
class ConnectionPlan:
    """展开后的一条连接探针：每实例（创建 + 首调）领取 2 次预算，释放不计。"""

    spec: ConnectionCaseSpec
    instances: int
    expected_calls: int


@dataclass(slots=True)
class ProviderPlan:
    """一个 Provider 的完整展开结果：执行计划是运行与 dry-run 的共同输入。"""

    probe: ProbeFile
    view: ProviderView | None
    chain_cases: list[ChainCase]
    raw_cases: list[RawPlan]
    connection_cases: list[ConnectionPlan]
    # Provider 级 chain 跳过原因（不在目录 / disabled）；raw/connection 不受影响
    chain_skip_reason: str | None = None
    warnings: list[str] = dataclasses.field(default_factory=list)

    @property
    def provider(self) -> str:
        return self.probe.probe

    def case_ids(self) -> list[str]:
        ids = [case.case_id for case in self.chain_cases]
        ids += [plan.spec.id for plan in self.raw_cases]
        ids += [plan.spec.id for plan in self.connection_cases]
        return ids

    def planned_public_api_ops(self) -> int:
        """未跳过 chain case 的最坏公共 API 操作数。"""
        return sum(case.expected_calls for case in self.chain_cases if not case.skipped)

    def planned_local_sdk_calls(self) -> int:
        """raw/connection 的预算化本地 SDK 调用数（不含释放）。"""
        return sum(plan.expected_calls for plan in (*self.raw_cases, *self.connection_cases))

    def planned_instances(self) -> int:
        return sum(plan.instances for plan in self.connection_cases)


def beijing_today() -> dt.date:
    """探针运行时域统一北京时间。"""
    return dt.datetime.now(BEIJING).date()


def day_start(day: dt.date) -> dt.datetime:
    """裸日期起点：北京时间当日零点。"""
    return dt.datetime(day.year, day.month, day.day, tzinfo=BEIJING)


def day_end(day: dt.date) -> dt.datetime:
    """裸日期终点：北京时间当日末 23:59:59.999999。

    分钟族 bar 时间戳是盘中时刻，end 按零点解释会被闭区间复核排除末个交易日
    全部盘中 bar；日/周/月线零点戳两种口径行为一致。
    """
    return dt.datetime(day.year, day.month, day.day, 23, 59, 59, 999999, tzinfo=BEIJING)


def load_probe_file(path: Path) -> ProbeFile:
    """加载并校验单个探针文件；``probe`` 必须与文件名一致。"""
    path = Path(path)
    try:
        text = path.read_text(encoding="utf-8")
    except OSError as exc:
        raise ConfigError(f"无法读取探针文件 {path}: {exc}") from exc
    try:
        data = cast(object, yaml.load(text, Loader=_StrictLoader))
    except yaml.YAMLError as exc:
        raise ConfigError(f"探针文件 {path} 不是合法 YAML：{exc}") from exc
    if not isinstance(data, dict):
        raise ConfigError(f"探针文件 {path} 顶层必须是映射")
    data = cast(dict[str, object], data)
    try:
        probe = ProbeFile.model_validate(data)
    except ValidationError as exc:
        raise ConfigError(format_validation_error(exc, f"探针文件 {path.name}")) from exc
    if probe.probe != path.stem:
        raise ConfigError(f"探针文件 {path.name} 的 probe 字段为 {probe.probe!r}，必须与文件名一致")
    return probe


def load_probe_files(cases_dir: Path) -> dict[str, ProbeFile]:
    """加载目录下全部探针文件（``*.yaml`` / ``*.yml``），按文件名排序。"""
    cases_dir = Path(cases_dir)
    if not cases_dir.is_dir():
        raise ConfigError(f"探针文件目录不存在：{cases_dir}")
    by_name: dict[str, ProbeFile] = {}
    for path in sorted(cases_dir.glob("*.y*ml")):
        if path.is_file() and path.suffix in (".yaml", ".yml"):
            by_name[path.stem] = load_probe_file(path)
    if not by_name:
        raise ConfigError(f"探针文件目录中没有 *.yaml：{cases_dir}")
    return by_name


def _resolve_targets(probe: ProbeFile) -> dict[str, ResolvedTarget]:
    targets: dict[str, ResolvedTarget] = {}
    for key, spec in probe.targets.items():
        ref = TargetRef.model_validate(key)
        targets[key] = ResolvedTarget(
            key, ref, spec, parse_instrument(spec.instrument, ref.asset_type)
        )
    return targets


def _targets_for_market(
    targets: dict[str, ResolvedTarget], asset_type: AssetType, market: str
) -> list[ResolvedTarget]:
    """某 (asset_type, market) 的全部目标：市场基准标的在前，交易所限定追加目标在后。"""
    resolved: list[ResolvedTarget] = []
    found = resolve_target(
        {key: item.spec for key, item in targets.items()},
        TargetRef(asset_type=asset_type, market=market),
    )
    if found is not None:
        resolved.append(targets[found[0]])
    resolved.extend(
        item
        for item in targets.values()
        if item.ref.asset_type == asset_type
        and item.ref.market == market
        and item.ref.exchange is not None
    )
    return resolved


def _supports_exchange(cap: Capability, target: ResolvedTarget) -> bool:
    exchanges = cap.exchanges.get(target.market)
    return exchanges is None or target.instrument.exchange in exchanges


def _check_target_coverage(targets: dict[str, ResolvedTarget], view: ProviderView) -> None:
    """孤儿 target 硬失败：目标的市场、交易所和资产类型必须被至少一条能力覆盖。"""
    orphans = [
        target.key
        for target in targets.values()
        if not any(
            target.ref.asset_type in cap.asset_types
            and target.market in cap.markets
            and _supports_exchange(cap, target)
            for cap in view.capabilities
        )
    ]
    if orphans:
        covered = sorted(
            f"{market}/{asset}"
            for cap in view.capabilities
            for market in cap.markets
            for asset in cap.asset_types
        )
        raise ConfigError(
            f"孤儿 target：{orphans} 的 (market, asset_type) 不在目标目录为该 Provider "
            + f"声明的覆盖范围内 {covered}；请对照在线目录修订 cases 文件"
        )


def _narrowed(cap: Capability, only: list[str]) -> list[str]:
    """该能力声明的全部 interval；``only`` 非空时按其显式收敛。"""
    codes = [entry.code for entry in cap.intervals]
    return codes if not only else [code for code in codes if code in only]


def _check_narrowing(
    name: str, only: list[str], groups: list[tuple[ResolvedTarget, list[Capability]]]
) -> None:
    """显式收敛列表里的每个 interval 必须至少在一处有声明，否则是失效配置。"""
    for code in only:
        if not any(
            any(entry.code == code for entry in cap.intervals) for _, caps in groups for cap in caps
        ):
            raise ConfigError(f"{name}.intervals 收敛的 {code!r} 未在任何目标的声明周期中出现")


def _fallback_adjust(cap: Capability) -> str:
    """无 none 声明时取第一个声明的复权方式（如 ETF 只声明 qfq）。"""
    return "none" if "none" in cap.adjustments else cap.adjustments[0]


class _CaseBase(TypedDict):
    asset_type: str
    target_key: str
    instrument: str
    market: str
    exchange: str
    declared_fields: tuple[str, ...]
    expires: dt.date | None


def _base(target: ResolvedTarget, cap: Capability) -> _CaseBase:
    return _CaseBase(
        asset_type=target.ref.asset_type,
        target_key=target.key,
        instrument=target.instrument.code,
        market=target.market,
        exchange=target.instrument.exchange,
        declared_fields=tuple(cap.fields),
        expires=target.spec.expires,
    )


def _declared_cases(
    targets: dict[str, ResolvedTarget], view: ProviderView, warnings: list[str]
) -> list[ChainCase]:
    """按目录声明矩阵展开 availability / quote_availability / stream_availability。"""
    cases: list[ChainCase] = []
    seen: set[tuple[str, ...]] = set()
    for cap in view.capabilities:
        if cap.data_type == "quotes" and (cap.intervals or cap.adjustments):
            warnings.append(
                "目录中的 quotes 能力携带了非空 intervals/adjustments（已忽略）："
                + f"asset_types={list(cap.asset_types)}"
            )
        for asset_type in cap.asset_types:
            for market in cap.markets:
                for target in _targets_for_market(targets, asset_type, market):
                    if not _supports_exchange(cap, target):
                        continue
                    common = _base(target, cap)
                    if cap.data_type == "quotes":
                        for variant in cap.variants:
                            key = (target.key, "quotes", variant)
                            if key in seen:
                                continue
                            seen.add(key)
                            cases.append(
                                ChainCase(
                                    case_id=f"quote-{target.key}-{variant}",
                                    kind=CaseKind.QUOTE,
                                    variant=variant,
                                    **common,
                                )
                            )
                            if "sse" in cap.delivery:
                                cases.append(
                                    ChainCase(
                                        case_id=f"stream-{target.key}-{variant}",
                                        kind=CaseKind.STREAM,
                                        variant=variant,
                                        **common,
                                    )
                                )
                        continue
                    for entry in cap.intervals:
                        for adjust in cap.adjustments:
                            for variant in cap.variants:
                                key = (target.key, "bars", entry.code, adjust, variant)
                                if key in seen:
                                    warnings.append(
                                        f"目录存在重复声明组合，已去重：{asset_type}/{market}/"
                                        + f"{entry.code}/{adjust}/{variant}"
                                    )
                                    continue
                                seen.add(key)
                                undeclared = [
                                    field
                                    for field in target.spec.required_fields
                                    if field not in cap.fields
                                ]
                                cases.append(
                                    ChainCase(
                                        case_id=f"{target.key}-{entry.code}-{adjust}-{variant}",
                                        kind=CaseKind.AVAILABILITY,
                                        interval=entry.code,
                                        adjust=adjust,
                                        variant=variant,
                                        expected_calls=1,
                                        window_start=day_start(target.spec.window.start),
                                        window_end=day_end(target.spec.window.end),
                                        min_bars=target.spec.min_bars,
                                        required_fields=tuple(target.spec.required_fields),
                                        declared_history=entry.history,
                                        skip_reason=(
                                            "required fields not declared by capability: "
                                            + f"{undeclared}"
                                            if undeclared
                                            else None
                                        ),
                                        **common,
                                    )
                                )
    return cases


_Group = tuple[ResolvedTarget, list[Capability]]


def _analysis_groups(
    probe: ProbeFile,
    targets: dict[str, ResolvedTarget],
    view: ProviderView,
    refs: list[TargetRef],
    *,
    data_type: str = "bars",
) -> list[_Group]:
    """把分析探针的目标引用解析为 (目标, 覆盖它的指定类型能力) 列表。"""
    groups: list[_Group] = []
    for ref in refs:
        found = resolve_target(probe.targets, ref)
        if found is None:  # 已在 schema 校验，此处仅防御
            raise ConfigError(f"分析探针目标引用无法解析：{ref.key}")
        target = targets[found[0]]
        caps = [
            cap
            for cap in view.capabilities
            if cap.data_type == data_type
            and target.ref.asset_type in cap.asset_types
            and target.market in cap.markets
            and _supports_exchange(cap, target)
        ]
        groups.append((target, caps))
    return groups


def _append_missing_bars_cases(kind: CaseKind, groups: list[_Group], out: list[ChainCase]) -> None:
    for target, caps in groups:
        if caps:
            continue
        out.append(
            ChainCase(
                case_id=f"{kind.value.replace('_', '-')}-{target.key}-unavailable",
                kind=kind,
                asset_type=target.ref.asset_type,
                target_key=target.key,
                instrument=target.instrument.code,
                market=target.market,
                exchange=target.instrument.exchange,
                variant="unavailable",
                window_start=day_start(target.spec.window.start),
                window_end=day_end(target.spec.window.end),
                skip_reason="target has no bars capability",
            )
        )


def _adjust_diff_cases(config: AdjustDiffSpec, groups: list[_Group], out: list[ChainCase]) -> None:
    """按 (interval × variant × pair) 全量展开复权生效性探针。"""
    seen: set[str] = set()
    for target, caps in groups:
        for cap in caps:
            for interval in _narrowed(cap, config.intervals):
                for variant in cap.variants:
                    for baseline, compared in config.pairs:
                        case_id = (
                            f"adjust-diff-{target.key}-{interval}-{baseline}-vs-"
                            f"{compared}-{variant}"
                        )
                        if case_id in seen:
                            continue
                        seen.add(case_id)
                        skip_reason = None
                        if baseline not in cap.adjustments:
                            skip_reason = f"baseline adjust {baseline!r} is not declared"
                        elif compared not in cap.adjustments:
                            skip_reason = f"compared adjust {compared!r} is not declared"
                        out.append(
                            ChainCase(
                                case_id=case_id,
                                kind=CaseKind.ADJUST_DIFF,
                                variant=variant,
                                interval=interval,
                                adjust=baseline,
                                compared_adjust=compared,
                                compare_fields=tuple(config.fields),
                                expected_calls=2,
                                window_start=day_start(config.window.start),
                                window_end=day_end(config.window.end),
                                skip_reason=skip_reason,
                                **_base(target, cap),
                            )
                        )


def _history_depth_cases(
    config: HistoryDepthSpec, groups: list[_Group], out: list[ChainCase]
) -> None:
    """按 (interval × variant) 全量展开历史深度探针。"""
    seen: set[str] = set()
    for target, caps in groups:
        for cap in caps:
            for entry in cap.intervals:
                if entry.code not in _narrowed(cap, config.intervals):
                    continue
                for variant in cap.variants:
                    case_id = f"history-depth-{target.key}-{entry.code}-{variant}"
                    if case_id in seen:
                        continue
                    seen.add(case_id)
                    out.append(
                        ChainCase(
                            case_id=case_id,
                            kind=CaseKind.HISTORY_DEPTH,
                            variant=variant,
                            interval=entry.code,
                            adjust=_fallback_adjust(cap),
                            expected_calls=config.max_calls,
                            window_start=day_start(config.earliest),
                            window_end=day_end(target.spec.window.end),
                            declared_history=entry.history,
                            era_step_years=config.era_step_years,
                            snap=config.snap,
                            **_base(target, cap),
                        )
                    )


def _limit_truncation_cases(
    page_limit: int, config: LimitTruncationSpec, groups: list[_Group], out: list[ChainCase]
) -> None:
    """按 variant 全量展开公共链路截断观察。

    「周期是否声明」必须跨该目标的全部能力块判断：同一资产常被拆成多个块声明
    （如分钟族与日线族各一块），逐块判断会让不含该周期的前置块抢先打上 skip。
    """
    for target, caps in groups:
        if not caps:
            continue
        window_end = day_end(target.spec.window.end)
        owners: dict[str, Capability] = {}
        for cap in caps:
            if not any(entry.code == config.interval for entry in cap.intervals):
                continue
            for variant in cap.variants:
                _ = owners.setdefault(variant, cap)
        if not owners:
            # 没有任何能力块声明该周期：保留一条可见的跳过 case，如实留痕
            first = caps[0]
            variant = first.variants[0]
            out.append(
                ChainCase(
                    case_id=f"limit-{target.key}-{config.interval}-{variant}",
                    kind=CaseKind.LIMIT_TRUNCATION,
                    variant=variant,
                    interval=config.interval,
                    adjust=_fallback_adjust(first),
                    request_limit=config.request_limit or page_limit,
                    expect_partial=config.expect_partial,
                    window_start=span_back(window_end, config.max_range),
                    window_end=window_end,
                    skip_reason=(
                        f"interval {config.interval!r} is not declared for "
                        f"{target.ref.asset_type}/{target.market}"
                    ),
                    **_base(target, first),
                )
            )
            continue
        for variant, cap in owners.items():
            out.append(
                ChainCase(
                    case_id=f"limit-{target.key}-{config.interval}-{variant}",
                    kind=CaseKind.LIMIT_TRUNCATION,
                    variant=variant,
                    interval=config.interval,
                    adjust=_fallback_adjust(cap),
                    request_limit=config.request_limit or page_limit,
                    expect_partial=config.expect_partial,
                    window_start=span_back(window_end, config.max_range),
                    window_end=window_end,
                    **_base(target, cap),
                )
            )


def _variant_consistency_cases(
    config: VariantConsistencySpec, groups: list[_Group], out: list[ChainCase]
) -> None:
    """按 (interval × adjust) 展开：同一查询在全部声明 variant 下应得到一致序列。

    variant 必须跨能力聚合：同一 (asset_type, interval, adjust) 常由多条能力覆盖
    （如多数据源 Provider 的每个 variant 各为一条能力），一致性对比的正是跨能力
    的同一参数结果。
    """
    for target, caps in groups:
        grouped: dict[tuple[str, str], dict[str, None]] = {}
        fields: dict[tuple[str, str], list[str]] = {}
        for cap in caps:
            for interval in _narrowed(cap, config.intervals):
                for adjust in cap.adjustments:
                    if adjust != config.adjust:
                        continue
                    slot = grouped.setdefault((interval, adjust), {})
                    declared = fields.setdefault((interval, adjust), [])
                    for variant in cap.variants:
                        slot.setdefault(variant, None)
                    declared.extend(field for field in cap.fields if field not in declared)
        for (interval, adjust), variants in grouped.items():
            ordered = tuple(variants)
            common = _base(target, caps[0])
            common["declared_fields"] = tuple(fields[(interval, adjust)])
            out.append(
                ChainCase(
                    case_id=f"variant-consistency-{target.key}-{interval}-{adjust}",
                    kind=CaseKind.VARIANT_CONSISTENCY,
                    variant=ordered[0],
                    variants=ordered,
                    interval=interval,
                    adjust=adjust,
                    compare_fields=tuple(config.fields),
                    tolerance=config.tolerance,
                    expected_calls=len(ordered),
                    window_start=day_start(config.window.start),
                    window_end=day_end(config.window.end),
                    skip_reason=(
                        "single declared variant, nothing to compare" if len(ordered) < 2 else None
                    ),
                    **common,
                )
            )


def _latency_cases(config: LatencySpec, groups: list[_Group], out: list[ChainCase]) -> None:
    """按目标与 variant 展开同参数的顺序重复调用。"""
    for target, caps in groups:
        matching = [
            cap
            for cap in caps
            if config.data_type == "quotes"
            or any(entry.code == config.interval for entry in cap.intervals)
        ]
        if not matching:
            raise ConfigError(
                f"latency 目标 {target.key!r} 没有声明 {config.data_type}"
                + (f" / {config.interval}" if config.interval is not None else "")
            )
        variants = dict.fromkeys(variant for cap in matching for variant in cap.variants)
        for variant in variants:
            candidates = [cap for cap in matching if variant in cap.variants]
            cap = next(
                (
                    candidate
                    for candidate in candidates
                    if config.adjust is None or config.adjust in candidate.adjustments
                ),
                candidates[0],
            )
            bars = config.data_type == "bars"
            adjust = (config.adjust or _fallback_adjust(cap)) if bars else None
            skip_reason = None
            if config.adjust is not None and all(
                config.adjust not in candidate.adjustments for candidate in candidates
            ):
                skip_reason = f"adjust {config.adjust!r} is not declared"
            case_id = (
                f"latency-{target.key}-{config.interval}-{adjust}-{variant}"
                if bars
                else f"latency-{target.key}-quotes-{variant}"
            )
            out.append(
                ChainCase(
                    case_id=case_id,
                    kind=CaseKind.LATENCY,
                    variant=variant,
                    interval=config.interval if bars else None,
                    adjust=adjust,
                    latency_data_type=config.data_type,
                    repeat=config.repeat,
                    expected_calls=config.repeat,
                    window_start=day_start(target.spec.window.start) if bars else None,
                    window_end=day_end(target.spec.window.end) if bars else None,
                    skip_reason=skip_reason,
                    **_base(target, cap),
                )
            )


def _apply_explicit_skips(probe: ProbeFile, cases: list[ChainCase]) -> None:
    """应用显式 skip 并校验命中：每条 skip 必须命中至少一条已展开的 case。"""
    chain = probe.chain
    if chain is None or not chain.skip:
        return
    explicit = {skip.case: skip.reason for skip in chain.skip}
    hit: set[str] = set()
    for index, case in enumerate(cases):
        if case.case_id in explicit:
            hit.add(case.case_id)
            if case.skip_reason is None:
                cases[index] = replace(case, skip_reason=f"explicit skip: {explicit[case.case_id]}")
    unhit = sorted(set(explicit) - hit)
    if unhit:
        raise ConfigError(f"chain.skip 未命中任何已展开的 case：{unhit}（目录可能已变更）")


def _apply_target_expiry(
    cases: list[ChainCase], targets: dict[str, ResolvedTarget], today: dt.date, warnings: list[str]
) -> None:
    """目标到期检查：已过期 → 该目标全部 chain case 加载期 skip（带原因进报告）；
    临期（≤30 天）→ 告警并给 case 加注记。只处理未带跳过原因的 case。"""
    expired: dict[str, str] = {}
    near: dict[str, int] = {}
    for key, target in targets.items():
        expires = target.spec.expires
        if expires is None:
            continue
        days = (expires - today).days
        if days < 0:
            expired[key] = (
                f"target expired: expiry boundary {expires.isoformat()} has passed; "
                f"rotate the target (direct-probe then update cases) before rerunning"
            )
        elif days <= EXPIRY_WARN_DAYS:
            near[key] = days
            message = (
                f"目标 {key} 临期：到期边界 {expires.isoformat()}（剩余 {days} 天），"
                f"请按轮换流程先完成目录外直测再改用例"
            )
            warnings.append(message)
            logger.warning(message)
    if not expired and not near:
        return
    for index, case in enumerate(cases):
        if case.skip_reason is None and case.target_key in expired:
            cases[index] = replace(case, skip_reason=expired[case.target_key])
        elif case.target_key in near:
            cases[index] = replace(
                case, annotations=(*case.annotations, f"near_expiry:{near[case.target_key]}d")
            )


AnalysisConfig = AdjustDiffSpec | HistoryDepthSpec | VariantConsistencySpec


def _build_analysis_cases(
    name: str,
    config: AnalysisConfig,
    probe: ProbeFile,
    targets: dict[str, ResolvedTarget],
    view: ProviderView,
    cases: list[ChainCase],
) -> None:
    groups = _analysis_groups(probe, targets, view, config.targets)
    _check_narrowing(name, config.intervals, groups)
    _append_missing_bars_cases(CaseKind(name), groups, cases)
    if isinstance(config, AdjustDiffSpec):
        _adjust_diff_cases(config, groups, cases)
    elif isinstance(config, HistoryDepthSpec):
        _history_depth_cases(config, groups, cases)
    else:
        _variant_consistency_cases(config, groups, cases)


def build_plan(
    probe: ProbeFile, view: ProviderView | None, *, today: dt.date | None = None
) -> ProviderPlan:
    """把探针文件与目标服务的能力目录合并展开为执行计划。

    ``view`` 为 ``None`` 表示目标目录中没有该 Provider：chain 无从展开，记为
    Provider 级跳过；raw/connection 仍可独立运行。
    """
    today = today or beijing_today()
    warnings: list[str] = []
    targets = _resolve_targets(probe)
    chain = probe.chain
    cases: list[ChainCase] = []
    chain_skip_reason: str | None = None

    if chain is not None:
        if view is None:
            chain_skip_reason = (
                "provider 不在目标能力目录中：无法展开声明内 chain case"
                "（本地 raw/connection 不受影响）"
            )
        else:
            _check_target_coverage(targets, view)
            if chain.include_declared:
                cases.extend(_declared_cases(targets, view, warnings))
            for name, config in (
                ("adjust_diff", chain.adjust_diff),
                ("history_depth", chain.history_depth),
                ("variant_consistency", chain.variant_consistency),
            ):
                if config is not None:
                    _build_analysis_cases(name, config, probe, targets, view, cases)
            if chain.limit_truncation is not None:
                config = chain.limit_truncation
                groups = _analysis_groups(probe, targets, view, config.targets)
                _append_missing_bars_cases(CaseKind.LIMIT_TRUNCATION, groups, cases)
                _limit_truncation_cases(chain.page_limit, config, groups, cases)
            if chain.latency is not None:
                config = chain.latency
                groups = _analysis_groups(
                    probe, targets, view, config.targets, data_type=config.data_type
                )
                if config.data_type == "bars":
                    assert config.interval is not None
                    _check_narrowing("latency", [config.interval], groups)
                _latency_cases(config, groups, cases)
            _apply_explicit_skips(probe, cases)
            _apply_target_expiry(cases, targets, today, warnings)
            if not view.enabled:
                chain_skip_reason = (
                    "provider disabled（目标目录 enabled=false）："
                    "目标 TapeHub 未配置该 Provider 的凭据"
                    "或 adapter；chain case 跳过，本地 raw/connection 不受影响"
                )
                cases = [
                    case
                    if case.skip_reason is not None
                    else replace(case, skip_reason=chain_skip_reason)
                    for case in cases
                ]
            if chain.include_declared:
                unused = sorted(set(targets) - {case.target_key for case in cases})
                if unused:
                    raise ConfigError(f"孤儿 target：{unused} 声明后未生成任何 chain case")

    raw_cases = [
        RawPlan(spec=case, expected_calls=len(case.call) + (1 if case.client is not None else 0))
        for case in probe.raw
    ]
    connection_cases = [
        ConnectionPlan(
            spec=case,
            instances=case.rounds * case.concurrent,
            expected_calls=case.rounds * case.concurrent * 2,
        )
        for case in probe.connection
    ]
    _ensure_unique_case_ids(probe.probe, cases, raw_cases, connection_cases)
    _check_budgets(probe, cases, raw_cases, connection_cases, warnings)
    return ProviderPlan(
        probe=probe,
        view=view,
        chain_cases=cases,
        raw_cases=raw_cases,
        connection_cases=connection_cases,
        chain_skip_reason=chain_skip_reason,
        warnings=warnings,
    )


def _ensure_unique_case_ids(
    provider: str,
    cases: list[ChainCase],
    raw_cases: list[RawPlan],
    connection_cases: list[ConnectionPlan],
) -> None:
    seen: set[str] = set()
    for case_id in (case.case_id for case in cases):
        if case_id in seen:
            raise ConfigError(f"{provider}：重复 case id {case_id!r}")
        seen.add(case_id)
    for plan in (*raw_cases, *connection_cases):
        if plan.spec.id in seen:
            raise ConfigError(
                f"{provider}：raw/connection case id {plan.spec.id!r} 与已有 case id 冲突"
            )
        seen.add(plan.spec.id)


def _check_budgets(
    probe: ProbeFile,
    cases: list[ChainCase],
    raw_cases: list[RawPlan],
    connection_cases: list[ConnectionPlan],
    warnings: list[str],
) -> None:
    """计划阶段的预算预检：只告警不拒绝，运行期由预算闸如实产生 skipped。"""
    planned = sum(case.expected_calls for case in cases if not case.skipped) + sum(
        plan.expected_calls for plan in (*raw_cases, *connection_cases)
    )
    if planned > probe.pacing.max_calls:
        message = (
            f"{probe.probe}：计划最坏调用数 {planned} 超出文件预算 "
            f"max_calls={probe.pacing.max_calls}，尾部的 case 将因预算耗尽被 skipped"
        )
        warnings.append(message)
        logger.warning(message)
    instances = sum(plan.instances for plan in connection_cases)
    if instances > probe.connection_budget.max_instances:
        message = (
            f"{probe.probe}：connection 计划实例数 {instances} 超出子预算 "
            f"max_instances={probe.connection_budget.max_instances}，"
            f"尾部的 connection case 将被 skipped"
        )
        warnings.append(message)
        logger.warning(message)


def filter_plan(plan: ProviderPlan, case_ids: list[str]) -> ProviderPlan:
    """按精确 case id 过滤执行计划；未命中的 id 是配置错误（不得静默空跑）。"""
    wanted = set(case_ids)
    unhit = sorted(wanted - set(plan.case_ids()))
    if unhit:
        raise ConfigError(f"--case 未命中 {plan.provider} 的任何 case：{unhit}")
    return ProviderPlan(
        probe=plan.probe,
        view=plan.view,
        chain_cases=[case for case in plan.chain_cases if case.case_id in wanted],
        raw_cases=[item for item in plan.raw_cases if item.spec.id in wanted],
        connection_cases=[item for item in plan.connection_cases if item.spec.id in wanted],
        chain_skip_reason=plan.chain_skip_reason,
        warnings=plan.warnings,
    )
