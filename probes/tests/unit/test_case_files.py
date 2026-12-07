"""十份 Provider 用例的离线冒烟测试：按随仓库分发的样例目录展开，校验结构与预算。

样例目录只是离线替身（见 tests/fixtures/README.md）；这里的断言把「今天」固定为常量
``TODAY``，避免用例里的合约到期后测试随时间失效。
"""

from __future__ import annotations

import datetime as dt
from pathlib import Path

import pytest

from tapehub_probes.catalog import Catalog, load_snapshot
from tapehub_probes.loader import ProviderPlan, build_plan, load_probe_files
from tapehub_probes.raw import check_local_requires
from tapehub_probes.runner import dry_run_result
from tapehub_probes.schema import CONTRACT_ASSET_TYPES, LOCAL_ENV_PREFIX, CaseKind, ProbeFile

ROOT = Path(__file__).resolve().parents[2]
CASES_DIR = ROOT / "cases"
FIXTURE = ROOT / "tests" / "fixtures" / "catalog_sample.json"
TODAY = dt.date(2026, 11, 24)

# (chain case 数, raw case 数, connection case 数, 计划最坏调用数, 文件预算)
EXPECTED = {
    "akshare": (129, 1, 0, 422, 480),
    "alphafeed": (109, 2, 0, 196, 220),
    "baostock": (102, 3, 0, 258, 260),
    "futunn": (318, 1, 0, 1619, 1700),
    "ths": (56, 1, 0, 94, 120),
    "tickflow": (115, 1, 0, 338, 360),
    "tiingo": (16, 1, 0, 109, 120),
    "tqsdk": (307, 0, 2, 771, 800),
    "tushare": (82, 1, 0, 254, 300),
    "twelvedata": (140, 2, 0, 272, 320),
}
SSE_PROVIDERS = {"tiingo", "twelvedata", "tqsdk"}
# TapeHub 部署侧的凭据变量名：探针用例绝不能引用
DEPLOYMENT_SECRETS = (
    "TAPEHUB_THS_API_KEY",
    "TAPEHUB_TUSHARE_TOKEN",
    "TAPEHUB_TIINGO_API_KEY",
    "TAPEHUB_FUTUNN_APP_KEY",
    "TAPEHUB_TQSDK_AUTH_USER",
)


@pytest.fixture(scope="module")
def catalog() -> Catalog:
    return load_snapshot(FIXTURE)


@pytest.fixture(scope="module")
def files() -> dict[str, ProbeFile]:
    return load_probe_files(CASES_DIR)


@pytest.fixture(scope="module")
def plans(catalog: Catalog, files: dict[str, ProbeFile]) -> dict[str, ProviderPlan]:
    return {
        name: build_plan(probe, catalog.get(name), today=TODAY) for name, probe in files.items()
    }


def test_case_files_match_expected_coverage(files: dict[str, ProbeFile]) -> None:
    assert set(files) == set(EXPECTED)


def test_every_plan_expands_within_its_file_budget(plans: dict[str, ProviderPlan]) -> None:
    for name, plan in plans.items():
        chain, raw, connection, planned, budget = EXPECTED[name]
        counts = (len(plan.chain_cases), len(plan.raw_cases), len(plan.connection_cases))
        assert counts == (chain, raw, connection), name
        worst = plan.planned_public_api_ops() + plan.planned_local_sdk_calls()
        assert worst == planned <= budget == plan.probe.pacing.max_calls, name
        assert plan.chain_skip_reason is None, name


def test_every_chain_case_names_an_explicit_variant_and_interval(
    plans: dict[str, ProviderPlan],
) -> None:
    for name, plan in plans.items():
        assert plan.chain_cases and plan.provider == name, name
        for case in plan.chain_cases:
            assert case.variant and case.variant != "auto", (name, case.case_id)
            if case.kind == CaseKind.AVAILABILITY:
                assert case.interval is not None and case.adjust is not None, case.case_id
            if case.kind in (CaseKind.QUOTE, CaseKind.STREAM):
                assert case.interval is None and case.adjust is None, case.case_id


def test_stream_cases_only_where_sse_is_declared(
    catalog: Catalog, plans: dict[str, ProviderPlan]
) -> None:
    for name, plan in plans.items():
        declares_sse = any(
            capability.data_type == "quotes" and "sse" in capability.delivery
            for capability in catalog.get(name).capabilities
        )
        assert declares_sse == (name in SSE_PROVIDERS), name
        quotes = [case.target_key for case in plan.chain_cases if case.kind == CaseKind.QUOTE]
        streams = [case.target_key for case in plan.chain_cases if case.kind == CaseKind.STREAM]
        # 声明了 sse 的 Provider：每个快照目标各有一条流 case；未声明的 Provider 没有流 case
        assert streams == (quotes if declares_sse else []), name


def test_quote_cases_follow_declared_quote_capabilities(
    catalog: Catalog, plans: dict[str, ProviderPlan]
) -> None:
    for name, plan in plans.items():
        declared = [cap for cap in catalog.get(name).capabilities if cap.data_type == "quotes"]
        quoted = [case for case in plan.chain_cases if case.kind == CaseKind.QUOTE]
        assert bool(quoted) == bool(declared), name
        for case in quoted:
            assert any(
                case.asset_type in cap.asset_types and case.market in cap.markets
                for cap in declared
            ), (name, case.case_id)


def test_akshare_exchange_scopes_remove_unsupported_cases(plans: dict[str, ProviderPlan]) -> None:
    case_ids = set(plans["akshare"].case_ids())
    assert "stock@CN-BSE-P1D-none-eastmoney" in case_ids
    assert "stock@CN-BSE-P1D-none-sina" in case_ids
    assert "index@CN-BSE-P1D-none-eastmoney" in case_ids
    assert not any("tencent" in case_id and "CN-BSE" in case_id for case_id in case_ids)
    assert not any("sina" in case_id and "index@CN-BSE" in case_id for case_id in case_ids)
    assert not any(case.skipped for case in plans["akshare"].chain_cases)


def test_no_provider_needs_manual_exchange_skips(plans: dict[str, ProviderPlan]) -> None:
    for name, plan in plans.items():
        explicit = [
            case for case in plan.chain_cases if "explicit skip" in (case.skip_reason or "")
        ]
        assert not explicit, name


def test_undeclared_adjust_diff_cases_stay_visible_as_skipped(
    plans: dict[str, ProviderPlan],
) -> None:
    """tqsdk 分钟族未声明复权：对应 adjust_diff case 以带原因的 skipped 留痕，而不是消失。"""
    skipped = [case for case in plans["tqsdk"].chain_cases if case.skipped]
    assert len(skipped) == 18
    assert {case.kind for case in skipped} == {CaseKind.ADJUST_DIFF}
    assert all("is not declared" in (case.skip_reason or "") for case in skipped)


def test_contract_like_targets_declare_expiry_and_never_carry_history_depth(
    files: dict[str, ProbeFile],
) -> None:
    for name, probe in files.items():
        history = probe.chain.history_depth if probe.chain is not None else None
        history_assets = (
            {ref.asset_type for ref in history.targets} if history is not None else set()
        )
        assert not history_assets & CONTRACT_ASSET_TYPES, name
        for key, target in probe.targets.items():
            asset_type = key.split("@", 1)[0]
            assert (target.expires is not None) == (asset_type in CONTRACT_ASSET_TYPES), (name, key)


def test_local_credentials_use_the_probe_namespace(files: dict[str, ProbeFile]) -> None:
    for name, probe in files.items():
        for case in (*probe.raw, *probe.connection):
            for variable in case.requires.env:
                assert variable.startswith(LOCAL_ENV_PREFIX) and len(variable) > len(
                    LOCAL_ENV_PREFIX
                ), (
                    name,
                    case.id,
                )
    serialized = "\n".join(probe.model_dump_json() for probe in files.values())
    for deployment_secret in DEPLOYMENT_SECRETS:
        assert deployment_secret not in serialized, deployment_secret


def test_every_managed_client_declares_how_to_close(files: dict[str, ProbeFile]) -> None:
    for name, probe in files.items():
        for case in probe.raw:
            if case.client is not None:
                assert case.close is not None and case.close.method, (name, case.id)
        for case in probe.connection:
            assert case.close.method and case.close.target is None, (name, case.id)
            assert case.first_call.method and case.first_call.target is None, (name, case.id)
            assert 1 <= case.rounds * case.concurrent <= probe.connection_budget.max_instances


def test_error_fingerprints_are_observe_only(files: dict[str, ProbeFile]) -> None:
    """错误指纹与负闸门类 raw 用例一律只观察，不把上游错误形态当成断言。"""
    for name, probe in files.items():
        for case in probe.raw:
            if case.expect.status == "error":
                assert case.assert_ is False, (name, case.id)


def test_limit_truncation_cases_are_observe_only(plans: dict[str, ProviderPlan]) -> None:
    """limit_truncation 只描述公共链路，不对上游上限设断言。"""
    found = 0
    for name, plan in plans.items():
        page_limit = plan.probe.chain.page_limit
        for case in plan.chain_cases:
            if case.kind == CaseKind.LIMIT_TRUNCATION:
                found += 1
                assert case.expect_partial is None and case.request_limit == page_limit, (
                    name,
                    case.case_id,
                )
    assert found == 5  # ths / tqsdk / tushare 各 1，twelvedata 2


def test_history_depth_cases_carry_a_usable_declaration(plans: dict[str, ProviderPlan]) -> None:
    """声明复核的输入必须来自目标目录的 history（start 或 retention_days）。

    判定只看实测首根（first_bar）。
    """
    found = 0
    for name, plan in plans.items():
        for case in plan.chain_cases:
            if case.kind != CaseKind.HISTORY_DEPTH or case.skipped:
                continue
            found += 1
            declared = case.declared_history
            assert declared is not None, (name, case.case_id)
            assert declared.start is not None or declared.retention_days is not None, (
                name,
                case.case_id,
            )
            assert case.expected_calls == plan.probe.chain.history_depth.max_calls, case.case_id
    assert found > 50


def test_dry_run_over_every_provider_needs_no_credentials(plans: dict[str, ProviderPlan]) -> None:
    for name, plan in plans.items():
        result = dry_run_result(plan, env_lookup=lambda _variable: None)
        assert result.cases and all(case.verdict == "skipped" for case in result.cases), name
        assert result.budget["public_api_ops"] == 0 and result.budget["local_sdk_calls"] == 0, name
        assert result.aborted is None and not result.has_failed, name
        assert result.budget["planned_public_api_ops"] == plan.planned_public_api_ops(), name


def test_local_requirements_report_missing_names_not_values(plans: dict[str, ProviderPlan]) -> None:
    for name, plan in plans.items():
        for item in (*plan.raw_cases, *plan.connection_cases):
            status, missing = check_local_requires(
                item.spec.requires, lookup_env=lambda _variable: None, probe_modules=False
            )
            assert set(status) == {"extras", "env"}
            assert all(value is None for value in status["extras"].values())  # dry-run 不探测模块
            assert missing == list(item.spec.requires.env), (name, item.spec.id)


def test_every_case_is_accounted_for_exactly_once(plans: dict[str, ProviderPlan]) -> None:
    seen: set[tuple[str, str]] = set()
    for name, plan in plans.items():
        for case_id in plan.case_ids():
            assert (name, case_id) not in seen, (name, case_id)
            seen.add((name, case_id))
    assert len(seen) == sum(
        chain + raw + connection for chain, raw, connection, _planned, _budget in EXPECTED.values()
    )
