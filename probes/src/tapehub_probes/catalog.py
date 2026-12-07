"""能力目录：``/health`` 与 ``/v1/capabilities`` 的契约模型、快照读写与摘要。

- 真跑的目录来自目标 TapeHub 的在线响应；``list`` / ``run --dry-run`` 只读
  显式的目录快照，零网络。两条路径共用同一组严格模型，离线计划与在线展开
  口径一致；
- 不读取 gateway 的 manifest 作为依据：本地源码可能与目标容器版本不一致，
  唯一依据是目标服务实际返回的目录；
- 目录与 ``/health`` 不含凭据，可整份入证据，使报告能对应到具体部署版本。
  真跑不会静默拿旧快照代替在线目录（``--capabilities`` 在真跑中只是比对锚点）。
"""

from __future__ import annotations

import contextlib
import hashlib
import json
import os
import tempfile
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path
from typing import Annotated, Any, Literal
from urllib.parse import urlsplit, urlunsplit

from pydantic import (
    BaseModel,
    BeforeValidator,
    ConfigDict,
    Field,
    field_validator,
    model_validator,
)

from tapehub_probes.errors import CatalogError
from tapehub_probes.schema import (
    MARKET_EXCHANGES,
    PROVIDER_NAME_RE,
    Adjust,
    AssetType,
    AwareDatetime,
    Delivery,
    IntervalCode,
)

SNAPSHOT_VERSION = 1
SNAPSHOT_KIND = "tapehub-probes.capability-snapshot"


def _none_to_list(value: Any) -> Any:
    """Go 的 nil 切片序列化为 ``null``：目录列表字段统一按空列表处理。"""
    return [] if value is None else value


_StrList = Annotated[list[str], BeforeValidator(_none_to_list)]
_AssetList = Annotated[list[AssetType], BeforeValidator(_none_to_list)]
_DeliveryList = Annotated[list[Delivery], BeforeValidator(_none_to_list)]
_AdjustList = Annotated[list[Adjust], BeforeValidator(_none_to_list)]


def _unique_non_blank(value: list[str], label: str) -> list[str]:
    if any(not item.strip() for item in value):
        raise ValueError(f"{label} contains a blank entry")
    if len(set(value)) != len(value):
        raise ValueError(f"{label} contains duplicates")
    return value


class _Strict(BaseModel):
    model_config = ConfigDict(extra="forbid", validate_default=True)


class HistoryDecl(_Strict):
    """周期级历史声明：``start``（最早可查）、``end`` 或滚动保留天数。"""

    start: AwareDatetime | None = None
    end: AwareDatetime | None = None
    retention_days: int | None = Field(default=None, ge=1, le=100000)


class IntervalEntry(_Strict):
    code: IntervalCode
    history: HistoryDecl = Field(default_factory=HistoryDecl)


class Capability(_Strict):
    """一条能力声明；可按市场对公共交易所集合作进一步收窄。"""

    data_type: Literal["bars", "quotes"]
    markets: _StrList = Field(default_factory=list)
    exchanges: dict[str, _StrList] = Field(default_factory=dict)
    asset_types: _AssetList = Field(min_length=1)
    delivery: _DeliveryList = Field(default_factory=list)
    variants: list[str] = Field(min_length=1)
    intervals: Annotated[list[IntervalEntry], BeforeValidator(_none_to_list)] = Field(
        default_factory=list
    )
    adjustments: _AdjustList = Field(default_factory=list)
    fields: _StrList = Field(default_factory=list)

    @field_validator("markets", "variants", "asset_types")
    @classmethod
    def _entries(cls, value: list[str], info: Any) -> list[str]:
        return _unique_non_blank(value, info.field_name)

    @field_validator("markets")
    @classmethod
    def _markets(cls, value: list[str]) -> list[str]:
        for market in value:
            if market not in MARKET_EXCHANGES:
                raise ValueError(f"unknown market {market!r} in capability declaration")
        return value

    @field_validator("variants")
    @classmethod
    def _variants(cls, value: list[str]) -> list[str]:
        for variant in value:
            if variant == "auto" or not PROVIDER_NAME_RE.fullmatch(variant):
                raise ValueError(f"invalid variant {variant!r} in capability declaration")
        return value

    @field_validator("exchanges")
    @classmethod
    def _exchange_scope(cls, value: dict[str, list[str]]) -> dict[str, list[str]]:
        for market, exchanges in value.items():
            if not market.strip():
                raise ValueError("exchanges contains a blank market")
            if not exchanges:
                raise ValueError(f"exchanges.{market} must not be empty")
            _unique_non_blank(exchanges, f"exchanges.{market}")
        return value

    @model_validator(mode="after")
    def _shape(self) -> Capability:
        # quotes 的周期/复权维度必须为空（operation match 显式声明 null）；
        # 若目录仍携带，加载器会给出告警，这里不因此拒绝整份目录
        if self.data_type == "bars" and not (self.markets and self.intervals and self.adjustments):
            raise ValueError("bars capability must declare markets, intervals and adjustments")
        if not set(self.exchanges) <= set(self.markets):
            raise ValueError("exchanges references a market outside markets")
        return self


class ProviderView(_Strict):
    """``/v1/capabilities`` 中的单条 Provider 数据。"""

    provider: str
    enabled: bool
    runtime_status: str = "unknown"
    contract_status: Literal["verified", "unverified", "mismatch"] | None = None
    default_variant: dict[str, str] = Field(default_factory=dict)
    capabilities: list[Capability] = Field(min_length=1)

    @field_validator("provider")
    @classmethod
    def _provider(cls, value: str) -> str:
        if value == "auto" or not PROVIDER_NAME_RE.fullmatch(value):
            raise ValueError(f"invalid provider name {value!r} in capability catalog")
        return value


class CatalogMeta(_Strict):
    request_id: str
    generated_at: AwareDatetime
    catalog_version: str


class CatalogResponse(_Strict):
    """``GET /v1/capabilities`` 响应：``data`` 为全部 Provider 视图，``meta`` 为目录元信息。"""

    data: list[ProviderView]
    meta: CatalogMeta

    @model_validator(mode="after")
    def _unique_providers(self) -> CatalogResponse:
        names = [view.provider for view in self.data]
        if len(set(names)) != len(names):
            raise ValueError(f"capability catalog has duplicate providers: {sorted(names)}")
        return self


class HealthResponse(_Strict):
    """``GET /health``：不鉴权、不访问上游，携带部署版本。"""

    status: str
    service: str
    version: str
    api_version: str
    timestamp: AwareDatetime


class SnapshotSource(_Strict):
    mode: Literal["online"] = "online"
    base_url: str


class SnapshotDoc(_Strict):
    """能力目录快照文件：``snapshot`` 子命令写入，``list`` / dry-run 读取。"""

    kind: str
    schema_version: int
    captured_at: AwareDatetime
    source: SnapshotSource
    health: HealthResponse | None = None
    catalog_meta: CatalogMeta
    providers: list[ProviderView]

    @model_validator(mode="after")
    def _identity(self) -> SnapshotDoc:
        if self.kind != SNAPSHOT_KIND:
            raise ValueError(f"not a capability snapshot (kind={self.kind!r})")
        if self.schema_version != SNAPSHOT_VERSION:
            raise ValueError(
                f"unsupported snapshot schema_version {self.schema_version!r}; "
                f"expected {SNAPSHOT_VERSION}"
            )
        names = [view.provider for view in self.providers]
        if len(set(names)) != len(names):
            raise ValueError(f"snapshot has duplicate providers: {sorted(names)}")
        return self


def normalize_base_url(value: str) -> str:
    """校验目标 TapeHub 基础地址：仅 http/https，不带 userinfo、查询串或片段。"""
    stripped = value.strip()
    parts = urlsplit(stripped)
    if parts.scheme not in ("http", "https") or not parts.netloc:
        raise CatalogError("TAPEHUB_PROBES_BASE_URL 无效（需为 http(s)://host[:port][/前缀]）")
    try:
        _ = parts.port
    except ValueError as exc:
        raise CatalogError("TAPEHUB_PROBES_BASE_URL 端口无效") from exc
    if parts.username is not None or parts.password is not None:
        raise CatalogError(
            "TAPEHUB_PROBES_BASE_URL 不得携带 userinfo；API Key 只经 X-Api-Key 头发送"
        )
    if parts.query or parts.fragment:
        raise CatalogError("TAPEHUB_PROBES_BASE_URL 不得携带查询串或片段")
    return stripped.rstrip("/")


def safe_base_url(base_url: str) -> str:
    """证据中使用的安全表示：只保留 scheme / host / port / 路径前缀。

    userinfo、查询串与片段一律丢弃：即使配置里混入了凭据，也不会进入证据。
    """
    parts = urlsplit(base_url)
    host = (parts.hostname or "").lower()
    try:
        port = parts.port
    except ValueError:
        port = None
    if ":" in host:  # IPv6 字面量需要方括号
        host = f"[{host}]"
    netloc = f"{host}:{port}" if port is not None else host
    return urlunsplit((parts.scheme, netloc, parts.path.rstrip("/"), "", ""))


def _reject_non_finite(token: str) -> Any:
    raise ValueError(f"目录快照含非法 JSON 常量 {token}")


def _canonical_views(views: list[ProviderView]) -> str:
    return json.dumps(
        [view.model_dump(mode="json") for view in views],
        ensure_ascii=False,
        sort_keys=True,
        separators=(",", ":"),
    )


def catalog_digest(views: list[ProviderView]) -> str:
    """目录内容摘要：只覆盖 Provider 视图（不含 request_id / generated_at 等易变元信息）。"""
    return "sha256:" + hashlib.sha256(_canonical_views(views).encode("utf-8")).hexdigest()


@dataclass(frozen=True, slots=True)
class Catalog:
    """一次运行所见的能力目录：在线抓取或离线快照，下游不区分来源。"""

    views: dict[str, ProviderView]
    origin: Literal["online", "snapshot"]
    captured_at: datetime
    base_url: str
    meta: CatalogMeta
    health: HealthResponse | None = None
    health_note: str | None = None
    snapshot_path: str | None = None

    @property
    def ordered(self) -> list[ProviderView]:
        return list(self.views.values())

    @property
    def digest(self) -> str:
        return catalog_digest(self.ordered)

    def get(self, provider: str) -> ProviderView | None:
        return self.views.get(provider)

    def summary(self) -> dict[str, Any]:
        """写入证据的目录摘要：来源、部署版本、内容摘要与逐 Provider 概况。"""
        return {
            "origin": self.origin,
            "captured_at": self.captured_at.isoformat(),
            "base_url": safe_base_url(self.base_url),
            "catalog_version": self.meta.catalog_version,
            "digest": self.digest,
            "snapshot_path": self.snapshot_path,
            "health": (
                {
                    "status": self.health.status,
                    "service": self.health.service,
                    "version": self.health.version,
                    "api_version": self.health.api_version,
                }
                if self.health is not None
                else None
            ),
            "health_note": self.health_note,
            "providers": {
                name: {
                    "enabled": view.enabled,
                    "runtime_status": view.runtime_status,
                    "contract_status": view.contract_status,
                    "capabilities": len(view.capabilities),
                    "default_variant": dict(view.default_variant),
                }
                for name, view in self.views.items()
            },
        }


def build_snapshot(catalog: Catalog) -> SnapshotDoc:
    return SnapshotDoc(
        kind=SNAPSHOT_KIND,
        schema_version=SNAPSHOT_VERSION,
        captured_at=catalog.captured_at,
        source=SnapshotSource(mode="online", base_url=safe_base_url(catalog.base_url)),
        health=catalog.health,
        catalog_meta=catalog.meta,
        providers=catalog.ordered,
    )


def write_snapshot(path: Path, catalog: Catalog) -> Path:
    """原子写入快照：先写同目录临时文件再 ``os.replace``，不留半份文件。"""
    document = build_snapshot(catalog)
    payload = json.dumps(
        document.model_dump(mode="json"), ensure_ascii=False, indent=2, allow_nan=False
    )
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, temp_name = tempfile.mkstemp(prefix=f".{path.name}.", suffix=".tmp", dir=path.parent)
    try:
        with os.fdopen(fd, "w", encoding="utf-8", newline="\n") as handle:
            handle.write(payload)
            handle.write("\n")
        os.replace(temp_name, path)
    except BaseException:
        with contextlib.suppress(OSError):
            os.unlink(temp_name)
        raise
    return path


def load_snapshot(path: Path) -> Catalog:
    """读取并校验目录快照；任何结构或契约问题都是 ``CatalogError``（退出码 2）。"""
    path = Path(path)
    try:
        raw = path.read_text(encoding="utf-8")
    except OSError as exc:
        raise CatalogError(f"无法读取能力目录快照 {path}: {exc}") from exc
    try:
        payload = json.loads(raw, parse_constant=_reject_non_finite)
        document = SnapshotDoc.model_validate(payload)
    except ValueError as exc:
        raise CatalogError(f"能力目录快照 {path} 不合法：{exc}") from exc
    views: dict[str, ProviderView] = {}
    for view in document.providers:
        if view.provider in views:
            raise CatalogError(f"能力目录快照 {path} 含重复 provider {view.provider!r}")
        views[view.provider] = view
    return Catalog(
        views=views,
        origin="snapshot",
        captured_at=document.captured_at,
        base_url=document.source.base_url,
        meta=document.catalog_meta,
        health=document.health,
        snapshot_path=str(path),
    )


def catalog_from_response(
    response: CatalogResponse,
    *,
    base_url: str,
    health: HealthResponse | None,
    health_note: str | None,
) -> Catalog:
    views: dict[str, ProviderView] = {view.provider: view for view in response.data}
    return Catalog(
        views=views,
        origin="online",
        captured_at=response.meta.generated_at,
        base_url=base_url,
        meta=response.meta,
        health=health,
        health_note=health_note,
    )
