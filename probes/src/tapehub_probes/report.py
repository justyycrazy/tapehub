"""结果模型、JSON 证据落盘与中文 Markdown 报告。

证据与报告的字段、样本上限、调用数口径及原子写入约定见 docs/probes.md。
"""

from __future__ import annotations

import contextlib
import dataclasses
import datetime as dt
import json
import math
import os
import tempfile
from collections.abc import Collection, Iterable, Mapping, Sequence
from enum import Enum
from pathlib import Path
from typing import ClassVar, Literal, SupportsInt, cast

from pydantic import BaseModel, ConfigDict, Field

from tapehub_probes.catalog import ProviderView
from tapehub_probes.schema import (
    BEIJING,
    CONTRACT_ASSET_TYPES,
    QUOTE_FIELDS,
    AwareDatetime,
    CaseKind,
    CaseVerdict,
)

EVIDENCE_KIND = "tapehub-probes.run"
EVIDENCE_SCHEMA_VERSION = 1
SAMPLE_BAR_LIMIT = 3
VERDICT_ORDER: tuple[str, ...] = (
    CaseVerdict.CONFIRMED.value,
    CaseVerdict.SUSPECT.value,
    CaseVerdict.OBSERVE.value,
    CaseVerdict.FAILED.value,
    CaseVerdict.SKIPPED.value,
)


def json_safe(value: object, *, depth: int = 0) -> object:
    """递归转 JSON 安全结构：时间转 ISO、非有限浮点转 null、未识别对象降级为
    类型说明字符串。证据绝不因观测里混入 SDK 句柄等不可序列化对象而丢失。"""
    if value is None or isinstance(value, (bool, str)):
        return value
    if isinstance(value, int):
        return value
    if isinstance(value, float):
        return value if math.isfinite(value) else None
    if isinstance(value, dt.datetime):
        return value.isoformat()
    if isinstance(value, dt.date):
        return value.isoformat()
    if isinstance(value, Enum):
        return json_safe(cast(object, value.value))
    if isinstance(value, Mapping):
        mapping = cast(dict[object, object], value)
        if depth > 8:
            return f"<{type(mapping).__name__}>"
        return {
            str(key)[:128]: json_safe(item, depth=depth + 1)
            for key, item in list(mapping.items())[:500]
        }
    if isinstance(value, (list, tuple, set, frozenset)):
        items = cast(Collection[object], value)
        if depth > 8:
            return f"<{len(items)} items>"
        return [json_safe(item, depth=depth + 1) for item in list(items)[:500]]
    if dataclasses.is_dataclass(value) and not isinstance(value, type):
        return json_safe(dataclasses.asdict(value), depth=depth + 1)
    if isinstance(value, BaseModel):
        return json_safe(value.model_dump(mode="json"), depth=depth + 1)
    return f"<{type(value).__name__}>"


def _safe_mapping(value: Mapping[str, object]) -> dict[str, object]:
    return cast(dict[str, object], json_safe(dict(value)))


class _Strict(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid")


class CaseResult(_Strict):
    """单条探针 case 的执行结果。"""

    case_id: str
    kind: str
    verdict: str
    reason: str = ""
    dims: dict[str, str] = Field(default_factory=dict)
    duration_ms: float | None = None
    observation: dict[str, object] = Field(default_factory=dict)
    # 本 case 实际消耗：公共 API 操作数 / 本地 SDK 调用数（不含释放）
    public_api_ops: int = 0
    local_sdk_calls: int = 0

    @property
    def is_failed(self) -> bool:
        return self.verdict == CaseVerdict.FAILED.value


class ProviderResult(_Strict):
    """一个 Provider 一次探针运行的完整结果。"""

    provider: str
    started_at: AwareDatetime
    finished_at: AwareDatetime
    # 目标目录中该 Provider 的状态；catalog_present=false 时其余为 null
    catalog_present: bool
    catalog_enabled: bool | None = None
    catalog_runtime_status: str | None = None
    catalog_contract_status: str | None = None
    catalog_view: dict[str, object] | None = None
    chain_skip_reason: str | None = None
    aborted: str | None = None
    notes: str = ""
    warnings: list[str] = Field(default_factory=list)
    # 环境前提只记布尔值或 null（dry-run 不探测模块安装情况）
    local_prerequisites: dict[str, object] = Field(default_factory=dict)
    budget: dict[str, object] = Field(default_factory=dict)
    cases: list[CaseResult] = Field(default_factory=list)

    def verdict_counts(self) -> dict[str, int]:
        counts = dict.fromkeys(VERDICT_ORDER, 0)
        for case in self.cases:
            counts[case.verdict] = counts.get(case.verdict, 0) + 1
        return counts

    @property
    def has_failed(self) -> bool:
        return any(case.is_failed for case in self.cases)


class RunEvidence(_Strict):
    """一次命令运行的完整证据（版本化 JSON）。"""

    kind: str
    schema_version: int
    mode: Literal["run", "dry-run"]
    started_at: AwareDatetime
    finished_at: AwareDatetime
    # 目标 TapeHub 的安全表示：不含 userinfo、查询串；API Key 只记是否已配置
    target: dict[str, object]
    catalog: dict[str, object]
    interrupted: bool = False
    exit_code: int = 0
    totals: dict[str, object] = Field(default_factory=dict)
    providers: list[ProviderResult] = Field(default_factory=list)

    def verdict_counts(self) -> dict[str, int]:
        counts: dict[str, int] = dict.fromkeys(VERDICT_ORDER, 0)
        for provider in self.providers:
            for verdict, count in provider.verdict_counts().items():
                counts[verdict] = counts.get(verdict, 0) + count
        return counts


def make_case(
    case_id: str,
    kind: CaseKind | str,
    verdict: CaseVerdict,
    reason: str,
    *,
    dims: Mapping[str, str] | None = None,
    observation: Mapping[str, object] | None = None,
    duration_ms: float | None = None,
    public_api_ops: int = 0,
    local_sdk_calls: int = 0,
) -> CaseResult:
    return CaseResult(
        case_id=case_id,
        kind=CaseKind(kind).value if isinstance(kind, CaseKind) else str(kind),
        verdict=verdict.value,
        reason=reason,
        dims=dict(dims or {}),
        observation=_safe_mapping(dict(observation or {})),
        duration_ms=duration_ms,
        public_api_ops=public_api_ops,
        local_sdk_calls=local_sdk_calls,
    )


def sample_bars(bars: Sequence[object], limit: int = SAMPLE_BAR_LIMIT) -> list[object]:
    """首部最多 ``limit`` 根样本 bar，JSON 安全，供人工核验。"""
    samples: list[object] = []
    for bar in list(bars)[:limit]:
        if isinstance(bar, BaseModel):
            samples.append(json_safe(bar.model_dump(mode="json")))
        elif dataclasses.is_dataclass(bar) and not isinstance(bar, type):
            samples.append(json_safe(dataclasses.asdict(bar)))
        elif isinstance(bar, type):
            samples.append(json_safe(bar))
        else:
            samples.append(json_safe(dict(cast(Mapping[str, object], bar))))
    return samples


def sample_quote(quote: object) -> dict[str, object] | None:
    """返回写入证据的 quote 样本。"""
    if isinstance(quote, BaseModel):
        return _safe_mapping(quote.model_dump(mode="json"))
    return _safe_mapping(cast(Mapping[str, object], quote)) if quote is not None else None


def atomic_write_text(path: Path, text: str) -> Path:
    """原子写入：同目录临时文件 + ``os.replace``，失败时清理临时文件。"""
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, temp_name = tempfile.mkstemp(prefix=f".{path.name}.", suffix=".tmp", dir=path.parent)
    try:
        with os.fdopen(fd, "w", encoding="utf-8", newline="\n") as handle:
            _ = handle.write(text)
        os.replace(temp_name, path)
    except BaseException:
        with contextlib.suppress(OSError):
            os.unlink(temp_name)
        raise
    return path


def evidence_filename(stamp: str) -> str:
    return f"evidence-{stamp}.json"


def report_filename(stamp: str) -> str:
    return f"report-{stamp}.md"


def beijing_stamp(moment: dt.datetime) -> str:
    """文件名时间戳（北京时间，+0800；中国无夏令时，偏移恒定）。"""
    return moment.astimezone(BEIJING).strftime("%Y%m%dT%H%M%S+0800")


def reserve_result_paths(results_dir: Path, moment: dt.datetime) -> tuple[Path, Path]:
    """命令运行开始时原子预留本次运行的唯一输出路径对。

    时间戳只有秒级，同秒启动的两个独立运行若都按基础名写盘会相互覆盖证据；
    因此这里以 ``O_EXCL`` 创建 0 字节占位文件作为文件系统级预留：占位失败说明
    路径已被占用，追加 ``-<序号>`` 短后缀重探，直到整对路径都预留成功。本运行
    的分段更新与最终落盘复用返回的同一路径对，写盘时原子覆盖占位。命令在预留
    之后、首次写盘之前异常退出时，会留下成对的 0 字节占位文件。
    """
    results_dir = Path(results_dir)
    results_dir.mkdir(parents=True, exist_ok=True)
    stamp = beijing_stamp(moment)
    sequence = 0
    while True:
        suffix = "" if sequence == 0 else f"-{sequence}"
        json_path = results_dir / evidence_filename(stamp + suffix)
        md_path = results_dir / report_filename(stamp + suffix)
        if not _reserve_exclusive(json_path):
            sequence += 1
            continue
        if not _reserve_exclusive(md_path):
            with contextlib.suppress(OSError):
                json_path.unlink()
            sequence += 1
            continue
        return json_path, md_path


def _reserve_exclusive(path: Path) -> bool:
    """以 ``O_EXCL`` 创建占位文件；路径已存在时返回 False 而不触碰该文件。"""
    try:
        fd = os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY)
    except FileExistsError:
        return False
    os.close(fd)
    return True


def write_results(evidence: RunEvidence, paths: tuple[Path, Path]) -> tuple[Path, Path]:
    """写入 JSON 证据与 Markdown 报告到预留路径对，返回 (json_path, md_path)。

    先以 python 模式导出再整体 ``json_safe`` 消毒，最后以 ``allow_nan=False`` 序列化：
    观测里混入的 SDK 句柄等不可序列化对象在写盘前降级为类型说明，证据绝不因
    序列化失败而丢失，也绝不产出半份文件或非法 JSON。
    """
    json_path, md_path = paths
    payload = json.dumps(
        json_safe(evidence.model_dump()),
        ensure_ascii=False,
        indent=2,
        allow_nan=False,
    )
    _ = atomic_write_text(json_path, payload + "\n")
    _ = atomic_write_text(md_path, render_markdown(evidence))
    return json_path, md_path


def _as_int(value: object) -> int:
    return int(cast(str | SupportsInt, value))


def totals_of(providers: Iterable[ProviderResult]) -> dict[str, object]:
    """跨 Provider 汇总：判定统计与两类调用数。"""
    verdicts: dict[str, int] = dict.fromkeys(VERDICT_ORDER, 0)
    public = local = release = 0
    max_calls = 0
    for provider in providers:
        for verdict, count in provider.verdict_counts().items():
            verdicts[verdict] = verdicts.get(verdict, 0) + count
        budget = provider.budget
        public += _as_int(budget.get("public_api_ops", 0))
        local += _as_int(budget.get("local_sdk_calls", 0))
        release += _as_int(budget.get("release_calls", 0))
        max_calls += _as_int(budget.get("max_calls", 0))
    return {
        "verdicts": verdicts,
        "public_api_ops": public,
        "local_sdk_calls": local,
        "release_calls": release,
        "max_calls": max_calls,
    }


def view_payload(view: ProviderView | None) -> dict[str, object] | None:
    return view.model_dump(mode="json") if view is not None else None


# ---------------------------------------------------------------------------
# 历史深度：多 variant 保守边界
# ---------------------------------------------------------------------------


def depth_backfill_rows(providers: Sequence[ProviderResult]) -> list[dict[str, object]]:
    """同 (provider, target, interval) 聚合各 variant 的实测首根。

    保守边界的取法与不可定案的条件见 docs/probes.md。
    """
    groups: dict[tuple[str, str, str], list[CaseResult]] = {}
    for provider in providers:
        for case in provider.cases:
            if case.kind != CaseKind.HISTORY_DEPTH.value:
                continue
            key = (provider.provider, case.dims.get("target", ""), case.dims.get("interval", ""))
            groups.setdefault(key, []).append(case)
    rows: list[dict[str, object]] = []
    for (provider_name, target, interval), members in groups.items():
        if len(members) < 2:
            continue
        unsettled = sorted(
            case.dims.get("variant", "")
            for case in members
            if case.verdict != CaseVerdict.OBSERVE.value
            or case.observation.get("outcome") != "converged"
            or not case.observation.get("first_bar")
        )
        first_bars = {
            case.dims.get("variant", ""): case.observation.get("first_bar") for case in members
        }
        row: dict[str, object] = {
            "provider": provider_name,
            "target": target,
            "interval": interval,
            "first_bar_by_variant": first_bars,
            "unsettled_variants": unsettled,
        }
        if unsettled:
            row["status"] = "undetermined"
        else:
            values = sorted(str(value) for value in first_bars.values())
            row["status"] = "consistent" if len(set(values)) == 1 else "divergent"
            row["conservative_first_bar"] = values[-1]
        rows.append(row)
    return rows


# ---------------------------------------------------------------------------
# Markdown
# ---------------------------------------------------------------------------


def _cell(value: object) -> str:
    """Markdown 表格单元格：转义竖线，换行（含 CRLF）归一为单个空格。"""
    if value is None:
        return "—"
    text = str(value).replace("|", "\\|").replace("\r\n", " ").replace("\r", " ").replace("\n", " ")
    return text.strip() or "—"


def _table(header: Sequence[str], rows: Iterable[Sequence[object]]) -> list[str]:
    lines = ["| " + " | ".join(header) + " |", "| " + " | ".join("---" for _ in header) + " |"]
    lines.extend("| " + " | ".join(_cell(value) for value in row) + " |" for row in rows)
    return lines


def _dims_text(dims: Mapping[str, str]) -> str:
    parts = [dims["instrument"]] if dims.get("instrument") else []
    for key in ("interval", "adjust", "variant"):
        if dims.get(key):
            parts.append(f"{key}={dims[key]}")
    if dims.get("compared_adjust"):
        parts.append(f"vs={dims['compared_adjust']}")
    return " ".join(parts)


def _summary(case: CaseResult) -> str:
    """观测摘要（只含计数、时间戳与小数值，不含完整行情）。"""
    obs = case.observation
    kind = case.kind
    if kind == CaseKind.AVAILABILITY.value:
        parts = [
            f"count={obs.get('count')}",
            f"首根={obs.get('first_timestamp') or '—'}",
            f"末根={obs.get('last_timestamp') or '—'}",
        ]
        if obs.get("partial"):
            parts.append("partial=true")
        if obs.get("non_beijing_timestamps"):
            parts.append(f"非+08:00 时间戳 {obs['non_beijing_timestamps']} 根")
        nulls = {
            k: v for k, v in cast(Mapping[str, float], obs.get("null_rates") or {}).items() if v
        }
        if nulls:
            parts.append("null 率 " + ", ".join(f"{k}={v:.0%}" for k, v in nulls.items()))
        return "；".join(parts)
    if kind == CaseKind.QUOTE.value:
        populated = cast(list[str], obs.get("populated_fields") or [])
        return (
            f"非空字段 {len(populated)}/{len(QUOTE_FIELDS) - 1}（{', '.join(populated) or '无'}）"
        )
    if kind == CaseKind.STREAM.value:
        return (
            f"subscribed {obs.get('subscribed_ms')} ms → 首 quote {obs.get('first_quote_ms')} ms；"
            f"心跳 {obs.get('heartbeats')} 帧；已释放={obs.get('released')}"
        )
    if kind == CaseKind.ADJUST_DIFF.value:
        compares = cast(list[Mapping[str, object]], obs.get("compares") or [])
        detail = ", ".join(
            f"{c.get('field')}: 对齐 {c.get('compared')} 根，max_diff={c.get('max_abs_diff')}"
            for c in compares
        )
        return (
            f"baseline {obs.get('baseline_count')} 根 / compared {obs.get('compared_count')} 根；"
            f"{detail}"
        )
    if kind == CaseKind.VARIANT_CONSISTENCY.value:
        diffs = [
            cast(float, c.get("max_abs_diff"))
            for c in cast(list[Mapping[str, object]], obs.get("comparisons") or [])
        ]
        variants = case.dims.get("variants") or ""
        return f"variants={variants}；最大差异 {max(diffs) if diffs else '—'}"
    if kind == CaseKind.LIMIT_TRUNCATION.value:
        return (
            f"请求 limit={obs.get('request_limit')}；count={obs.get('count')}，"
            f"partial={obs.get('partial')}；"
            f"覆盖 [{obs.get('first_timestamp') or '—'}, {obs.get('last_timestamp') or '—'}]"
        )
    if kind == CaseKind.CONNECTION.value:
        return (
            f"created {obs.get('created')}/{obs.get('instances_expected')}，"
            f"first_call {obs.get('first_call_ok')}，closed {obs.get('closed')}"
        )
    if kind == CaseKind.RAW.value:
        if obs.get("error"):
            error_type = cast(Mapping[str, object], obs["error"]).get("type")
            return f"rows={obs.get('rows')}；异常 {error_type}"
        return f"rows={obs.get('rows')}；fields_ok={obs.get('fields_ok')}"
    return _cell(case.reason)


def _contract_note(case: CaseResult) -> str:
    if case.is_failed and case.dims.get("asset_type") in CONTRACT_ASSET_TYPES:
        return "；合约/期权目标：疑似到期/摘牌或上游逐合约缺口，按目标轮换流程核实"
    return ""


_COMPAT_LABEL = {
    "over_claim": "**over-claim（需人工确认）**",
    "under_claim": "under-claim（保守成立）",
    "compatible": "相容",
}


def render_markdown(evidence: RunEvidence) -> str:
    """人读汇总：概览 + 逐 Provider 的各判定分组表 + 专题表 + 口径说明。"""
    started = evidence.started_at.astimezone(BEIJING)
    finished = evidence.finished_at.astimezone(BEIJING)
    catalog = evidence.catalog
    dry_run = evidence.mode == "dry-run"
    lines: list[str] = [
        "# TapeHub Provider 探针报告",
        "",
        "- 运行模式：" + ("dry-run（零网络，只展开计划）" if dry_run else "真实运行"),
        f"- 起止时间（北京时间 +08:00）：{started.isoformat()} → {finished.isoformat()}",
        "- 性质：**时点证据**，不代表上游当前状态。",
        f"- 目标 TapeHub：`{evidence.target.get('base_url')}`"
        + f"（API Key {'已' if evidence.target.get('api_key_configured') else '未'}配置）",
    ]
    if not dry_run:
        health = cast(Mapping[str, object], catalog.get("health") or {})
        lines.append(
            f"- 能力目录：来源 {catalog.get('origin')}，采集于 {catalog.get('captured_at')}，"
            + f"catalog_version={catalog.get('catalog_version')}，"
            + f"部署版本 {health.get('version') or '未知'}"
            + f"（{health.get('service') or 'tapehub'} / api {health.get('api_version') or '?'}）"
        )
        lines.append(f"- 目录摘要：`{catalog.get('digest')}`")
    else:
        lines.append(
            f"- 能力目录：离线快照 {catalog.get('snapshot_path') or '（未提供）'}，"
            + f"采集于 {catalog.get('captured_at') or '未知'}，"
            + f"catalog_version={catalog.get('catalog_version')}"
        )
    totals = evidence.totals
    lines.append(f"- 判定统计：{totals.get('verdicts') or evidence.verdict_counts()}")
    lines.append(
        f"- 调用统计：公共 API 操作 {totals.get('public_api_ops', 0)} 次，"
        + f"本地 SDK 调用 {totals.get('local_sdk_calls', 0)} 次"
        + f"（另释放 {totals.get('release_calls', 0)} 次），"
        + f"文件预算合计 {totals.get('max_calls', 0)}"
    )
    lines.append(
        "- 口径说明：探针只统计自己发出的公共 API 操作与本地 SDK 调用，"
        + "**不知道也不声称** TapeHub 内部实际上游请求总数。"
    )
    if evidence.interrupted:
        lines.append("- **运行被中断**：未执行的 case 以 skipped 入报告，结果不完整。")
    lines.append(f"- 退出码：{evidence.exit_code}")
    lines.append("")

    for provider in evidence.providers:
        view = cast(Mapping[str, object], provider.catalog_view or {})
        lines.append(f"## {provider.provider}")
        lines.append("")
        budget = provider.budget
        lines.append(
            f"- 目录：{'存在' if provider.catalog_present else '不在目标目录中'}，"
            + f"enabled={provider.catalog_enabled}，"
            + f"runtime_status={provider.catalog_runtime_status or '—'}，"
            + f"contract_status={provider.catalog_contract_status or '—'}，"
            + f"声明能力 {len(cast(list[object], view.get('capabilities') or []))} 条"
        )
        lines.append(
            f"- 预算：公共 API 操作 {budget.get('public_api_ops', 0)} 次，本地 SDK 调用 "
            + f"{budget.get('local_sdk_calls', 0)} 次"
            + f"（文件预算 max_calls={budget.get('max_calls')}）"
        )
        if budget.get("connection_max_instances") is not None:
            lines.append(
                f"- connection 子预算：实例 {budget.get('connection_instances', 0)} / "
                + f"{budget.get('connection_max_instances')}"
            )
        lines.append(f"- 判定统计：{provider.verdict_counts()}")
        if provider.chain_skip_reason:
            lines.append(f"- **chain 整体跳过**：{provider.chain_skip_reason}")
        if provider.aborted:
            lines.append(f"- **段异常中止**：{provider.aborted}")
        if provider.notes:
            lines.append(f"- 备注：{provider.notes}")
        for warning in provider.warnings:
            lines.append(f"- 告警：{warning}")
        prerequisites = provider.local_prerequisites or {}
        if prerequisites:
            lines.append(f"- 本地前提：{_cell(json.dumps(prerequisites, ensure_ascii=False))}")
        lines.extend(_render_provider_cases(provider))
        lines.append("")

    lines.extend(_render_depth_backfill(evidence.providers))
    lines.append("## 口径与纪律")
    lines.append("")
    for note in (
        "判定枚举：confirmed / failed / suspect / skipped / observe；"
        + "退出码 0 = 运行完成，1 = 存在 failed 或段异常中止，"
        + "2 = 参数、配置、目录或 schema 错误。",
        "历史深度只以未截断响应中的实测 first_bar 为据；partial 页不确认真实库底，"
        + "earliest_estimate 不参与判定。"
        + "over-claim 只报告，触底、预算耗尽与未收敛不形成回填建议。",
        "limit_truncation 只描述公共链路的 count、partial 与窗口覆盖，"
        + "不从聚合响应反推上游单次请求上限。",
        "chain 探针是目标 TapeHub 公共交付链路的黑盒验证；"
        + "raw / connection 是探针本机的独立上游实验，不是 adapter 内部 Runtime 测试。",
        f"凭据值不进入日志与证据；环境前提只记布尔值。bars 样本每 case 最多 {SAMPLE_BAR_LIMIT} 根，"
        + "quote 只保留当前快照对象。",
        "探针永不自动修改 TapeHub manifest、路由或文档；回填由人工确认后单独提交。",
    ):
        lines.append(f"- {note}")
    lines.append("")
    return "\n".join(lines)


def _render_provider_cases(provider: ProviderResult) -> list[str]:
    cases = provider.cases
    confirmed = [c for c in cases if c.verdict == CaseVerdict.CONFIRMED.value]
    failed = [c for c in cases if c.verdict == CaseVerdict.FAILED.value]
    flagged = [
        c for c in cases if c.verdict in (CaseVerdict.SUSPECT.value, CaseVerdict.OBSERVE.value)
    ]
    skipped = [c for c in cases if c.verdict == CaseVerdict.SKIPPED.value]

    lines: list[str] = []
    lines.append("")
    lines.append("### 已确认（confirmed）")
    lines.append("")
    if confirmed:
        lines.extend(
            _table(
                ["case", "类型", "维度", "观测摘要", "时延(ms)"],
                (
                    (c.case_id, c.kind, _dims_text(c.dims), _summary(c), c.duration_ms)
                    for c in confirmed
                ),
            )
        )
    else:
        lines.append("（无）")
    lines.append("")
    lines.append("### 声明未通过（failed）")
    lines.append("")
    if failed:
        lines.extend(
            _table(["case", "原因"], ((c.case_id, c.reason + _contract_note(c)) for c in failed))
        )
    else:
        lines.append("（无）")
    lines.append("")
    lines.append("### suspect / observe")
    lines.append("")
    if flagged:
        rows: list[tuple[str, str, str]] = []
        for case in flagged:
            extra = ""
            if case.kind == CaseKind.HISTORY_DEPTH.value:
                first_bar = case.observation.get("first_bar") or "—"
                extra = f"；first_bar={first_bar}（{case.observation.get('outcome')}）"
            rows.append((case.case_id, case.verdict, case.reason + extra + _contract_note(case)))
        lines.extend(_table(["case", "判定", "原因 / 证据"], rows))
    else:
        lines.append("（无）")
    lines.append("")
    histories = [c for c in cases if c.kind == CaseKind.HISTORY_DEPTH.value]
    if histories:
        lines.append(
            "### 历史深度：实测首根与声明复核（判定只看 first_bar；人工确认后才改 manifest）"
        )
        lines.append("")
        lines.extend(
            _table(
                ["case", "实测首根 first_bar", "声明（类型）", "相容性", "结果"],
                (
                    (
                        c.case_id,
                        c.observation.get("first_bar") or "—",
                        f"{c.observation.get('declared_start') or '未声明'}"
                        + f"（{c.observation.get('declared_kind') or '—'}）",
                        _COMPAT_LABEL.get(
                            str(c.observation.get("declaration_compat") or ""),
                            "—（未声明或无首根）",
                        ),
                        c.observation.get("outcome") or c.verdict,
                    )
                    for c in histories
                ),
            )
        )
        lines.append("")
    conns = [c for c in cases if c.kind == CaseKind.CONNECTION.value]
    if conns:
        lines.append("### 连接探针（connection）")
        lines.append("")
        lines.extend(
            _table(
                [
                    "case",
                    "判定",
                    "rounds×concurrent",
                    "created / first_call / closed",
                    "耗时 create / first_call / close (ms)",
                ],
                (
                    (
                        c.case_id,
                        c.verdict,
                        f"{c.dims.get('rounds')}×{c.dims.get('concurrent')}",
                        f"{c.observation.get('created')}/{c.observation.get('first_call_ok')}/{c.observation.get('closed')}",
                        _timing_text(c.observation),
                    )
                    for c in conns
                ),
            )
        )
        lines.append("")
    raws = [c for c in cases if c.kind == CaseKind.RAW.value]
    if raws:
        lines.append("### raw 探针（声明外探索 / 错误指纹；探针本机独立实验）")
        lines.append("")
        lines.extend(
            _table(
                ["case", "判定", "观测"],
                ((c.case_id, c.verdict, _summary(c)) for c in raws),
            )
        )
        lines.append("")
    lines.append("### skipped")
    lines.append("")
    if skipped:
        lines.extend(_table(["case", "原因"], ((c.case_id, c.reason) for c in skipped)))
    else:
        lines.append("（无）")
    return lines


def _timing_text(obs: Mapping[str, object]) -> str:
    stats = cast(Mapping[str, object], obs.get("timing_stats") or {})
    if not stats:
        return "—"
    parts: list[str] = []
    for stage in ("create_ms", "first_call_ms", "close_ms"):
        value = stats.get(stage, "—")
        if isinstance(value, Mapping):
            value = cast(Mapping[str, object], value).get("median", "—")
        parts.append(str(value))
    return " / ".join(parts)


def _render_depth_backfill(providers: Sequence[ProviderResult]) -> list[str]:
    rows = depth_backfill_rows(providers)
    if not rows:
        return []
    status_label = {
        "consistent": "一致",
        "divergent": "不一致，取最晚首根",
        "undetermined": "不可定案（存在未收敛 variant）",
    }
    lines = ["## 多 variant 历史深度：保守边界参考", ""]
    lines.extend(
        _table(
            [
                "provider",
                "target",
                "interval",
                "各 variant 实测首根",
                "结论",
                "保守边界（最晚首根）",
            ],
            (
                (
                    row["provider"],
                    row["target"],
                    row["interval"],
                    json.dumps(row["first_bar_by_variant"], ensure_ascii=False),
                    status_label.get(cast(str, row["status"]), row["status"]),
                    row.get("conservative_first_bar") or "—",
                )
                for row in rows
            ),
        )
    )
    lines.extend(
        (
            "",
            "仅为人工回填时的保守边界参考：同 interval 各 variant 首根不一致时取最晚首根；"
            + "存在未收敛 variant 的组不给出建议。探针不自动修改任何 manifest。",
            "",
        )
    )
    return lines
