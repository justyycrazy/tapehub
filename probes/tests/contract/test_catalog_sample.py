"""离线样例快照：由 gateway 的真实能力目录样本派生，仓库不再另存一份目录拷贝。"""

from __future__ import annotations

from pathlib import Path

from support import public_sample
from tapehub_probes.catalog import ProviderView, load_snapshot
from tapehub_probes.schema import ASSET_TYPES

ROOT = Path(__file__).resolve().parents[2]


def test_case_files_cover_exactly_the_sampled_providers() -> None:
    """每家在目录样本中声明的 Provider 都有一份用例文件，反之亦然。"""
    sampled = {view["provider"] for view in public_sample("capabilities")["data"]}
    case_names = {path.stem for path in (ROOT / "cases").glob("*.yaml")}
    assert case_names == sampled


def test_sample_snapshot_round_trips_gateway_capabilities(sample_snapshot: Path) -> None:
    """快照中的 Provider 视图与 gateway 样本逐家一致，部署态字段原样保留。"""
    catalog = load_snapshot(sample_snapshot)
    expected = {
        view["provider"]: ProviderView.model_validate(view)
        for view in public_sample("capabilities")["data"]
    }
    assert set(catalog.views) == set(expected)
    for name, view in expected.items():
        assert catalog.views[name] == view, name


def test_sample_catalog_honours_contract_delivery_semantics(sample_snapshot: Path) -> None:
    catalog = load_snapshot(sample_snapshot)
    assert len(catalog.views) == len(catalog.ordered) > 0
    for view in catalog.ordered:
        assert set(view.default_variant) <= ASSET_TYPES, view.provider
        for capability in view.capabilities:
            if capability.data_type == "quotes":
                assert set(capability.delivery) <= {"rest", "sse"}, view.provider
                assert "sse" not in capability.delivery or "rest" in capability.delivery
            else:
                assert capability.delivery == ["rest"], view.provider
