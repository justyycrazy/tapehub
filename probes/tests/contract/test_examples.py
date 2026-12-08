"""独立示例契约：examples 里的 YAML 必须能被真实加载器解析并成功展开。

文档由同一份示例生成，业务行为断言留在 loader 单元测试，不解析 Markdown。
"""

from __future__ import annotations

import datetime as dt
import re
from pathlib import Path

from tapehub_probes.catalog import ProviderView
from tapehub_probes.loader import build_plan, load_probe_file, load_probe_files

ROOT = Path(__file__).resolve().parents[2]
EXAMPLE = ROOT / "examples" / "demo.yaml"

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


def test_probe_file_example_loads_and_expands() -> None:
    probe = load_probe_file(EXAMPLE)
    plan = build_plan(probe, ProviderView.model_validate(DEMO_VIEW), today=dt.date(2026, 11, 24))

    assert plan.chain_skip_reason is None and plan.warnings == []
    assert plan.chain_cases and plan.raw_cases and plan.connection_cases


def test_env_example_lists_exactly_the_credentials_the_cases_reference() -> None:
    """`.env.example` 里列出的 TAPEHUB_PROBES_* 凭据与用例文件实际引用的一致。"""
    text = (ROOT / ".env.example").read_text(encoding="utf-8")
    listed = set(re.findall(r"^#? ?(TAPEHUB_PROBES_[A-Z0-9_]+)=", text, re.M))
    referenced = {
        name
        for probe in load_probe_files(ROOT / "cases").values()
        for case in (*probe.raw, *probe.connection)
        for name in case.requires.env
    }
    assert listed == referenced | {
        "TAPEHUB_PROBES_BASE_URL",
        "TAPEHUB_PROBES_API_KEY",
    }
