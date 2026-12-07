"""catalog 单元测试：目录契约模型、快照读写、摘要与目标地址校验。"""

from __future__ import annotations

import datetime as dt
import json
from pathlib import Path
from typing import Any

import pytest
from pydantic import ValidationError

from support import DEMO_VIEW, MULTI_VIEW, NOW, capability, catalog_payload, merge
from tapehub_probes.catalog import (
    SNAPSHOT_KIND,
    SNAPSHOT_VERSION,
    Capability,
    CatalogResponse,
    HealthResponse,
    ProviderView,
    build_snapshot,
    catalog_digest,
    catalog_from_response,
    load_snapshot,
    normalize_base_url,
    safe_base_url,
    write_snapshot,
)
from tapehub_probes.errors import CatalogError

FIXTURE = Path(__file__).resolve().parents[1] / "fixtures" / "catalog_sample.json"


# ---------------------------------------------------------------------------
# 契约模型
# ---------------------------------------------------------------------------


def test_catalog_response_parses_provider_views() -> None:
    parsed = CatalogResponse.model_validate(catalog_payload(DEMO_VIEW, MULTI_VIEW))
    assert [view.provider for view in parsed.data] == ["demo", "multi"]
    assert parsed.meta.catalog_version == "1"
    assert parsed.meta.generated_at.tzinfo is not None
    bars = [cap for cap in parsed.data[0].capabilities if cap.data_type == "bars"]
    assert bars[0].intervals[0].code == "PT1M"
    assert bars[0].intervals[0].history.retention_days == 30
    assert bars[1].intervals[0].history.start == dt.datetime(
        2010, 1, 1, tzinfo=dt.timezone(dt.timedelta(hours=8))
    )
    quotes = [cap for cap in parsed.data[0].capabilities if cap.data_type == "quotes"]
    assert quotes[0].delivery == ["rest", "sse"]
    assert quotes[0].intervals == [] and quotes[0].adjustments == []


def test_contract_status_is_optional_and_validated() -> None:
    assert ProviderView.model_validate(DEMO_VIEW).contract_status is None
    verified = ProviderView.model_validate({**DEMO_VIEW, "contract_status": "verified"})
    assert verified.contract_status == "verified"
    with pytest.raises(ValidationError):
        ProviderView.model_validate({**DEMO_VIEW, "contract_status": "unknown"})


def test_go_nil_slices_serialized_as_null_become_empty_lists() -> None:
    parsed = Capability.model_validate(
        {
            "data_type": "quotes",
            "asset_types": ["stock"],
            "variants": ["demo"],
            "markets": None,
            "delivery": None,
            "intervals": None,
            "adjustments": None,
            "fields": None,
        }
    )
    assert parsed.markets == parsed.delivery == parsed.intervals == []
    assert parsed.adjustments == parsed.fields == []


def test_absent_list_fields_default_to_empty() -> None:
    parsed = Capability.model_validate(
        {"data_type": "quotes", "asset_types": ["stock"], "variants": ["demo"]}
    )
    assert parsed.fields == [] and parsed.delivery == []


def test_unknown_fields_are_rejected() -> None:
    with pytest.raises(ValidationError) as excinfo:
        Capability.model_validate({**capability("bars"), "notes": "x"})
    assert excinfo.value.errors()[0]["type"] == "extra_forbidden"
    with pytest.raises(ValidationError):
        ProviderView.model_validate({**DEMO_VIEW, "quota": 1})


@pytest.mark.parametrize(
    "override",
    [
        {"variants": ["a", "a"]},
        {"variants": ["auto"]},
        {"variants": []},
        {"variants": ["Bad Variant"]},
        {"markets": [""]},
        {"markets": ["XX"]},
        {"data_type": "trades"},
        {"asset_types": ["bond"]},
        {"intervals": [{"code": "P1Y", "history": {}}]},
        {"adjustments": ["front"]},
        {"delivery": ["websocket"]},
        {"intervals": [{"code": "P1D", "history": {"retention_days": 0}}]},
    ],
)
def test_invalid_capability_declarations_rejected(override: dict[str, Any]) -> None:
    with pytest.raises(ValidationError):
        Capability.model_validate(merge(capability("bars"), override))


def test_bars_capability_without_intervals_is_rejected() -> None:
    with pytest.raises(ValidationError, match="must declare markets, intervals and adjustments"):
        Capability.model_validate(capability("bars", intervals=[], adjustments=[]))


def test_quotes_capability_with_stray_dimensions_is_tolerated() -> None:
    """目录若给 quotes 携带了周期/复权维度不视为不合法：加载器会给出告警并忽略。"""
    parsed = Capability.model_validate(
        capability("quotes", intervals=[{"code": "P1D", "history": {}}])
    )
    assert parsed.data_type == "quotes"


@pytest.mark.parametrize(
    "override",
    [{"provider": "auto"}, {"provider": "Bad"}, {"capabilities": []}],
)
def test_invalid_provider_view_rejected(override: dict[str, Any]) -> None:
    with pytest.raises(ValidationError):
        ProviderView.model_validate(merge(DEMO_VIEW, override))


def test_duplicate_providers_rejected() -> None:
    with pytest.raises(ValidationError, match="duplicate providers"):
        CatalogResponse.model_validate(catalog_payload(DEMO_VIEW, DEMO_VIEW))


def test_health_requires_timezone_aware_timestamp() -> None:
    assert (
        HealthResponse.model_validate(
            {
                "status": "ok",
                "service": "tapehub",
                "version": "0.2.0",
                "api_version": "v1",
                "timestamp": NOW.isoformat(),
            }
        ).version
        == "0.2.0"
    )
    with pytest.raises(ValidationError):
        HealthResponse.model_validate(
            {
                "status": "ok",
                "service": "tapehub",
                "version": "0.2.0",
                "api_version": "v1",
                "timestamp": "2026-01-01T00:00:00",
            }
        )


# ---------------------------------------------------------------------------
# 目录容器、摘要与内容摘要
# ---------------------------------------------------------------------------


def make_catalog(*, health: HealthResponse | None = None) -> Any:
    response = CatalogResponse.model_validate(catalog_payload(DEMO_VIEW, MULTI_VIEW))
    return catalog_from_response(
        response, base_url="http://tapehub.test", health=health, health_note=None
    )


def test_catalog_summary_is_safe_and_complete() -> None:
    health = HealthResponse.model_validate(
        {
            "status": "ok",
            "service": "tapehub",
            "version": "0.2.0",
            "api_version": "v1",
            "timestamp": NOW.isoformat(),
        }
    )
    catalog = make_catalog(health=health)
    summary = catalog.summary()
    assert summary["origin"] == "online"
    assert summary["base_url"] == "http://tapehub.test"
    assert summary["digest"].startswith("sha256:")
    assert summary["health"]["version"] == "0.2.0"
    assert summary["providers"]["demo"] == {
        "enabled": True,
        "runtime_status": "unknown",
        "contract_status": None,
        "capabilities": 3,
        "default_variant": {"stock": "demo"},
    }
    assert json.dumps(summary, ensure_ascii=False)  # 可直接序列化入证据


def test_digest_covers_content_not_volatile_meta() -> None:
    views = CatalogResponse.model_validate(catalog_payload(DEMO_VIEW, MULTI_VIEW)).data
    again = CatalogResponse.model_validate(catalog_payload(DEMO_VIEW, MULTI_VIEW)).data
    assert catalog_digest(views) == catalog_digest(again)
    disabled = CatalogResponse.model_validate(
        catalog_payload(merge(DEMO_VIEW, {"enabled": False}), MULTI_VIEW)
    ).data
    assert catalog_digest(views) != catalog_digest(disabled)
    assert catalog_digest(views) != catalog_digest(views[:1])


def test_catalog_get_returns_none_for_unknown_provider() -> None:
    catalog = make_catalog()
    assert catalog.get("demo") is not None
    assert catalog.get("nope") is None
    assert [view.provider for view in catalog.ordered] == ["demo", "multi"]


# ---------------------------------------------------------------------------
# 快照读写
# ---------------------------------------------------------------------------


def test_snapshot_roundtrip(tmp_path: Path) -> None:
    catalog = make_catalog()
    path = write_snapshot(tmp_path / "snap.json", catalog)
    assert path == tmp_path / "snap.json"
    assert [item.name for item in tmp_path.iterdir()] == ["snap.json"]  # 不留临时文件
    loaded = load_snapshot(path)
    assert loaded.origin == "snapshot"
    assert loaded.digest == catalog.digest
    assert loaded.snapshot_path == str(path)
    assert loaded.summary()["origin"] == "snapshot"
    assert loaded.get("multi").capabilities[0].variants == ["a"]
    document = json.loads(path.read_text(encoding="utf-8"))
    assert document["kind"] == SNAPSHOT_KIND
    assert document["schema_version"] == SNAPSHOT_VERSION
    assert document["source"]["base_url"] == "http://tapehub.test"
    assert build_snapshot(loaded).providers[0].provider == "demo"


def test_snapshot_overwrite_is_atomic(tmp_path: Path) -> None:
    path = tmp_path / "snap.json"
    write_snapshot(path, make_catalog())
    original = path.read_text(encoding="utf-8")
    changed = make_catalog()
    changed.views["demo"].enabled = False
    write_snapshot(path, changed)
    assert path.read_text(encoding="utf-8") != original
    assert load_snapshot(path).get("demo").enabled is False
    assert [item.name for item in tmp_path.iterdir()] == ["snap.json"]


SNAPSHOT_MINIMUM = {
    "kind": SNAPSHOT_KIND,
    "schema_version": 1,
    "captured_at": "2026-01-01T00:00:00+08:00",
    "catalog_meta": {
        "request_id": "r",
        "generated_at": "2026-01-01T00:00:00+08:00",
        "catalog_version": "1",
    },
    "providers": [],
}


def snapshot_text(**changes: Any) -> str:
    """最小快照 JSON 的字段变体：值为 ``None`` 表示删除该键。"""
    document = {**SNAPSHOT_MINIMUM, **changes}
    for key, value in changes.items():
        if value is None:
            document.pop(key)
    return json.dumps(document)


@pytest.mark.parametrize(
    "text",
    [
        "not json",
        "[]",
        snapshot_text(kind="other"),
        snapshot_text(schema_version=99),
        snapshot_text(captured_at="2026-01-01T00:00:00"),  # 无时区偏移
        snapshot_text(extra=1),
        snapshot_text(captured_at=float("nan")),  # 非有限数值
    ],
)
def test_invalid_snapshots_are_config_errors(tmp_path: Path, text: str) -> None:
    path = tmp_path / "snap.json"
    path.write_text(text, encoding="utf-8")
    with pytest.raises(CatalogError):
        load_snapshot(path)


def test_missing_snapshot_file_is_config_error(tmp_path: Path) -> None:
    with pytest.raises(CatalogError, match="无法读取"):
        load_snapshot(tmp_path / "absent.json")


# ---------------------------------------------------------------------------
# 目标地址
# ---------------------------------------------------------------------------


def test_normalize_base_url() -> None:
    assert normalize_base_url("http://127.0.0.1:8000") == "http://127.0.0.1:8000"
    assert normalize_base_url(" https://example.test/tapehub/ ") == "https://example.test/tapehub"
    for bad in (
        "ftp://x",
        "127.0.0.1:8000",
        "http://",
        "http://user:pass@host",
        "http://host?x=1",
        "http://host#frag",
    ):
        with pytest.raises(CatalogError):
            normalize_base_url(bad)


def test_safe_base_url_drops_everything_but_scheme_host_and_path() -> None:
    assert safe_base_url("http://127.0.0.1:8000") == "http://127.0.0.1:8000"
    assert safe_base_url("https://user:secret@host/prefix/?token=abc#x") == "https://host/prefix"


# ---------------------------------------------------------------------------
# 随仓库分发的离线样例
# ---------------------------------------------------------------------------


def test_bundled_sample_snapshot_loads_and_is_marked_non_routable() -> None:
    catalog = load_snapshot(FIXTURE)
    assert len(catalog.views) == len(catalog.ordered) > 0
    assert catalog.base_url.endswith(".invalid")
    assert catalog.health is not None and catalog.health.version == "sample-offline"
    assert all(view.enabled for view in catalog.ordered)
    quotes = [cap for cap in catalog.get("tqsdk").capabilities if cap.data_type == "quotes"]
    assert quotes[0].delivery == ["rest", "sse"]
    assert not [cap for cap in catalog.get("akshare").capabilities if cap.data_type == "quotes"]


def test_normalize_base_url_rejects_invalid_port() -> None:
    with pytest.raises(CatalogError, match="端口无效"):
        normalize_base_url("http://localhost:not-a-port")


def test_normalize_base_url_errors_do_not_echo_secrets() -> None:
    for value in ("token=must-not-leak", "http://user:must-not-leak@localhost:bad"):
        with pytest.raises(CatalogError) as excinfo:
            normalize_base_url(value)
        assert "must-not-leak" not in str(excinfo.value)
