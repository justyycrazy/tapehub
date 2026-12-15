"""探针命令行入口：``list`` / ``snapshot`` / ``run``。

命令用法、网络边界与退出码见 docs/probes.md。
"""

from __future__ import annotations

import argparse
import asyncio
import contextlib
import datetime as dt
import logging
import os
import signal
import sys
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path
from types import FrameType
from typing import Protocol, cast

from tapehub_probes import __version__
from tapehub_probes.catalog import (
    Catalog,
    catalog_digest,
    catalog_from_response,
    load_snapshot,
    normalize_base_url,
    safe_base_url,
    write_snapshot,
)
from tapehub_probes.errors import ConfigError, SectionInterrupted
from tapehub_probes.executor import CallError, TapeHubClient
from tapehub_probes.loader import (
    ProviderPlan,
    beijing_today,
    build_plan,
    filter_plan,
    load_probe_files,
)
from tapehub_probes.logging_setup import active_masker, configure_streams, setup_logging
from tapehub_probes.raw import check_local_requires
from tapehub_probes.redact import SecretMasker, redact, truncate
from tapehub_probes.report import (
    EVIDENCE_KIND,
    EVIDENCE_SCHEMA_VERSION,
    ProviderResult,
    RunEvidence,
    reserve_result_paths,
    totals_of,
    write_results,
)
from tapehub_probes.runner import build_context, dry_run_result, local_env_names, run_provider_probe
from tapehub_probes.schema import BEIJING, ProbeFile

logger = logging.getLogger(__name__)

EXIT_OK = 0
EXIT_FAILED = 1
EXIT_CONFIG = 2

ENV_BASE_URL = "TAPEHUB_PROBES_BASE_URL"
ENV_API_KEY = "TAPEHUB_PROBES_API_KEY"
DEFAULT_BASE_URL = "http://127.0.0.1:8000"
DEFAULT_CASES_DIR = Path("cases")
DEFAULT_SNAPSHOT = Path("snapshots/capabilities.json")
DEFAULT_RESULTS_DIR = Path("results")

NOT_RUN_INTERRUPTED = "运行被中断，本 Provider 段未执行"
INTERRUPTED_WITHOUT_RESULT = "运行被中断，本 Provider 段未取得结果"


# ---------------------------------------------------------------------------
# 配置
# ---------------------------------------------------------------------------


def parse_env_file(path: Path) -> dict[str, str]:
    """解析显式指定的 KEY=VALUE 文件（支持注释、``export`` 前缀与成对引号）。

    只在用户传入 ``--env-file`` 时调用：本项目不自动读取任何 ``.env``。
    """
    path = Path(path)
    try:
        lines = path.read_text(encoding="utf-8").splitlines()
    except OSError as exc:
        raise ConfigError(f"无法读取 --env-file {path}: {exc}") from exc
    values: dict[str, str] = {}
    for number, raw in enumerate(lines, start=1):
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("export "):
            line = line[len("export ") :].lstrip()
        key, separator, value = line.partition("=")
        key = key.strip()
        if not separator or not key:
            raise ConfigError(f"--env-file {path} 第 {number} 行不是 KEY=VALUE 形式")
        value = value.strip()
        if len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
            value = value[1:-1]
        else:
            # 未加引号的值允许行尾注释
            value = value.split(" #", 1)[0].rstrip()
        values[key] = value
    return values


@dataclass(frozen=True, slots=True)
class Settings:
    """目标 TapeHub 连接配置与变量查找函数。"""

    base_url: str
    api_key: str | None
    lookup: Callable[[str], str | None]


def build_settings(env_file: Path | None) -> Settings:
    """进程环境优先于 ``--env-file``；只读取本项目显式配置，不读网关或 adapter 的配置。"""
    file_values = parse_env_file(env_file) if env_file is not None else {}

    def lookup(name: str) -> str | None:
        value = os.environ.get(name)
        if value:
            return value
        return file_values.get(name)

    raw_url = lookup(ENV_BASE_URL) or DEFAULT_BASE_URL
    base_url = normalize_base_url(raw_url)
    api_key = (lookup(ENV_API_KEY) or "").strip() or None
    return Settings(base_url=base_url, api_key=api_key, lookup=lookup)


# ---------------------------------------------------------------------------
# 参数
# ---------------------------------------------------------------------------


def _parse_args(argv: list[str] | None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        prog="tapehub-probes",
        description="TapeHub Provider 数据探针：独立的开发与取证工具，不属于服务运行时",
    )
    _ = parser.add_argument("--version", action="version", version=f"tapehub-probes {__version__}")
    sub = parser.add_subparsers(dest="command", required=True)

    def common(target: argparse.ArgumentParser, *, filters: bool) -> None:
        _ = target.add_argument(
            "--cases-dir", type=Path, default=DEFAULT_CASES_DIR, help="探针文件目录（默认 ./cases）"
        )
        if filters:
            _ = target.add_argument(
                "--provider",
                action="append",
                default=[],
                metavar="NAME",
                help="只处理指定 Provider（可重复）",
            )
            _ = target.add_argument(
                "--case",
                action="append",
                default=[],
                metavar="ID",
                help="只处理精确匹配的 case id（可重复）",
            )
        _ = target.add_argument(
            "--env-file",
            type=Path,
            default=None,
            help="显式加载的 KEY=VALUE 文件；本项目不自动读取任何 .env",
        )

    p_list = sub.add_parser("list", help="展开 case 清单（零网络）")
    common(p_list, filters=True)
    _ = p_list.add_argument(
        "--capabilities",
        type=Path,
        default=None,
        help="能力目录快照（默认 ./snapshots/capabilities.json；list 不访问网络）",
    )

    p_snapshot = sub.add_parser(
        "snapshot", help="抓取目标 TapeHub 的本地能力目录（不访问行情上游）"
    )
    common(p_snapshot, filters=False)
    _ = p_snapshot.add_argument(
        "--output", type=Path, default=DEFAULT_SNAPSHOT, help="快照输出路径"
    )

    p_run = sub.add_parser("run", help="执行探针（真实运行消耗上游配额，必须 --yes）")
    common(p_run, filters=True)
    _ = p_run.add_argument(
        "--dry-run", action="store_true", help="零网络预演：只打印计划，不发任何请求"
    )
    _ = p_run.add_argument("--yes", action="store_true", help="确认发起真实行情 / SDK 调用")
    _ = p_run.add_argument(
        "--capabilities",
        type=Path,
        default=None,
        help=(
            "dry-run：离线目录快照（默认 ./snapshots/capabilities.json）；"
            "真跑：比对锚点，在线目录必须与该快照一致，否则以退出码 2 中止"
        ),
    )
    _ = p_run.add_argument(
        "--results-dir", type=Path, default=DEFAULT_RESULTS_DIR, help="结果输出目录"
    )
    _ = p_run.add_argument("-v", "--verbose", action="store_true", help="控制台输出 DEBUG 级细节")
    _ = p_run.add_argument(
        "--log-file",
        type=Path,
        default=None,
        help="真实运行的完整日志落盘路径（恒为 DEBUG 全量；dry-run 不可用）",
    )
    return parser.parse_args(argv)


def _select(probes: dict[str, ProbeFile], names: list[str]) -> list[ProbeFile]:
    """按 ``--provider`` 选择；未命中的名字是配置错误（不得静默空跑）。"""
    if not names:
        return list(probes.values())
    unknown = [name for name in names if name not in probes]
    if unknown:
        raise ConfigError(f"--provider 未命中任何探针文件：{unknown}（可用：{sorted(probes)}）")
    ordered: list[str] = []
    for name in names:
        if name not in ordered:
            ordered.append(name)
    return [probes[name] for name in ordered]


class _ListArgs(Protocol):
    provider: list[str]
    cases_dir: Path
    capabilities: Path | None
    case: list[str]


class _SnapshotArgs(Protocol):
    output: Path


class _RunArgs(_ListArgs, Protocol):
    yes: bool
    dry_run: bool
    log_file: Path | None
    verbose: bool
    results_dir: Path


class _MainArgs(_RunArgs, Protocol):
    command: str
    env_file: Path | None
    output: Path


def _planned(probe: ProbeFile, catalog: Catalog, case_ids: list[str]) -> ProviderPlan:
    """展开执行计划并应用精确 case 过滤。"""
    plan = build_plan(probe, catalog.get(probe.probe), today=beijing_today())
    if case_ids:
        plan = filter_plan(plan, case_ids)
    return plan


def _offline_catalog(path: Path | None) -> Catalog:
    """list / dry-run 的目录来源：显式快照或默认快照；绝不回退到网络。"""
    resolved = path if path is not None else DEFAULT_SNAPSHOT
    if not resolved.is_file():
        raise ConfigError(
            f"list / dry-run 需要能力目录快照，但 {resolved} 不存在：请先执行 "
            + "`tapehub-probes snapshot`，或用 --capabilities 指定（dry-run 不访问网络）"
        )
    catalog = load_snapshot(resolved)
    if path is None:
        print(
            f"目录来源：默认快照 {resolved}（采集于 {catalog.captured_at.isoformat()}，"
            + f"目标 {safe_base_url(catalog.base_url)}；离线，不访问网络）"
        )
    return catalog


# ---------------------------------------------------------------------------
# list
# ---------------------------------------------------------------------------


def _print_plan(plan: ProviderPlan) -> None:
    probe = plan.probe
    pacing = probe.pacing
    print(
        f"=== {probe.probe}（pacing {pacing.call_interval_s:g}s / 超时 {pacing.timeout_s:g}s "
        + f"/ 文件预算 {pacing.max_calls}）==="
    )
    view = plan.view
    if view is None:
        print("  目录：不在目标能力目录中")
    else:
        print(f"  目录：enabled={str(view.enabled).lower()}，声明能力 {len(view.capabilities)} 条")
    if plan.chain_skip_reason:
        print(f"  chain 整体跳过：{plan.chain_skip_reason}")
    for case in plan.chain_cases:
        mark = (
            f"SKIP: {case.skip_reason}"
            if case.skipped
            else f"{case.expected_calls} 次公共 API 操作"
        )
        print(f"  [chain]   {case.case_id:<50} {case.kind.value:<20} {case.instrument:<26} {mark}")
    for item in plan.raw_cases:
        spec = item.spec
        print(
            f"  [raw]     {spec.id:<50} {'raw':<20} {spec.module:<26} "
            + f"{item.expected_calls} 次本地 SDK 调用"
        )
    for item in plan.connection_cases:
        spec = item.spec
        print(
            f"  [conn]    {spec.id:<50} {'connection':<20} {spec.module:<26} "
            + f"{item.instances} 实例 / {item.expected_calls} 次本地 SDK 调用"
        )
    planned_public = plan.planned_public_api_ops()
    planned_local = plan.planned_local_sdk_calls()
    print(
        f"  合计：计划最坏公共 API 操作 {planned_public} 次 + 本地 SDK 调用 {planned_local} 次"
        + f"（文件预算 {pacing.max_calls}）"
    )
    for warning in plan.warnings:
        print(f"  告警：{warning}")


def cmd_list(args: _ListArgs, settings: Settings) -> int:
    available_probes = load_probe_files(args.cases_dir)
    probes = _select(available_probes, args.provider)
    catalog = _offline_catalog(args.capabilities)
    if _requires_full_case_coverage(args):
        _check_case_coverage(catalog, frozenset(available_probes))
    for probe in probes:
        plan = _planned(probe, catalog, args.case)
        _print_plan(plan)
        for _group, item in (
            *[("raw", entry) for entry in plan.raw_cases],
            *[("connection", entry) for entry in plan.connection_cases],
        ):
            # list 不导入任何 SDK：只报告环境变量前提（extras 记为未检查）
            _status, missing = check_local_requires(
                item.spec.requires, lookup_env=settings.lookup, probe_modules=False
            )
            if missing:
                print(f"    前提缺失（将跳过 {item.spec.id}）：{', '.join(missing)}")
    return EXIT_OK


# ---------------------------------------------------------------------------
# snapshot
# ---------------------------------------------------------------------------


def _requires_full_case_coverage(args: _ListArgs) -> bool:
    return not args.provider and args.cases_dir.resolve() == DEFAULT_CASES_DIR.resolve()


def _check_case_coverage(catalog: Catalog, case_providers: frozenset[str]) -> None:
    uncased = sorted(set(catalog.views) - case_providers)
    if uncased:
        raise ConfigError(f"目标目录中的 Provider 缺少 case 文件：{uncased}")


async def _fetch_online_catalog(client: TapeHubClient) -> Catalog:
    """在线目录：``/health`` 为部署版本证据（失败不致命），``/v1/capabilities`` 必须成功。"""
    health, note = await client.health()
    if note:
        logger.warning("  [warn     ] %s", note)
    try:
        response = await client.capabilities()
    except CallError as exc:
        raise ConfigError(
            f"无法获取目标 TapeHub 能力目录：{exc.code}（HTTP {exc.http_status}）：{exc.message}"
        ) from exc
    return catalog_from_response(
        response, base_url=client.base_url, health=health, health_note=note
    )


async def _snapshot(settings: Settings, output: Path) -> Catalog:
    client = TapeHubClient(settings.base_url, api_key=settings.api_key)
    try:
        catalog = await _fetch_online_catalog(client)
    finally:
        await client.aclose()
    path = write_snapshot(output, catalog)
    logger.info("能力目录快照已写入：%s", path)
    logger.info(
        "目标 %s，%d 个 Provider，目录摘要 %s",
        safe_base_url(catalog.base_url),
        len(catalog.views),
        catalog.digest,
    )
    providers = cast(dict[str, dict[str, object]], catalog.summary()["providers"])
    for name, summary in providers.items():
        logger.info(
            "  - %-12s enabled=%-5s 能力 %d 条",
            name,
            str(summary["enabled"]).lower(),
            summary["capabilities"],
        )
    logger.info("snapshot 只读取本地能力目录，未访问任何行情上游。")
    return catalog


def cmd_snapshot(args: _SnapshotArgs, settings: Settings) -> int:
    setup_logging(masker=SecretMasker([settings.api_key or ""]))
    _ = asyncio.run(_snapshot(settings, args.output))
    return EXIT_OK


# ---------------------------------------------------------------------------
# run
# ---------------------------------------------------------------------------


@dataclass(slots=True)
class _Outcome:
    """一个探针段的产物：结果、所依据的目录摘要与执行计划。"""

    result: ProviderResult
    catalog: dict[str, object] | None
    plan: ProviderPlan | None


async def _close_client(client: TapeHubClient) -> bool:
    """释放探针段的客户端；返回「关闭期间是否收到中断」。

    关闭动作受 ``asyncio.shield`` 保护：中断恰好落在这一步时，本次 await 立即抛
    ``CancelledError``，但关闭在受保护的任务里照常跑完（这里等它结束），由调用方
    按中断上报。关闭自身的异常只记录，不掩盖正在传播的原始异常。
    """
    closing = asyncio.ensure_future(client.aclose())
    try:
        await asyncio.shield(closing)
    except asyncio.CancelledError:
        with contextlib.suppress(Exception):
            await closing
        task = asyncio.current_task()
        if task is not None and task.cancelling() > 0:
            # 这一次取消已被吸收并转为显式的中断上报，恢复任务的中立状态
            _ = task.uncancel()
        return True
    except Exception as exc:  # noqa: BLE001 - 关闭失败不得掩盖原始结果或异常
        logger.warning("  [warn     ] 释放 TapeHub 客户端失败：%s: %s", type(exc).__name__, exc)
    return False


async def _run_section(
    probe: ProbeFile,
    settings: Settings,
    case_ids: list[str],
    pinned: Catalog | None,
    case_providers: frozenset[str] | None = None,
) -> _Outcome:
    """单个 Provider 段：独立事件循环内取在线目录 → 展开 → 执行，全程保证释放客户端。"""
    client = TapeHubClient(
        settings.base_url, api_key=settings.api_key, timeout=probe.pacing.timeout_s
    )
    try:
        catalog = await _fetch_online_catalog(client)
        if case_providers is not None:
            _check_case_coverage(catalog, case_providers)
        if pinned is not None:
            _check_pin(probe.probe, catalog, pinned)
        plan = _planned(probe, catalog, case_ids)
        for warning in plan.warnings:
            logger.warning("  [warn     ] %s", warning)
        context = build_context(plan, client, env_lookup=settings.lookup)
        try:
            result = await run_provider_probe(context)
        except SectionInterrupted as exc:
            raise SectionInterrupted(exc.result, catalog=catalog.summary(), plan=plan) from None
    except BaseException:
        _ = await _close_client(client)
        raise
    if await _close_client(client):
        # 探针已跑完，但释放连接时收到中断：结果保留并按「已中断」上报，
        # 调用方据此不再启动下一段
        raise SectionInterrupted(result, catalog=catalog.summary(), plan=plan)
    return _Outcome(result, catalog.summary(), plan)


def _check_pin(provider: str, online: Catalog, pinned: Catalog) -> None:
    """真跑的 ``--capabilities`` 只是比对锚点：在线目录必须与快照一致。"""
    live = online.get(provider)
    expected = pinned.get(provider)
    if live is None or expected is None:
        same = live is expected
    else:
        same = catalog_digest([live]) == catalog_digest([expected])
    if not same:
        raise ConfigError(
            f"{provider}：在线能力目录与 --capabilities 快照不一致（目标部署可能已变更）。"
            + "真跑不会用旧快照代替在线目录；请重新 snapshot 或去掉 --capabilities"
        )


def _not_run(provider: str, moment: dt.datetime, reason: str) -> ProviderResult:
    return ProviderResult(
        provider=provider,
        started_at=moment,
        finished_at=moment,
        catalog_present=False,
        aborted=reason,
    )


def _validate_run_mode(args: _RunArgs) -> None:
    """在读取配置或文件之前确认运行模式与副作用边界。"""
    if args.dry_run and args.yes:
        raise ConfigError("--dry-run 与 --yes 互斥：预演不加 --yes，真跑不加 --dry-run")
    if not args.dry_run and not args.yes:
        raise ConfigError(
            "探针将发起真实行情 / SDK 调用并消耗上游配额；确认请加 --yes，零网络预演请加 --dry-run"
        )
    if args.dry_run and args.log_file is not None:
        raise ConfigError("--dry-run 不落盘任何文件，不能与 --log-file 同用")


def cmd_run(args: _RunArgs, settings: Settings) -> int:
    available_probes = load_probe_files(args.cases_dir)
    case_providers = frozenset(available_probes) if _requires_full_case_coverage(args) else None
    probes = _select(available_probes, args.provider)
    secrets = [settings.api_key or ""]
    secrets += [settings.lookup(name) or "" for probe in probes for name in local_env_names(probe)]
    masker = SecretMasker(secrets)
    setup_logging(verbose=args.verbose, log_file=args.log_file, masker=masker)
    started = dt.datetime.now(BEIJING)

    if args.dry_run:
        # 零网络：不构造 HTTP 客户端、不调用 /health、不导入可选 SDK
        catalog = _offline_catalog(args.capabilities)
        if case_providers is not None:
            _check_case_coverage(catalog, case_providers)
        logger.info("=== dry-run：目录来源为离线快照，不访问网络 ===")
        for probe in probes:
            result = dry_run_result(_planned(probe, catalog, args.case), env_lookup=settings.lookup)
            for warning in result.warnings:
                logger.warning("  [warn     ] %s", warning)
            for case in result.cases:
                logger.info("  [dry-run  ] %-18s %s %s", case.kind, case.case_id, case.reason)
            logger.info(
                "  %s：计划最坏公共 API 操作 %d 次 + 本地 SDK 调用 %d 次（文件预算 %d）",
                probe.probe,
                result.budget["planned_public_api_ops"],
                result.budget["planned_local_sdk_calls"],
                probe.pacing.max_calls,
            )
        return EXIT_OK

    pinned = load_snapshot(args.capabilities) if args.capabilities is not None else None
    if pinned is not None:
        logger.info("--capabilities 仅作比对锚点：目录仍取自在线响应，且必须与快照一致")

    # 运行开始即原子预留唯一输出路径对：同秒并行运行各自保留证据，本运行的
    # 分段更新与最终落盘复用同一路径（见 docs/probes.md 结果产物）
    paths = reserve_result_paths(args.results_dir, started)

    outcomes: list[_Outcome] = []
    pending: list[ProbeFile] = []
    interrupted = False
    config_error: ConfigError | None = None

    def evidence_snapshot(final: bool) -> RunEvidence:
        finished = dt.datetime.now(BEIJING)
        results = [outcome.result for outcome in outcomes]
        if final and interrupted:
            results.extend(
                _not_run(probe.probe, finished, NOT_RUN_INTERRUPTED) for probe in pending
            )
        elif final and config_error is not None:
            results.extend(
                _not_run(probe.probe, finished, "未执行：前序 Provider 段配置错误中止了运行")
                for probe in pending
            )
        section_digests = {
            outcome.result.provider: outcome.catalog["digest"]
            for outcome in outcomes
            if outcome.catalog is not None
        }
        first_catalog = next(
            (outcome.catalog for outcome in outcomes if outcome.catalog is not None), None
        )
        catalog_summary: dict[str, object] = dict(first_catalog or {})
        catalog_summary["base_url"] = safe_base_url(settings.base_url)
        catalog_summary["section_digests"] = section_digests
        if first_catalog is None:
            catalog_summary["origin"] = "online"
            catalog_summary["note"] = "未取得在线目录（所有探针段都在取目录前后中止）"
        exit_code = (
            EXIT_FAILED
            if (interrupted or any(p.has_failed or p.aborted for p in results))
            else EXIT_OK
        )
        if config_error is not None:
            exit_code = EXIT_CONFIG
        evidence = RunEvidence(
            kind=EVIDENCE_KIND,
            schema_version=EVIDENCE_SCHEMA_VERSION,
            mode="run",
            started_at=started,
            finished_at=finished,
            target={
                "base_url": safe_base_url(settings.base_url),
                "api_key_configured": settings.api_key is not None,
            },
            catalog=catalog_summary,
            interrupted=interrupted,
            exit_code=exit_code,
            providers=results,
        )
        evidence.totals = totals_of(results)
        return evidence

    for index, probe in enumerate(probes):
        pending = probes[index + 1 :]
        logger.info("=== 运行探针：%s（真实调用）===", probe.probe)
        try:
            outcomes.append(
                asyncio.run(_run_section(probe, settings, args.case, pinned, case_providers))
            )
        except SectionInterrupted as exc:
            interrupted = True
            outcomes.append(
                _Outcome(
                    cast(ProviderResult, exc.result),
                    cast("dict[str, object] | None", exc.catalog),
                    cast("ProviderPlan | None", exc.plan),
                )
            )
            break
        except ConfigError as exc:
            config_error = exc
            outcomes.append(
                _Outcome(
                    _not_run(probe.probe, dt.datetime.now(BEIJING), f"配置错误：{exc}"), None, None
                )
            )
            break
        except (KeyboardInterrupt, asyncio.CancelledError):
            # 中断落在 case 执行之外（取目录、展开计划）：本段没有可用结果，
            # 但仍要落盘已得证据并如实标注
            interrupted = True
            outcomes.append(
                _Outcome(
                    _not_run(probe.probe, dt.datetime.now(BEIJING), INTERRUPTED_WITHOUT_RESULT),
                    None,
                    None,
                )
            )
            break
        logger.info(
            "  %s 判定统计：%s",
            probe.probe,
            outcomes[-1].result.verdict_counts(),
        )
        try:
            _ = write_results(evidence_snapshot(False), paths)
        except KeyboardInterrupt:
            interrupted = True
            break

    evidence = evidence_snapshot(True)
    exit_code = evidence.exit_code
    previous_int = signal.getsignal(signal.SIGINT)
    previous_term = signal.getsignal(signal.SIGTERM)
    _ = signal.signal(signal.SIGINT, signal.SIG_IGN)
    _ = signal.signal(signal.SIGTERM, signal.SIG_IGN)
    try:
        json_path, md_path = write_results(evidence, paths)
    finally:
        _ = signal.signal(signal.SIGINT, previous_int)
        _ = signal.signal(signal.SIGTERM, previous_term)
    logger.info("JSON 证据：%s", json_path)
    logger.info("Markdown 报告：%s", md_path)
    logger.info("判定统计：%s", evidence.totals["verdicts"])
    logger.info(
        "调用统计：公共 API 操作 %d 次，本地 SDK 调用 %d 次（释放 %d 次）",
        evidence.totals["public_api_ops"],
        evidence.totals["local_sdk_calls"],
        evidence.totals["release_calls"],
    )
    if interrupted:
        logger.error("运行被中断：结果不完整，未执行的 case 以 skipped 入报告。")
    if config_error is not None:
        logger.error("配置错误中止了运行：%s", config_error)
    logger.info("退出码：%d", exit_code)
    return exit_code


# ---------------------------------------------------------------------------
# 入口
# ---------------------------------------------------------------------------


def _raise_keyboard_interrupt(_signum: int, _frame: FrameType | None) -> None:
    raise KeyboardInterrupt


def main(argv: list[str] | None = None) -> int:
    configure_streams()
    try:
        args = cast(_MainArgs, cast(object, _parse_args(argv)))
    except SystemExit as exc:  # argparse 的用法错误 / --help
        return int(exc.code or 0)
    try:
        if args.command in ("list", "run") and args.case and not args.provider:
            raise ConfigError("--case 必须与 --provider 同时使用")
        if args.command == "run":
            _validate_run_mode(args)
        settings = build_settings(args.env_file)
        if args.command == "list":
            return cmd_list(args, settings)
        if args.command == "snapshot":
            return cmd_snapshot(args, settings)
        if not args.dry_run:
            previous_term = signal.getsignal(signal.SIGTERM)
            _ = signal.signal(signal.SIGTERM, _raise_keyboard_interrupt)
            try:
                return cmd_run(args, settings)
            finally:
                _ = signal.signal(signal.SIGTERM, previous_term)
        return cmd_run(args, settings)
    except ConfigError as exc:
        detail = truncate(redact(str(exc), active_masker()), 300)
        print(f"错误：{detail}", file=sys.stderr)
        return EXIT_CONFIG
    except KeyboardInterrupt:
        # 运行中的中断已在 cmd_run 内落盘为证据；落到这里的是取目录、展开计划等阶段
        print("运行被中断。", file=sys.stderr)
        return EXIT_FAILED
    except Exception as exc:
        logger.debug("探针框架异常回溯", exc_info=True)
        detail = truncate(redact(str(exc), active_masker()), 300)
        hint = "（加 -v 查看回溯）" if args.command == "run" else ""
        print(f"探针框架异常：{detail}{hint}", file=sys.stderr)
        return EXIT_FAILED


if __name__ == "__main__":
    sys.exit(main())
