"""report 单元测试：证据模型、JSON 安全化、样本上限、原子写入、Markdown 与保守边界。"""

from __future__ import annotations

import dataclasses
import datetime as dt
import json
import os
from concurrent.futures import ThreadPoolExecutor
from enum import Enum
from pathlib import Path
from typing import Any

import pytest

from support import DEMO_VIEW, NOW, at, bar, quote_payload
from tapehub_probes.catalog import ProviderView
from tapehub_probes.executor import Bar, Quote
from tapehub_probes.report import (
    EVIDENCE_KIND,
    EVIDENCE_SCHEMA_VERSION,
    SAMPLE_BAR_LIMIT,
    VERDICT_ORDER,
    CaseResult,
    ProviderResult,
    RunEvidence,
    atomic_write_text,
    beijing_stamp,
    depth_backfill_rows,
    json_safe,
    make_case,
    render_markdown,
    reserve_result_paths,
    sample_bars,
    sample_quote,
    totals_of,
    view_payload,
    write_results,
)
from tapehub_probes.schema import CaseKind, CaseVerdict


class Color(Enum):
    RED = "red"


@dataclasses.dataclass
class Pair:
    left: int
    right: str


class Opaque:
    pass


# ---------------------------------------------------------------------------
# 构造辅助
# ---------------------------------------------------------------------------


def case(
    case_id: str,
    kind: CaseKind = CaseKind.AVAILABILITY,
    verdict: CaseVerdict = CaseVerdict.CONFIRMED,
    reason: str = "ok",
    **fields: Any,
) -> CaseResult:
    return make_case(case_id, kind, verdict, reason, **fields)


def provider(cases: list[CaseResult], **fields: Any) -> ProviderResult:
    base: dict[str, Any] = {
        "provider": "demo",
        "started_at": NOW,
        "finished_at": NOW,
        "catalog_present": True,
        "cases": cases,
    }
    base.update(fields)
    return ProviderResult(**base)


def evidence(providers: list[ProviderResult], **fields: Any) -> RunEvidence:
    base: dict[str, Any] = {
        "kind": EVIDENCE_KIND,
        "schema_version": EVIDENCE_SCHEMA_VERSION,
        "mode": "run",
        "started_at": NOW,
        "finished_at": NOW,
        "target": {"base_url": "http://tapehub.test", "api_key_configured": True},
        "catalog": {"origin": "online", "digest": "sha256:abc", "captured_at": NOW.isoformat()},
        "providers": providers,
    }
    base.update(fields)
    return RunEvidence(**base)


# ---------------------------------------------------------------------------
# JSON 安全化与证据模型
# ---------------------------------------------------------------------------


def test_json_safe_converts_every_unsafe_shape() -> None:
    moment = at("2025-01-01T00:00:00+08:00")
    value = {
        "moment": moment,
        "day": moment.date(),
        "color": Color.RED,
        "pair": Pair(1, "x"),
        "opaque": Opaque(),
        "nan": float("nan"),
        "inf": float("-inf"),
        "items": (1, 2),
        "set": {3},
        "none": None,
        "flag": True,
        "deep": {"a": {"b": {"c": {"d": {"e": {"f": {"g": {"h": {"i": {"j": 1}}}}}}}}}},
    }
    safe = json_safe(value)
    json.dumps(safe, allow_nan=False)
    assert safe["moment"] == "2025-01-01T00:00:00+08:00" and safe["day"] == "2025-01-01"
    assert safe["color"] == "red" and safe["pair"] == {"left": 1, "right": "x"}
    assert safe["opaque"] == "<Opaque>" and safe["nan"] is None and safe["inf"] is None
    assert safe["items"] == [1, 2] and safe["set"] == [3]
    assert safe["deep"]["a"]["b"]["c"]["d"]["e"]["f"]["g"] == {"h": "<dict>"}
    assert json_safe(Bar.model_validate(bar(moment)))["close"] == 10.0
    assert json_safe([None, "x", 7]) == [None, "x", 7]


def test_make_case_sanitizes_observation() -> None:
    result = case("a", observation={"at": NOW, "obj": Opaque()}, dims={"k": "v"}, public_api_ops=2)
    assert result.kind == "availability" and result.verdict == "confirmed"
    assert result.observation == {"at": NOW.isoformat(), "obj": "<Opaque>"}
    assert result.public_api_ops == 2 and result.local_sdk_calls == 0
    json.dumps(result.model_dump(mode="json"), allow_nan=False)


def test_verdict_counts_always_contain_all_five_verdicts() -> None:
    one = provider([case("a"), case("b", verdict=CaseVerdict.FAILED)])
    assert one.verdict_counts() == {
        "confirmed": 1,
        "suspect": 0,
        "observe": 0,
        "failed": 1,
        "skipped": 0,
    }
    assert one.has_failed
    assert list(one.verdict_counts()) == list(VERDICT_ORDER)
    two = provider([case("c", verdict=CaseVerdict.SKIPPED), case("d", verdict=CaseVerdict.SUSPECT)])
    total = evidence([one, two]).verdict_counts()
    assert total == {"confirmed": 1, "suspect": 1, "observe": 0, "failed": 1, "skipped": 1}


def test_totals_of_splits_public_and_local_calls() -> None:
    first = provider(
        [case("a", public_api_ops=3, local_sdk_calls=1)],
        budget={"max_calls": 10, "public_api_ops": 3, "local_sdk_calls": 1, "release_calls": 1},
    )
    second = provider(
        [case("b", public_api_ops=5)],
        budget={"max_calls": 20, "public_api_ops": 5, "local_sdk_calls": 0, "release_calls": 2},
    )
    totals = totals_of([first, second])
    assert totals["public_api_ops"] == 8 and totals["local_sdk_calls"] == 1
    assert totals["release_calls"] == 3 and totals["max_calls"] == 30
    assert totals_of([])["public_api_ops"] == 0


def test_view_payload_embeds_provider_catalog() -> None:
    assert view_payload(None) is None
    payload = view_payload(ProviderView.model_validate(DEMO_VIEW))
    assert payload["provider"] == "demo" and len(payload["capabilities"]) == 3
    json.dumps(payload)


# ---------------------------------------------------------------------------
# 样本上限
# ---------------------------------------------------------------------------


def test_bars_samples_are_capped_at_three() -> None:
    rows = [
        Bar.model_validate(bar(at("2025-01-01T00:00:00+08:00") + dt.timedelta(days=index)))
        for index in range(50)
    ]
    assert len(sample_bars(rows)) == SAMPLE_BAR_LIMIT == 3
    assert len(sample_bars(rows[:2])) == 2 and sample_bars([]) == []
    dicts = [bar(at("2025-01-01T00:00:00+08:00")) for _ in range(5)]
    assert len(sample_bars(dicts)) == 3 and sample_bars(dicts)[0]["timestamp"].endswith("+08:00")


def test_quote_sample_is_a_single_json_safe_object() -> None:
    quote = Quote.model_validate(quote_payload())
    payload = sample_quote(quote)
    assert isinstance(payload, dict) and payload["last_price"] == 10.0 and payload["amount"] is None
    json.dumps(payload, allow_nan=False)
    assert sample_quote(None) is None


# ---------------------------------------------------------------------------
# 原子写入
# ---------------------------------------------------------------------------


def test_atomic_write_creates_and_overwrites(tmp_path: Path) -> None:
    target = tmp_path / "nested" / "file.txt"
    atomic_write_text(target, "第一版")
    atomic_write_text(target, "第二版")
    assert target.read_text(encoding="utf-8") == "第二版"
    assert [item.name for item in target.parent.iterdir()] == ["file.txt"]


def test_failed_replace_keeps_previous_file_and_leaves_no_temp_file(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    target = tmp_path / "file.txt"
    atomic_write_text(target, "旧内容")

    def boom(src: str, dst: str) -> None:
        raise OSError("disk full")

    monkeypatch.setattr(os, "replace", boom)
    with pytest.raises(OSError, match="disk full"):
        atomic_write_text(target, "新内容")
    assert target.read_text(encoding="utf-8") == "旧内容"
    assert [item.name for item in tmp_path.iterdir()] == ["file.txt"]


def test_beijing_stamp_is_offset_tagged() -> None:
    assert beijing_stamp(at("2026-11-24T10:11:12+08:00")) == "20261124T101112+0800"
    utc = dt.datetime(2026, 11, 24, 2, 11, 12, tzinfo=dt.UTC)
    assert beijing_stamp(utc) == "20261124T101112+0800"


# ---------------------------------------------------------------------------
# 结果落盘
# ---------------------------------------------------------------------------


def test_write_results_produces_versioned_json_and_markdown(tmp_path: Path) -> None:
    document = evidence([provider([case("stock-P1D-none-demo")])], exit_code=0)
    json_path, md_path = write_results(document, reserve_result_paths(tmp_path / "results", NOW))
    stamp = beijing_stamp(NOW)
    assert json_path.name == f"evidence-{stamp}.json" and md_path.name == f"report-{stamp}.md"
    assert sorted(item.name for item in (tmp_path / "results").iterdir()) == sorted(
        [json_path.name, md_path.name]
    )
    payload = json.loads(json_path.read_text(encoding="utf-8"))
    assert payload["kind"] == EVIDENCE_KIND and payload["schema_version"] == EVIDENCE_SCHEMA_VERSION
    assert payload["providers"][0]["cases"][0]["verdict"] == "confirmed"
    assert "不得声称" not in json_path.read_text(encoding="utf-8")
    markdown = md_path.read_text(encoding="utf-8")
    assert markdown.startswith("# TapeHub Provider 探针报告")
    assert "## demo" in markdown and "stock-P1D-none-demo" in markdown


def test_write_results_never_fails_on_unserializable_observations(tmp_path: Path) -> None:
    leaky = CaseResult(
        case_id="leaky",
        kind="raw",
        verdict=CaseVerdict.OBSERVE.value,
        reason="observe",
        observation={"handle": Opaque(), "when": NOW},
    )
    json_path, _md = write_results(
        evidence([provider([leaky])]), reserve_result_paths(tmp_path, NOW)
    )
    payload = json.loads(json_path.read_text(encoding="utf-8"))
    assert payload["providers"][0]["cases"][0]["observation"] == {
        "handle": "<Opaque>",
        "when": NOW.isoformat(),
    }


def test_reserve_assigns_base_names_for_the_first_run(tmp_path: Path) -> None:
    stamp = beijing_stamp(NOW)
    json_path, md_path = reserve_result_paths(tmp_path / "nested", NOW)
    assert json_path == tmp_path / "nested" / f"evidence-{stamp}.json"
    assert md_path == tmp_path / "nested" / f"report-{stamp}.md"


def test_same_run_segment_updates_reuse_reserved_paths(tmp_path: Path) -> None:
    """同一运行的分段更新与最终落盘复用预留路径对，最终内容为最后一段。"""
    paths = reserve_result_paths(tmp_path, NOW)
    write_results(evidence([provider([case("a")])]), paths)
    write_results(evidence([provider([case("b")])]), paths)
    assert sorted(item.name for item in tmp_path.iterdir()) == sorted(
        [paths[0].name, paths[1].name]
    )
    assert (
        json.loads(paths[0].read_text(encoding="utf-8"))["providers"][0]["cases"][0]["case_id"]
        == "b"
    )


def test_independent_runs_in_the_same_second_keep_every_file(tmp_path: Path) -> None:
    """同秒启动的两个独立运行获得不同路径对，先运行的证据不被后运行覆盖。"""
    first = reserve_result_paths(tmp_path, NOW)
    second = reserve_result_paths(tmp_path, NOW)
    assert len({*first, *second}) == 4
    assert second[0].name == first[0].name.replace(".json", "-1.json")
    assert second[1].name == first[1].name.replace(".md", "-1.md")
    write_results(evidence([provider([case("a")])]), first)
    write_results(evidence([provider([case("b")])]), second)
    first_case = json.loads(first[0].read_text(encoding="utf-8"))["providers"][0]["cases"][0][
        "case_id"
    ]
    second_case = json.loads(second[0].read_text(encoding="utf-8"))["providers"][0]["cases"][0][
        "case_id"
    ]
    assert (first_case, second_case) == ("a", "b")
    assert first[1].read_text(encoding="utf-8") != second[1].read_text(encoding="utf-8")
    assert sorted(item.name for item in tmp_path.iterdir()) == sorted(
        path.name for path in (*first, *second)
    )


def test_reserve_skips_a_taken_report_name_without_touching_foreign_files(
    tmp_path: Path,
) -> None:
    stamp = beijing_stamp(NOW)
    foreign = tmp_path / f"report-{stamp}.md"
    foreign.write_text("已有内容", encoding="utf-8")
    json_path, md_path = reserve_result_paths(tmp_path, NOW)
    assert md_path.name == f"report-{stamp}-1.md"
    assert json_path.name == f"evidence-{stamp}-1.json"
    assert foreign.read_text(encoding="utf-8") == "已有内容"
    assert not (tmp_path / f"evidence-{stamp}.json").exists()


def test_parallel_reserves_assign_unique_paths(tmp_path: Path) -> None:
    with ThreadPoolExecutor(max_workers=8) as pool:
        reserved = list(pool.map(lambda _: reserve_result_paths(tmp_path, NOW), range(8)))
    names = [path.name for pair in reserved for path in pair]
    assert len(names) == len(set(names)) == 16
    for path in (path for pair in reserved for path in pair):
        assert path.exists()


# ---------------------------------------------------------------------------
# Markdown 渲染
# ---------------------------------------------------------------------------


def full_provider() -> ProviderResult:
    history = case(
        "history-depth-stock-P1D-demo",
        CaseKind.HISTORY_DEPTH,
        CaseVerdict.OBSERVE,
        "声明 over-claim",
        dims={"asset_type": "stock", "target": "stock", "interval": "P1D", "variant": "demo"},
        observation={
            "outcome": "converged",
            "first_bar": "2010-02-01T00:00:00+08:00",
            "declared_start": "2009-01-01T00:00:00+08:00",
            "declared_kind": "start",
            "declaration_compat": "over_claim",
        },
    )
    contract = case(
        "contract-P1D-none-demo",
        verdict=CaseVerdict.FAILED,
        reason="公共 API 调用失败：UPSTREAM_ERROR",
        dims={"asset_type": "contract", "instrument": "CN-SHFE-CU2706"},
    )
    connection = case(
        "conn-1",
        CaseKind.CONNECTION,
        observation={
            "created": 3,
            "instances_expected": 3,
            "first_call_ok": 3,
            "closed": 3,
            "timings": [],
            "timing_stats": {
                "create_ms": {"median": 120.0},
                "first_call_ms": {"median": 300.0},
                "close_ms": None,
            },
        },
        dims={"rounds": "3", "concurrent": "1"},
    )
    raw = case("raw-1", CaseKind.RAW, observation={"rows": 5, "fields_ok": True, "error": None})
    return provider(
        [
            case(
                "stock-P1D-none-demo",
                observation={"count": 20, "first_timestamp": "2025-01-02T00:00:00+08:00"},
            ),
            case(
                "quote-stock-demo",
                CaseKind.QUOTE,
                observation={"populated_fields": ["timestamp", "last_price"]},
            ),
            history,
            case(
                "adjust-diff-x", CaseKind.ADJUST_DIFF, CaseVerdict.SUSPECT, "adjust_no_op_suspect"
            ),
            contract,
            connection,
            raw,
            case(
                "stock-P1D-qfq-demo", verdict=CaseVerdict.SKIPPED, reason="explicit skip: 已知缺口"
            ),
        ],
        catalog_enabled=True,
        chain_skip_reason=None,
        budget={"max_calls": 100, "public_api_ops": 9, "local_sdk_calls": 6},
        local_prerequisites={
            "extras": {"some_sdk": True},
            "env": {"TAPEHUB_PROBES_X_TOKEN": False},
        },
    )


def test_markdown_renders_every_section() -> None:
    markdown = render_markdown(evidence([full_provider()]))
    for heading in (
        "### 已确认（confirmed）",
        "### 声明未通过（failed）",
        "### suspect / observe",
        "### 历史深度：实测首根与声明复核",
        "### 连接探针（connection）",
        "### raw 探针",
        "### skipped",
        "## 口径与纪律",
    ):
        assert heading in markdown
    assert "TAPEHUB_PROBES_X_TOKEN" in markdown  # 环境前提只出现变量名与布尔
    assert "http://tapehub.test" in markdown
    assert "**over-claim（需人工确认）**" in markdown
    assert "合约/期权目标：疑似到期/摘牌或上游逐合约缺口" in markdown
    assert "explicit skip: 已知缺口" in markdown


def test_markdown_header_reflects_mode_interruption_and_exit_code() -> None:
    run = render_markdown(evidence([full_provider()], interrupted=True, exit_code=1))
    assert "真实运行" in run and "**运行被中断**" in run and "- 退出码：1" in run
    dry = render_markdown(
        evidence([full_provider()], mode="dry-run", catalog={"snapshot_path": "snap.json"})
    )
    assert "dry-run（零网络，只展开计划）" in dry and "snap.json" in dry
    assert "时点证据" in run and "不知道也不声称" in run


def test_markdown_tables_escape_pipes_and_newlines() -> None:
    tricky = case("tricky", verdict=CaseVerdict.FAILED, reason="a|b\nc\r\nd |")
    markdown = render_markdown(evidence([provider([tricky])]))
    line = next(text for text in markdown.splitlines() if "| tricky |" in text)
    assert line == "| tricky | a\\|b c d \\| |"


def test_markdown_without_local_cases_omits_their_sections() -> None:
    markdown = render_markdown(evidence([provider([case("only")])]))
    assert "连接探针（connection）" not in markdown and "raw 探针" not in markdown
    assert "（无）" in markdown


# ---------------------------------------------------------------------------
# 多 variant 历史深度：保守边界
# ---------------------------------------------------------------------------


def depth(variant: str, first_bar: str | None, outcome: str = "converged") -> CaseResult:
    return case(
        f"history-depth-stock-P1D-{variant}",
        CaseKind.HISTORY_DEPTH,
        CaseVerdict.OBSERVE,
        "evidence",
        dims={"target": "stock", "interval": "P1D", "variant": variant},
        observation={"outcome": outcome, "first_bar": first_bar},
    )


def test_depth_backfill_takes_latest_first_bar_when_variants_diverge() -> None:
    result = provider(
        [depth("a", "2010-01-05T00:00:00+08:00"), depth("b", "2010-03-01T00:00:00+08:00")]
    )
    assert depth_backfill_rows([result]) == [
        {
            "provider": "demo",
            "target": "stock",
            "interval": "P1D",
            "first_bar_by_variant": {
                "a": "2010-01-05T00:00:00+08:00",
                "b": "2010-03-01T00:00:00+08:00",
            },
            "unsettled_variants": [],
            "status": "divergent",
            "conservative_first_bar": "2010-03-01T00:00:00+08:00",
        }
    ]
    markdown = render_markdown(evidence([result]))
    assert "## 多 variant 历史深度：保守边界参考" in markdown
    assert "不一致，取最晚首根" in markdown and "探针不自动修改任何 manifest" in markdown


def test_depth_backfill_marks_unsettled_groups_as_undetermined() -> None:
    rows = depth_backfill_rows(
        [provider([depth("a", "2010-01-05T00:00:00+08:00"), depth("b", None, "floor_hit")])]
    )
    assert rows[0]["status"] == "undetermined" and rows[0]["unsettled_variants"] == ["b"]
    assert "conservative_first_bar" not in rows[0]


def test_depth_backfill_marks_non_observe_variants_as_undetermined() -> None:
    assert depth_backfill_rows([provider([depth("a", "2010-01-05T00:00:00+08:00")])]) == []
    failed = depth("b", None)
    failed = failed.model_copy(update={"verdict": CaseVerdict.FAILED.value})
    rows = depth_backfill_rows(
        [
            provider(
                [
                    depth("a", "2010-01-05T00:00:00+08:00"),
                    failed,
                    depth("c", "2010-02-01T00:00:00+08:00"),
                ]
            )
        ]
    )
    assert rows[0]["status"] == "undetermined" and rows[0]["unsettled_variants"] == ["b"]
    assert rows[0]["first_bar_by_variant"]["b"] is None
    assert "conservative_first_bar" not in rows[0]


def test_depth_backfill_consistent_group_has_no_divergence() -> None:
    rows = depth_backfill_rows(
        [
            provider(
                [depth("a", "2010-01-05T00:00:00+08:00"), depth("b", "2010-01-05T00:00:00+08:00")]
            )
        ]
    )
    assert rows[0]["status"] == "consistent"
    assert rows[0]["conservative_first_bar"] == "2010-01-05T00:00:00+08:00"
