"""仓库边界：probes 只经文件契约接触 gateway，不接触 adapters，也不 import 两者的源码。"""

from __future__ import annotations

import ast
import re
from collections.abc import Iterator
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SOURCE = ROOT / "src" / "tapehub_probes"
CONTRACT_TESTS = ROOT / "tests" / "contract"
# gateway 的标的规则 YAML 是统一标准码的唯一事实源；除此之外只读公共契约制品。
FILE_CONTRACTS = ("gateway/configs/instrument_rules.yaml", "gateway/contracts/public_v1")
# support.py 是公共契约制品的唯一读取入口，同样纳入扫描。
SCANNED = (*sorted(CONTRACT_TESTS.glob("test_*.py")), ROOT / "tests" / "support.py")
BANNED_IMPORT_PREFIXES = ("tapehub_adapter_", "gateway")
ADAPTERS = "adapters"
SCOPES = (ast.Module, ast.ClassDef, ast.FunctionDef, ast.AsyncFunctionDef)


def imported_modules(tree: ast.Module) -> Iterator[str]:
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                yield alias.name
        elif isinstance(node, ast.ImportFrom) and node.module:
            yield node.module


def string_literals(tree: ast.Module) -> Iterator[tuple[int, str]]:
    """字符串字面量 (行号, 值)；docstring 是给人读的说明，不计入。"""
    docstrings: set[int] = set()
    for node in ast.walk(tree):
        if isinstance(node, SCOPES) and node.body:
            first = node.body[0]
            if (
                isinstance(first, ast.Expr)
                and isinstance(first.value, ast.Constant)
                and isinstance(first.value.value, str)
            ):
                docstrings.add(first.value.lineno)
    for node in ast.walk(tree):
        if (
            isinstance(node, ast.Constant)
            and isinstance(node.value, str)
            and node.lineno not in docstrings
        ):
            yield node.lineno, node.value


def test_source_never_imports_other_components() -> None:
    offenders: list[str] = []
    for path in sorted(SOURCE.rglob("*.py")):
        tree = ast.parse(path.read_text(encoding="utf-8"))
        offenders += [
            f"{path.relative_to(ROOT)}: import {module}"
            for module in imported_modules(tree)
            if module.startswith(BANNED_IMPORT_PREFIXES)
        ]
        offenders += [
            f"{path.relative_to(ROOT)}:{lineno}: 引用 adapter 包 {value!r}"
            for lineno, value in string_literals(tree)
            if "tapehub_adapter_" in value
        ]
    assert offenders == [], offenders


def test_contract_tests_reach_gateway_only_through_file_contracts() -> None:
    referenced: list[str] = []
    offenders: list[str] = []
    for path in SCANNED:
        if path == Path(__file__).resolve():
            continue
        text = path.read_text(encoding="utf-8")
        offenders += [
            f"{path.name}:{lineno}: 引用 adapters 路径 {value!r}"
            for lineno, value in string_literals(ast.parse(text))
            if ADAPTERS in value
        ]
        for chain in re.findall(r'ROOT\.parent((?:\s*/\s*"[^"]*")+)', text):
            referenced.append("/".join(re.findall(r'"([^"]*)"', chain)))
    assert offenders == [], offenders
    assert referenced, "契约测试应当读取 gateway 的配置与公共契约制品"
    unknown = [item for item in referenced if not item.startswith(FILE_CONTRACTS)]
    assert unknown == [], unknown
