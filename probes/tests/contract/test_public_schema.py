"""公共 schema 对照：probes 的严格模型必须接受 gateway schema 允许的一切响应形状。

probes 不引入 JSON Schema 校验依赖，只读取 ``gateway/contracts/public_v1/schemas`` 并逐对象比对：
属性集合一致、schema 可选则模型不强制必填、schema 可空则模型接受 None。模型比 schema 宽松的地方
（例如错误包络的 ``request_id`` 在模型里可空）不强制收紧。
"""

from __future__ import annotations

from typing import Any, get_args

import pytest
from pydantic import BaseModel

from support import public_api_contract, public_schema
from tapehub_probes.catalog import (
    Capability,
    CatalogMeta,
    CatalogResponse,
    HealthResponse,
    HistoryDecl,
    IntervalEntry,
    ProviderView,
)
from tapehub_probes.executor import (
    Bar,
    BarsData,
    BarsMeta,
    BarsResponse,
    ErrorBody,
    ErrorEnvelope,
    HeartbeatFrame,
    Quote,
    QuoteData,
    QuoteFrame,
    QuoteMeta,
    QuoteResponse,
    StatusFrame,
)

_VIEW = "/properties/data/items"
_CAPABILITY = _VIEW + "/properties/capabilities/items"

# (schema 文档, 文档内 JSON Pointer, pydantic 模型)：Pointer 定位到被比对的对象 schema。
MODELS: list[tuple[str, str, type[BaseModel]]] = [
    ("health", "", HealthResponse),
    ("error", "", ErrorEnvelope),
    ("error", "/properties/error", ErrorBody),
    ("bars", "", BarsResponse),
    ("bars", "/properties/data", BarsData),
    ("bars", "/properties/meta", BarsMeta),
    ("bars", "/$defs/Bar", Bar),
    ("quote", "", QuoteResponse),
    ("quote", "/properties/data", QuoteData),
    ("quote", "/properties/meta", QuoteMeta),
    ("quote", "/$defs/Quote", Quote),
    ("stream", "/$defs/StatusFrame/properties/data", StatusFrame),
    ("stream", "/$defs/QuoteFrame/properties/data", QuoteFrame),
    ("stream", "/$defs/HeartbeatFrame/properties/data", HeartbeatFrame),
    ("capabilities", "", CatalogResponse),
    ("capabilities", _VIEW, ProviderView),
    ("capabilities", _CAPABILITY, Capability),
    ("capabilities", _CAPABILITY + "/properties/intervals/items", IntervalEntry),
    ("capabilities", "/$defs/History", HistoryDecl),
    ("capabilities", "/properties/meta", CatalogMeta),
    ("provider_capabilities", "/properties/data", ProviderView),
    ("provider_capabilities", "/properties/meta", CatalogMeta),
]

# probes 不调用标的解析接口，没有对应的严格模型；其余有样本的文档都必须纳入比对。
UNMODELLED = {"resolve"}


def at(document: dict[str, Any], pointer: str) -> dict[str, Any]:
    """按文档内 JSON Pointer 取节点，途中遇到的 $ref 先解析。"""
    node: Any = document
    for token in pointer.split("/")[1:] if pointer else []:
        node = resolve(node, document)[token]
    return node


def resolve(node: dict[str, Any], document: dict[str, Any]) -> dict[str, Any]:
    """跟随文档内的 $ref。"""
    while "$ref" in node:
        node = at(document, node["$ref"].removeprefix("#"))
    return node


def schema_allows_null(node: dict[str, Any], document: dict[str, Any]) -> bool:
    node = resolve(node, document)
    if "anyOf" in node:
        return any(schema_allows_null(choice, document) for choice in node["anyOf"])
    kinds = node.get("type", [])
    kinds = [kinds] if isinstance(kinds, str) else kinds
    return "null" in kinds


def annotation_allows_none(annotation: Any) -> bool:
    args = get_args(annotation)
    return len(args) > 0 and type(None) in args


@pytest.mark.parametrize(
    ("document", "pointer", "model"),
    MODELS,
    ids=[document + (pointer or "/root") for document, pointer, _model in MODELS],
)
def test_strict_model_accepts_everything_the_schema_allows(
    document: str, pointer: str, model: type[BaseModel]
) -> None:
    schema = public_schema(document)
    node = resolve(at(schema, pointer), schema)
    properties = node["properties"]
    required = set(node.get("required", []))
    label = f"{document}{pointer or '（根）'}"

    assert set(properties) == set(model.model_fields), (
        f"{label}：schema 属性 {sorted(properties)} 与 {model.__name__} 字段 "
        f"{sorted(model.model_fields)} 不一致"
    )
    for name, field in model.model_fields.items():
        if name not in required:
            assert not field.is_required(), f"{label}.{name}：schema 可选，模型却强制必填"
        if schema_allows_null(properties[name], schema):
            assert annotation_allows_none(field.annotation), (
                f"{label}.{name}：schema 可空，{model.__name__} 不接受 None"
            )


def test_every_sampled_document_is_compared() -> None:
    """有响应样本的文档都必须纳入比对；新增文档时必须显式建模或登记为不建模。"""
    sampled = {
        request["sample"].removesuffix("_closed")
        for request in public_api_contract()["requests"]
        if request.get("sample")
    }
    compared = {document for document, _pointer, _model in MODELS}
    assert sampled - compared == UNMODELLED, sorted(sampled - compared)
    assert not compared - sampled, sorted(compared - sampled)
