"""文档示例契约：docs 里的 YAML 示例必须能被真实加载器解析并成功展开。

文档与实现脱节时，这里先失败。
"""

from __future__ import annotations

import datetime as dt
import re
from pathlib import Path

import yaml

from tapehub_probes.catalog import ProviderView
from tapehub_probes.loader import build_plan, load_probe_files

DOCS = Path(__file__).resolve().parents[2] / "docs"

# 与示例探针文件配套的示意目录：stock 三个复权、contract 仅 none，未声明 quotes
DEMO_VIEW = {
    "provider": "demo",
    "enabled": True,
    "runtime_status": "unknown",
    "default_variant": {},
    "capabilities": [
        {
            "data_type": "bars",
            "markets": ["CN"],
            "asset_types": ["stock"],
            "delivery": ["rest"],
            "variants": ["demo"],
            "intervals": [
                {
                    "code": "P1D",
                    "history": {
                        "start": "2005-01-01T00:00:00+08:00",
                        "end": None,
                        "retention_days": None,
                    },
                }
            ],
            "adjustments": ["none", "qfq", "hfq"],
            "fields": ["open", "high", "low", "close", "volume", "amount"],
        },
        {
            "data_type": "bars",
            "markets": ["CN"],
            "asset_types": ["contract"],
            "delivery": ["rest"],
            "variants": ["demo"],
            "intervals": [
                {"code": "P1D", "history": {"start": None, "end": None, "retention_days": 90}}
            ],
            "adjustments": ["none"],
            "fields": ["open", "high", "low", "close", "volume", "amount"],
        },
    ],
}


def yaml_examples(path: Path) -> list[str]:
    text = path.read_text(encoding="utf-8")
    return re.findall(r"^```yaml[ \t]*\n(.*?)^```[ \t]*$", text, re.M | re.S)


def test_probe_file_example_loads_and_expands(tmp_path: Path) -> None:
    (example,) = yaml_examples(DOCS / "probes.md")
    document = yaml.safe_load(example)
    (tmp_path / f"{document['probe']}.yaml").write_text(example, encoding="utf-8")
    (probe,) = load_probe_files(tmp_path).values()

    plan = build_plan(probe, ProviderView.model_validate(DEMO_VIEW), today=dt.date(2026, 11, 24))
    assert plan.chain_skip_reason is None and plan.warnings == []

    kinds: dict[str, int] = {}
    for case in plan.chain_cases:
        kinds[case.kind.value] = kinds.get(case.kind.value, 0) + 1
    assert kinds == {
        "availability": 4,  # stock × {none, qfq, hfq} + contract × none
        "adjust_diff": 2,  # 两组复权对
        "history_depth": 1,
        "limit_truncation": 1,
        "latency": 1,
    }
    # 显式 skip 必须命中已展开的 case，并带原因留痕
    skipped = [case for case in plan.chain_cases if case.skipped]
    assert [case.case_id for case in skipped] == ["stock-P1D-none-demo"]
    assert skipped[0].skip_reason is not None and skipped[0].skip_reason.startswith(
        "explicit skip:"
    )

    assert len(plan.raw_cases) == 1 and len(plan.connection_cases) == 1
    assert plan.connection_cases[0].instances == 6  # 3 轮 × 每轮 2 个
    public, local = plan.planned_public_api_ops(), plan.planned_local_sdk_calls()
    # 公共：可用性 3（被跳过的不计）+ 复权 2×2 + 历史深度子预算 24 + 截断 1 + 延迟 3
    # 本地：raw（构造 + 1 次调用）+ connection（6 实例 × 创建与首调）
    assert (public, local) == (35, 14)
    assert public + local <= probe.pacing.max_calls


def test_env_example_lists_exactly_the_credentials_the_cases_reference() -> None:
    """`.env.example` 里列出的 TAPEHUB_PROBES_* 凭据与用例文件实际引用的一致。"""
    text = (DOCS.parent / ".env.example").read_text(encoding="utf-8")
    listed = set(re.findall(r"^#? ?(TAPEHUB_PROBES_[A-Z0-9_]+)=", text, re.M))
    referenced = {
        name
        for probe in load_probe_files(DOCS.parent / "cases").values()
        for case in (*probe.raw, *probe.connection)
        for name in case.requires.env
    }
    assert referenced <= listed
    assert {"TAPEHUB_PROBES_BASE_URL", "TAPEHUB_PROBES_API_KEY"} <= listed
