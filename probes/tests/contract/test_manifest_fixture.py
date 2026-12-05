"""用 Go manifest 校验离线目录夹具；也可显式执行本文件更新夹具。"""

from __future__ import annotations

import copy
import datetime as dt
import json
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
MANIFESTS = ROOT.parent / "gateway" / "configs" / "providers"
FIXTURE = ROOT / "tests" / "fixtures" / "catalog_sample.json"


def json_value(value):
    if isinstance(value, (dt.datetime, dt.date)):
        return value.isoformat()
    return value


def normalized_capability(capability: dict) -> dict:
    result = {
        "data_type": capability["data_type"],
        "markets": capability["markets"],
    }
    if capability.get("exchanges"):
        result["exchanges"] = capability["exchanges"]
    result.update(
        {
            "asset_types": capability["asset_types"],
            "delivery": capability["delivery"],
            "variants": capability["variants"],
            "intervals": [
                {
                    "code": entry["code"],
                    "history": {
                        "start": json_value(entry.get("history", {}).get("start")),
                        "end": json_value(entry.get("history", {}).get("end")),
                        "retention_days": entry.get("history", {}).get("retention_days"),
                    },
                }
                for entry in capability.get("intervals", [])
            ],
            "adjustments": capability.get("adjustments", []),
            "fields": capability["fields"],
        }
    )
    return result


def normalized_views(manifest_dir: Path, template: dict) -> list[dict]:
    existing = {view["provider"]: view for view in template["providers"]}
    views = []
    for path in sorted(manifest_dir.glob("*.yaml")):
        manifest = yaml.safe_load(path.read_text(encoding="utf-8"))
        name = manifest["provider"]
        capabilities = [normalized_capability(cap) for cap in manifest["capabilities"]]
        assets = dict.fromkeys(asset for cap in capabilities for asset in cap["asset_types"])
        defaults = {
            asset: manifest.get("default_variant_by_asset", {}).get(
                asset, manifest["default_variant"]
            )
            for asset in assets
        }
        previous = existing.get(name, {})
        view = {
            "provider": name,
            "enabled": True,
            "runtime_status": previous.get("runtime_status", "unknown"),
            "default_variant": defaults,
            "capabilities": capabilities,
        }
        if "contract_status" in previous:
            view["contract_status"] = previous["contract_status"]
        views.append(view)
    # enabled/runtime_status/contract_status 属于部署态；契约比较只复用已有值，不从 manifest 推导。
    return views


def expected_document(manifest_dir: Path, template: dict) -> dict:
    expected = copy.deepcopy(template)
    expected["providers"] = normalized_views(manifest_dir, template)
    expected["catalog_meta"]["catalog_version"] = "1"
    return expected


def test_case_files_cover_all_manifest_providers() -> None:
    manifest_names = {
        yaml.safe_load(path.read_text(encoding="utf-8"))["provider"]
        for path in MANIFESTS.glob("*.yaml")
    }
    case_names = {path.stem for path in (ROOT / "cases").glob("*.yaml")}
    assert case_names == manifest_names


def test_catalog_fixture_is_derived_from_go_manifests() -> None:
    template = json.loads(FIXTURE.read_text(encoding="utf-8"))
    actual = json.loads(FIXTURE.read_text(encoding="utf-8"))
    assert actual["providers"] == normalized_views(MANIFESTS, template)
    assert actual["catalog_meta"]["catalog_version"] == "1"


if __name__ == "__main__" and "--write" in sys.argv:
    document = json.loads(FIXTURE.read_text(encoding="utf-8"))
    updated = expected_document(MANIFESTS, document)
    FIXTURE.write_text(json.dumps(updated, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
