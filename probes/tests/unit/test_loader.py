"""loader 单元测试：文件加载、声明展开、分析探针展开、skip、到期与孤儿校验。"""

from __future__ import annotations

import datetime as dt
from pathlib import Path
from typing import Any

import pytest

from support import (
    DEMO_VIEW,
    INSTRUMENT,
    MULTI_VIEW,
    NOW,
    capability,
    interval,
    merge,
    plan_for,
    probe_document,
)
from tapehub_probes.errors import ConfigError
from tapehub_probes.loader import (
    EXPIRY_WARN_DAYS,
    ProviderPlan,
    day_end,
    day_start,
    filter_plan,
    load_probe_file,
    load_probe_files,
)
from tapehub_probes.schema import BEIJING, CaseKind

TODAY = NOW.date()
WINDOW = {"start": "2025-01-01", "end": "2025-12-31"}
STOCK = {
    "instrument": INSTRUMENT,
    "window": WINDOW,
    "min_bars": 3,
    "required_fields": ["close", "volume"],
}


def ids(plan: ProviderPlan, kind: CaseKind | None = None) -> list[str]:
    return [case.case_id for case in plan.chain_cases if kind is None or case.kind == kind]


def by_id(plan: ProviderPlan, case_id: str) -> Any:
    return next(case for case in plan.chain_cases if case.case_id == case_id)


def analysis_document(**chain: Any) -> dict[str, Any]:
    """只含分析探针的探针文件（关闭声明展开，便于逐项断言）。"""
    return probe_document(chain={"include_declared": False, **chain})


def daily_view(**overrides: Any) -> dict[str, Any]:
    """只声明 stock 日线 × none 的目录视图（可覆盖 adjustments / fields 等）。"""
    fields: dict[str, Any] = {
        "intervals": [interval("P1D", start="2010-01-01T00:00:00+08:00")],
        "adjustments": ["none"],
        **overrides,
    }
    return merge(DEMO_VIEW, {"capabilities": [capability("bars", **fields)]})


def raw_case(case_id: str = "raw-1") -> dict[str, Any]:
    return {
        "id": case_id,
        "module": "some_sdk",
        "call": [{"module_func": "fetch", "kwargs": {}}],
        "expect": {"status": "ok", "min_rows": 1},
    }


CONNECTION_CASE = {
    "id": "conn-1",
    "module": "some_sdk",
    "client": {"attr": "Client", "kwargs": {}},
    "first_call": {"method": "fetch", "kwargs": {}},
    "close": {"method": "close"},
    "rounds": 3,
}


# ---------------------------------------------------------------------------
# 时间口径
# ---------------------------------------------------------------------------


def test_bare_dates_map_to_beijing_day_boundaries() -> None:
    start = day_start(dt.date(2025, 1, 1))
    end = day_end(dt.date(2025, 12, 31))
    assert start == dt.datetime(2025, 1, 1, tzinfo=BEIJING)
    assert start.isoformat() == "2025-01-01T00:00:00+08:00"
    assert end == dt.datetime(2025, 12, 31, 23, 59, 59, 999999, tzinfo=BEIJING)
    case = by_id(plan_for(probe_document()), "stock-P1D-none-demo")
    assert case.window_start == start and case.window_end == end


# ---------------------------------------------------------------------------
# 声明内展开
# ---------------------------------------------------------------------------


def test_declared_cases_follow_catalog_matrix() -> None:
    plan = plan_for(probe_document())
    assert ids(plan, CaseKind.AVAILABILITY) == [
        "stock-PT1M-none-demo",
        "stock-P1D-none-demo",
        "stock-P1D-qfq-demo",
        "stock-P1D-hfq-demo",
    ]
    assert ids(plan, CaseKind.QUOTE) == ["quote-stock-demo"]
    assert ids(plan, CaseKind.STREAM) == ["stream-stock-demo"]
    assert [case.expected_calls for case in plan.chain_cases] == [1] * 6
    assert plan.chain_skip_reason is None and plan.warnings == []
    assert plan.planned_public_api_ops() == 6 and plan.planned_local_sdk_calls() == 0


def test_stream_cases_only_when_delivery_declares_sse() -> None:
    rest_only = merge(DEMO_VIEW, {"capabilities": [capability("quotes", delivery=["rest"])]})
    plan = plan_for(probe_document(), rest_only)
    assert ids(plan, CaseKind.QUOTE) == ["quote-stock-demo"]
    assert ids(plan, CaseKind.STREAM) == []


def test_include_declared_false_disables_declared_cases() -> None:
    plan = plan_for(probe_document(chain={"include_declared": False}))
    assert plan.chain_cases == []


def test_exchange_qualified_targets_are_additional_targets() -> None:
    szse = {**STOCK, "instrument": "CN-SZSE-000001", "required_fields": ["close"]}
    bse = {**STOCK, "instrument": "CN-BSE-920000", "required_fields": ["close"]}
    document = probe_document(
        targets={
            "stock": None,
            "stock@CN": {**STOCK, "required_fields": ["close"]},
            "stock@CN-SZSE": szse,
            "stock@CN-BSE": bse,
        }
    )
    plan = plan_for(document)
    daily = [case for case in plan.chain_cases if case.interval == "P1D" and case.adjust == "none"]
    assert [case.target_key for case in daily] == ["stock@CN", "stock@CN-SZSE", "stock@CN-BSE"]
    assert [case.instrument for case in daily] == [INSTRUMENT, "CN-SZSE-000001", "CN-BSE-920000"]
    assert [(case.market, case.exchange) for case in daily] == [
        ("CN", "SSE"),
        ("CN", "SZSE"),
        ("CN", "BSE"),
    ]
    assert by_id(plan, "quote-stock@CN-SZSE-demo").instrument == "CN-SZSE-000001"
    assert by_id(plan, "stream-stock@CN-BSE-demo").asset_type == "stock"


def test_exchange_scope_filters_declared_and_analysis_cases() -> None:
    document = probe_document(
        targets={
            "stock": None,
            "stock@CN": STOCK,
            "stock@CN-BSE": {**STOCK, "instrument": "CN-BSE-920000"},
        },
        chain={
            "include_declared": True,
            "history_depth": {
                "targets": ["stock@CN", "stock@CN-BSE"],
                "earliest": "2020-01-01",
            },
        },
    )
    view = daily_view(exchanges={"CN": ["SSE", "SZSE"]})
    view["capabilities"].append(
        capability(
            "bars",
            variants=["other"],
            intervals=[interval("P1D", start="2010-01-01T00:00:00+08:00")],
            adjustments=["none"],
        )
    )
    plan = plan_for(document, view)
    assert ids(plan, CaseKind.AVAILABILITY) == [
        "stock@CN-P1D-none-demo",
        "stock@CN-P1D-none-other",
        "stock@CN-BSE-P1D-none-other",
    ]
    assert ids(plan, CaseKind.HISTORY_DEPTH) == [
        "history-depth-stock@CN-P1D-demo",
        "history-depth-stock@CN-P1D-other",
        "history-depth-stock@CN-BSE-P1D-other",
    ]


def test_exchange_scope_rejects_orphan_target() -> None:
    document = probe_document(
        targets={"stock": None, "stock@CN-BSE": {**STOCK, "instrument": "CN-BSE-920000"}}
    )
    with pytest.raises(ConfigError, match="孤儿 target"):
        plan_for(document, daily_view(exchanges={"CN": ["SSE", "SZSE"]}))


def test_bare_target_serves_as_market_base() -> None:
    assert by_id(plan_for(probe_document()), "stock-P1D-none-demo").target_key == "stock"


def test_required_field_not_declared_by_capability_is_skipped() -> None:
    plan = plan_for(probe_document(), daily_view(fields=["open", "close"]))
    case = by_id(plan, "stock-P1D-none-demo")
    assert case.skipped and "volume" in (case.skip_reason or "")
    assert plan.planned_public_api_ops() == 0


def test_case_dims_are_json_safe_strings() -> None:
    plan = plan_for(probe_document())
    assert by_id(plan, "stock-P1D-qfq-demo").dims() == {
        "asset_type": "stock",
        "target": "stock",
        "market": "CN",
        "exchange": "SSE",
        "instrument": INSTRUMENT,
        "variant": "demo",
        "interval": "P1D",
        "adjust": "qfq",
    }
    quote_dims = by_id(plan, "quote-stock-demo").dims()
    assert "interval" not in quote_dims and "adjust" not in quote_dims


def test_quotes_capability_with_dimensions_produces_warning() -> None:
    view = merge(
        DEMO_VIEW,
        {
            "capabilities": [
                capability("quotes", delivery=["rest", "sse"], intervals=[interval("P1D")])
            ]
        },
    )
    plan = plan_for(probe_document(), view)
    assert any("quotes 能力携带" in warning for warning in plan.warnings)
    assert ids(plan, CaseKind.QUOTE) == ["quote-stock-demo"]


# ---------------------------------------------------------------------------
# 分析探针展开
# ---------------------------------------------------------------------------


def test_adjust_diff_expands_over_interval_variant_and_pair() -> None:
    plan = plan_for(
        analysis_document(
            adjust_diff={
                "targets": ["stock"],
                "window": WINDOW,
                "pairs": [["none", "qfq"], ["none", "hfq"]],
            }
        )
    )
    assert ids(plan) == [
        "adjust-diff-stock-PT1M-none-vs-qfq-demo",
        "adjust-diff-stock-PT1M-none-vs-hfq-demo",
        "adjust-diff-stock-P1D-none-vs-qfq-demo",
        "adjust-diff-stock-P1D-none-vs-hfq-demo",
    ]
    assert by_id(plan, "adjust-diff-stock-PT1M-none-vs-qfq-demo").skip_reason == (
        "compared adjust 'qfq' is not declared"
    )
    active = by_id(plan, "adjust-diff-stock-P1D-none-vs-qfq-demo")
    assert active.skip_reason is None and active.expected_calls == 2
    assert active.compared_adjust == "qfq" and active.compare_fields == ("close",)
    assert active.window_end == day_end(dt.date(2025, 12, 31))
    assert plan.planned_public_api_ops() == 4


def test_adjust_diff_reports_missing_baseline() -> None:
    view = daily_view(adjustments=["qfq"])
    plan = plan_for(
        analysis_document(
            adjust_diff={"targets": ["stock"], "window": WINDOW, "intervals": ["P1D"]}
        ),
        view,
    )
    assert by_id(plan, "adjust-diff-stock-P1D-none-vs-qfq-demo").skip_reason == (
        "baseline adjust 'none' is not declared"
    )


def test_history_depth_expands_and_carries_declaration() -> None:
    plan = plan_for(
        analysis_document(
            history_depth={"targets": ["stock"], "earliest": "2000-01-01", "max_calls": 9}
        )
    )
    assert ids(plan) == ["history-depth-stock-PT1M-demo", "history-depth-stock-P1D-demo"]
    minute = by_id(plan, "history-depth-stock-PT1M-demo")
    daily = by_id(plan, "history-depth-stock-P1D-demo")
    assert minute.declared_history is not None and minute.declared_history.retention_days == 30
    assert daily.declared_history is not None
    assert daily.declared_history.start == dt.datetime(2010, 1, 1, tzinfo=BEIJING)
    assert daily.expected_calls == 9 and daily.window_start == day_start(dt.date(2000, 1, 1))
    assert daily.adjust == "none" and daily.expected_calls == 9


def test_history_depth_uses_first_declared_adjust_when_none_absent() -> None:
    view = merge(
        DEMO_VIEW,
        {
            "capabilities": [
                capability("bars", intervals=[interval("P1D")], adjustments=["qfq", "hfq"])
            ]
        },
    )
    plan = plan_for(
        analysis_document(history_depth={"targets": ["stock"], "earliest": "2000-01-01"}), view
    )
    assert by_id(plan, "history-depth-stock-P1D-demo").adjust == "qfq"


def test_limit_truncation_expands_per_variant_and_narrows_window() -> None:
    plan = plan_for(
        analysis_document(
            limit_truncation={
                "targets": ["stock"],
                "interval": "P1D",
                "max_range": "P1Y",
                "request_limit": 777,
            }
        )
    )
    case = by_id(plan, "limit-stock-P1D-demo")
    assert case.request_limit == 777 and case.expect_partial is None
    assert case.skip_reason is None
    assert case.window_end == day_end(dt.date(2025, 12, 31))
    assert case.window_start == dt.datetime(2024, 12, 31, 23, 59, 59, 999999, tzinfo=BEIJING)


def test_limit_truncation_checks_interval_across_all_capability_blocks() -> None:
    """同一资产拆成多块声明（DEMO_VIEW：分钟族一块、日线族一块）。

    周期是否声明必须跨全部能力块判断：日线族块在后，也必须判定为已声明，
    不能被不含该周期的前置块抢先打上 skip。
    """
    plan = plan_for(
        analysis_document(
            limit_truncation={"targets": ["stock"], "interval": "P1D", "max_range": "P1Y"}
        )
    )
    case = by_id(plan, "limit-stock-P1D-demo")
    assert case.skip_reason is None and case.adjust == "none"
    assert case.declared_fields == ("open", "high", "low", "close", "volume", "amount")
    undeclared = plan_for(
        analysis_document(
            limit_truncation={"targets": ["stock"], "interval": "P1W", "max_range": "P1Y"}
        )
    )
    assert "'P1W' is not declared" in (by_id(undeclared, "limit-stock-P1W-demo").skip_reason or "")
    multi = plan_for(
        analysis_document(
            limit_truncation={"targets": ["stock"], "interval": "P1D", "max_range": "P1Y"}
        ),
        MULTI_VIEW,
    )
    assert [(case.case_id, case.skip_reason) for case in multi.chain_cases] == [
        ("limit-stock-P1D-a", None),
        ("limit-stock-P1D-b", None),
    ]


def test_limit_truncation_defaults_to_page_limit_and_skips_undeclared_interval() -> None:
    plan = plan_for(
        analysis_document(
            limit_truncation={"targets": ["stock"], "interval": "P1W", "max_range": "P1Y"}
        )
    )
    assert by_id(plan, "limit-stock-P1W-demo").request_limit == 500
    assert "'P1W' is not declared" in (by_id(plan, "limit-stock-P1W-demo").skip_reason or "")


def test_variant_consistency_aggregates_variants_across_capabilities() -> None:
    plan = plan_for(
        analysis_document(
            variant_consistency={"targets": ["stock"], "window": WINDOW, "tolerance": 0.5}
        ),
        MULTI_VIEW,
    )
    case = by_id(plan, "variant-consistency-stock-P1D-none")
    assert case.variants == ("a", "b") and case.expected_calls == 2 and case.tolerance == 0.5


def test_variant_consistency_single_variant_is_skipped() -> None:
    plan = plan_for(
        analysis_document(
            variant_consistency={"targets": ["stock"], "window": WINDOW, "intervals": ["P1D"]}
        )
    )
    assert by_id(plan, "variant-consistency-stock-P1D-none").skip_reason == (
        "single declared variant, nothing to compare"
    )


def test_variant_consistency_unions_declared_fields() -> None:
    view = merge(
        MULTI_VIEW,
        {
            "capabilities": [
                capability(
                    "bars",
                    variants=["a"],
                    intervals=[interval("P1D")],
                    adjustments=["none"],
                    fields=["close"],
                ),
                capability(
                    "bars",
                    variants=["b"],
                    intervals=[interval("P1D")],
                    adjustments=["none"],
                    fields=["close", "volume"],
                ),
            ]
        },
    )
    plan = plan_for(
        analysis_document(variant_consistency={"targets": ["stock"], "window": WINDOW}), view
    )
    assert by_id(plan, "variant-consistency-stock-P1D-none").declared_fields == ("close", "volume")


def test_interval_narrowing_is_explicit_and_validated() -> None:
    narrowed = plan_for(
        analysis_document(
            adjust_diff={"targets": ["stock"], "window": WINDOW, "intervals": ["P1D"]}
        )
    )
    assert [case_id for case_id in ids(narrowed) if "PT1M" in case_id] == []
    with pytest.raises(ConfigError, match="未在任何目标的声明周期中出现"):
        plan_for(
            analysis_document(
                adjust_diff={"targets": ["stock"], "window": WINDOW, "intervals": ["P1W"]}
            )
        )


def test_duplicate_catalog_declarations_are_deduplicated_with_warning() -> None:
    block = capability("bars", intervals=[interval("P1D")], adjustments=["none"])
    plan = plan_for(probe_document(), merge(DEMO_VIEW, {"capabilities": [block, block]}))
    assert ids(plan, CaseKind.AVAILABILITY).count("stock-P1D-none-demo") == 1
    assert any("重复声明" in warning for warning in plan.warnings)


# ---------------------------------------------------------------------------
# skip、到期、disabled、目录缺失、孤儿
# ---------------------------------------------------------------------------


def test_explicit_skip_is_applied_with_reason() -> None:
    plan = plan_for(
        probe_document(chain={"skip": [{"case": "stock-P1D-qfq-demo", "reason": "已知缺口"}]})
    )
    assert by_id(plan, "stock-P1D-qfq-demo").skip_reason == "explicit skip: 已知缺口"
    assert by_id(plan, "stock-P1D-none-demo").skip_reason is None
    assert plan.planned_public_api_ops() == 5


def test_unmatched_explicit_skip_is_a_config_error() -> None:
    with pytest.raises(ConfigError, match="未命中任何已展开的 case"):
        plan_for(
            probe_document(
                chain={"skip": [{"case": "stock-P1W-none-demo", "reason": "目录已变更"}]}
            )
        )


def contract_plan(expires: str) -> ProviderPlan:
    view = merge(
        DEMO_VIEW,
        {
            "capabilities": [
                capability(
                    "bars",
                    asset_types=["contract"],
                    intervals=[interval("P1D")],
                    adjustments=["none"],
                )
            ]
        },
    )
    document = probe_document(
        targets={
            "stock": None,
            "contract": {"instrument": "CN-SHFE-CU2706", "window": WINDOW, "expires": expires},
        }
    )
    return plan_for(document, view)


def test_expired_target_skips_its_chain_cases_with_reason() -> None:
    plan = contract_plan("2026-11-01")
    case = by_id(plan, "contract-P1D-none-demo")
    assert case.skipped and "target expired" in (case.skip_reason or "")
    assert case.annotations == () and plan.warnings == []
    assert plan.planned_public_api_ops() == 0


@pytest.mark.parametrize("days_left", [0, 1, EXPIRY_WARN_DAYS])
def test_near_expiry_target_is_annotated_and_warned(days_left: int) -> None:
    expires = TODAY + dt.timedelta(days=days_left)
    plan = contract_plan(expires.isoformat())
    case = by_id(plan, "contract-P1D-none-demo")
    assert case.skip_reason is None
    assert case.annotations == (f"near_expiry:{days_left}d",)
    assert any("临期" in warning for warning in plan.warnings)


def test_target_outside_warning_window_is_silent() -> None:
    plan = contract_plan((TODAY + dt.timedelta(days=EXPIRY_WARN_DAYS + 1)).isoformat())
    assert by_id(plan, "contract-P1D-none-demo").annotations == () and plan.warnings == []


def test_disabled_provider_skips_chain_but_keeps_local_cases() -> None:
    document = probe_document(raw=[raw_case()], connection=[CONNECTION_CASE])
    plan = plan_for(document, merge(DEMO_VIEW, {"enabled": False}))
    assert plan.chain_skip_reason is not None and "disabled" in plan.chain_skip_reason
    assert plan.chain_cases and all(case.skipped for case in plan.chain_cases)
    assert all("provider disabled" in (case.skip_reason or "") for case in plan.chain_cases)
    assert len(plan.raw_cases) == 1 and len(plan.connection_cases) == 1
    assert plan.planned_public_api_ops() == 0 and plan.planned_local_sdk_calls() == 7


def test_provider_missing_from_catalog_skips_chain_but_keeps_local_cases() -> None:
    document = probe_document(raw=[raw_case()])
    plan = plan_for(document, None)
    assert plan.chain_cases == [] and plan.chain_skip_reason is not None
    assert "不在目标能力目录中" in plan.chain_skip_reason
    assert len(plan.raw_cases) == 1


def test_orphan_target_is_a_config_error() -> None:
    document = probe_document(
        targets={"stock": None, "stock@HK": {**STOCK, "instrument": "HK-HKEX-00002"}}
    )
    with pytest.raises(ConfigError, match="孤儿 target"):
        plan_for(document)


def test_local_case_id_colliding_with_chain_case_is_rejected() -> None:
    with pytest.raises(ConfigError, match="与已有 case id 冲突"):
        plan_for(probe_document(raw=[raw_case("stock-P1D-none-demo")]))


def test_filter_plan_selects_exact_ids_and_rejects_unmatched() -> None:
    document = probe_document(raw=[raw_case()])
    plan = plan_for(document)
    selected = filter_plan(plan, ["stock-P1D-qfq-demo", "quote-stock-demo", "raw-1"])
    assert [case.case_id for case in selected.chain_cases] == [
        "stock-P1D-qfq-demo",
        "quote-stock-demo",
    ]
    assert [item.spec.id for item in selected.raw_cases] == ["raw-1"]
    assert selected.chain_skip_reason == plan.chain_skip_reason
    with pytest.raises(ConfigError, match="未命中"):
        filter_plan(plan, ["stock-P1D-qfq-demo", "does-not-exist"])


# ---------------------------------------------------------------------------
# 预算预检
# ---------------------------------------------------------------------------


def test_plan_over_file_budget_warns_but_is_not_rejected() -> None:
    plan = plan_for(probe_document(pacing={"max_calls": 3}))
    assert any("超出文件预算" in warning for warning in plan.warnings)


def test_latency_cases_expand_repeat_for_bars_and_quotes() -> None:
    bars_plan = plan_for(
        analysis_document(
            latency={
                "targets": ["stock"],
                "data_type": "bars",
                "interval": "P1D",
                "adjust": "qfq",
                "repeat": 4,
            }
        )
    )
    case = by_id(bars_plan, "latency-stock-P1D-qfq-demo")
    assert case.kind == CaseKind.LATENCY and case.expected_calls == 4
    assert case.latency_data_type == "bars" and case.window_start is not None
    assert bars_plan.planned_public_api_ops() == 4

    quotes_plan = plan_for(
        analysis_document(latency={"targets": ["stock"], "data_type": "quotes", "repeat": 3})
    )
    case = by_id(quotes_plan, "latency-stock-quotes-demo")
    assert case.interval is None and case.adjust is None and case.expected_calls == 3


def test_latency_rejects_undeclared_operation_or_interval() -> None:
    with pytest.raises(ConfigError, match="latency"):
        plan_for(analysis_document(latency={"targets": ["stock"], "interval": "P1W", "repeat": 2}))
    with pytest.raises(ConfigError, match="latency"):
        plan_for(
            analysis_document(latency={"targets": ["stock"], "data_type": "quotes", "repeat": 2}),
            daily_view(),
        )


def test_latency_marks_undeclared_adjust_as_skipped() -> None:
    plan = plan_for(
        analysis_document(
            latency={
                "targets": ["stock"],
                "interval": "P1D",
                "adjust": "hfq",
                "repeat": 2,
            }
        ),
        daily_view(),
    )
    case = by_id(plan, "latency-stock-P1D-hfq-demo")
    assert case.skipped and "not declared" in (case.skip_reason or "")
    assert plan.planned_public_api_ops() == 0


def test_connection_plan_over_sub_budget_warns() -> None:
    document = probe_document(
        chain=None, connection=[CONNECTION_CASE], connection_budget={"max_instances": 2}
    )
    plan = plan_for(document)
    assert plan.connection_cases[0].instances == 3 and plan.connection_cases[0].expected_calls == 6
    assert any("connection 计划实例数" in warning for warning in plan.warnings)


def test_full_plan_combines_case_kinds_and_budgets() -> None:
    view = merge(
        DEMO_VIEW,
        {
            "default_variant": {},
            "capabilities": [
                capability(
                    "bars",
                    intervals=[interval("P1D", start="2005-01-01T00:00:00+08:00")],
                    adjustments=["none", "qfq", "hfq"],
                ),
                capability(
                    "bars",
                    asset_types=["contract"],
                    intervals=[interval("P1D", retention_days=90)],
                    adjustments=["none"],
                ),
            ],
        },
    )
    document = probe_document(
        pacing={"call_interval_s": 2.0, "timeout_s": 60, "max_calls": 120},
        targets={
            "stock": {
                "instrument": INSTRUMENT,
                "window": WINDOW,
                "min_bars": 10,
                "required_fields": ["open", "high", "low", "close", "volume", "amount"],
            },
            "contract": {
                "instrument": "CN-SHFE-CU2706",
                "window": {"start": "2026-11-01", "end": "2026-11-30"},
                "expires": "2027-06-15",
            },
        },
        chain={
            "include_declared": True,
            "page_limit": 500,
            "stream": {"first_status_timeout_s": 30, "first_quote_timeout_s": 90},
            "skip": [{"case": "stock-P1D-none-demo", "reason": "已知缺口"}],
            "adjust_diff": {
                "targets": ["stock"],
                "window": WINDOW,
                "pairs": [["none", "qfq"], ["none", "hfq"]],
                "fields": ["close"],
            },
            "history_depth": {
                "targets": ["stock"],
                "earliest": "2005-01-01",
                "era_step_years": 5,
                "max_calls": 24,
            },
            "limit_truncation": {"targets": ["stock"], "interval": "P1D", "max_range": "P9Y"},
            "latency": {
                "targets": ["stock"],
                "data_type": "bars",
                "interval": "P1D",
                "adjust": "none",
                "repeat": 3,
            },
        },
        raw=[
            {
                "id": "demo-raw-invalid-code",
                "assert": False,
                "requires": {"extras": ["demo_sdk"], "env": ["TAPEHUB_PROBES_DEMO_TOKEN"]},
                "module": "demo_sdk",
                "client": {
                    "attr": "Client",
                    "kwargs": {"token": "$TAPEHUB_PROBES_DEMO_TOKEN"},
                },
                "call": [{"method": "query", "kwargs": {"code": "000000"}}],
                "expect": {"status": "error", "error_contains": "not found"},
                "close": {"method": "close", "kwargs": {}},
            }
        ],
        connection=[
            {
                "id": "demo-connect-lifecycle",
                "requires": {"extras": ["demo_sdk"], "env": ["TAPEHUB_PROBES_DEMO_TOKEN"]},
                "module": "demo_sdk",
                "client": {
                    "attr": "Client",
                    "kwargs": {"token": "$TAPEHUB_PROBES_DEMO_TOKEN"},
                },
                "first_call": {"method": "query", "kwargs": {"code": "600602"}},
                "close": {"method": "close", "kwargs": {}},
                "rounds": 3,
                "concurrent": 2,
            }
        ],
        connection_budget={"max_instances": 64},
    )

    plan = plan_for(document, view)
    assert plan.chain_skip_reason is None and plan.warnings == []
    kinds: dict[str, int] = {}
    for case in plan.chain_cases:
        kinds[case.kind.value] = kinds.get(case.kind.value, 0) + 1
    assert kinds == {
        "availability": 4,
        "adjust_diff": 2,
        "history_depth": 1,
        "limit_truncation": 1,
        "latency": 1,
    }
    skipped = [case for case in plan.chain_cases if case.skipped]
    assert [case.case_id for case in skipped] == ["stock-P1D-none-demo"]
    assert skipped[0].skip_reason == "explicit skip: 已知缺口"
    assert len(plan.raw_cases) == 1 and len(plan.connection_cases) == 1
    assert plan.connection_cases[0].instances == 6
    public, local = plan.planned_public_api_ops(), plan.planned_local_sdk_calls()
    assert (public, local) == (35, 14)
    assert public + local <= plan.probe.pacing.max_calls


# ---------------------------------------------------------------------------
# 文件加载
# ---------------------------------------------------------------------------


VALID_YAML = """
probe: demo
version: 1
targets:
  stock: {instrument: CN-SSE-600602, window: {start: 2025-01-01, end: 2025-12-31}}
chain: {include_declared: true}
"""


def write(tmp_path: Path, name: str, text: str) -> Path:
    path = tmp_path / name
    path.write_text(text, encoding="utf-8")
    return path


def test_load_probe_file_accepts_valid_yaml(tmp_path: Path) -> None:
    probe = load_probe_file(write(tmp_path, "demo.yaml", VALID_YAML))
    assert probe.probe == "demo" and probe.pacing.max_calls == 120


def test_probe_name_must_match_file_name(tmp_path: Path) -> None:
    with pytest.raises(ConfigError, match="必须与文件名一致"):
        load_probe_file(write(tmp_path, "other.yaml", VALID_YAML))


def test_yaml_duplicate_keys_are_rejected(tmp_path: Path) -> None:
    duplicated = VALID_YAML.replace(
        "chain: {include_declared: true}",
        "chain: {include_declared: true}\nchain: {include_declared: false}",
    )
    with pytest.raises(ConfigError, match="duplicate key"):
        load_probe_file(write(tmp_path, "demo.yaml", duplicated))


@pytest.mark.parametrize(
    "text",
    ["probe: [unbalanced", "- just\n- a\n- list\n", "probe: demo\nversion: 1\ntargets: {}\n"],
)
def test_malformed_probe_files_are_config_errors(tmp_path: Path, text: str) -> None:
    with pytest.raises(ConfigError):
        load_probe_file(write(tmp_path, "demo.yaml", text))


def test_load_probe_files_requires_a_directory_with_yaml(tmp_path: Path) -> None:
    with pytest.raises(ConfigError, match="目录不存在"):
        load_probe_files(tmp_path / "absent")
    with pytest.raises(ConfigError, match="没有 \\*\\.yaml"):
        load_probe_files(tmp_path)
    write(tmp_path, "notes.txt", VALID_YAML)
    with pytest.raises(ConfigError):
        load_probe_files(tmp_path)
    write(tmp_path, "demo.yml", VALID_YAML)
    assert list(load_probe_files(tmp_path)) == ["demo"]


def test_load_probe_files_returns_sorted_by_file_name(tmp_path: Path) -> None:
    for name in ("zeta", "alpha", "mid"):
        write(tmp_path, f"{name}.yaml", VALID_YAML.replace("probe: demo", f"probe: {name}"))
    assert list(load_probe_files(tmp_path)) == ["alpha", "mid", "zeta"]


def test_analysis_target_without_bars_capability_is_visible_skip() -> None:
    view = merge(DEMO_VIEW, {"capabilities": [capability("quotes")]})
    plan = plan_for(
        analysis_document(
            limit_truncation={
                "targets": ["stock"],
                "interval": "P1D",
                "max_range": "P1Y",
            }
        ),
        view,
    )
    case = by_id(plan, "limit-truncation-stock-unavailable")
    assert case.skipped and case.skip_reason == "target has no bars capability"


def test_all_analysis_builders_expose_missing_bars_capability() -> None:
    view = merge(DEMO_VIEW, {"capabilities": [capability("quotes")]})
    configs = [
        {
            "adjust_diff": {
                "targets": ["stock"],
                "pairs": [["none", "qfq"]],
                "window": WINDOW,
            }
        },
        {"history_depth": {"targets": ["stock"], "earliest": "2000-01-01"}},
        {"variant_consistency": {"targets": ["stock"], "window": WINDOW}},
    ]
    for config in configs:
        plan = plan_for(analysis_document(**config), view)
        assert len(plan.chain_cases) == 1
        assert plan.chain_cases[0].skipped
        assert plan.chain_cases[0].skip_reason == "target has no bars capability"
