"""最低依赖测试入口从结构化 pyproject 取版本。"""

from __future__ import annotations

import importlib.util
from pathlib import Path

import pytest

MODULE_PATH = Path(__file__).resolve().parents[2] / "tools" / "mindeps.py"
SPEC = importlib.util.spec_from_file_location("probes_mindeps", MODULE_PATH)
assert SPEC is not None and SPEC.loader is not None
mindeps = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(mindeps)


def test_minimum_pyyaml_reads_project_dependencies() -> None:
    document = {"project": {"dependencies": ["httpx>=0.27", "pyyaml>=6.0.2"]}}
    assert mindeps.minimum_pyyaml(document) == "6.0.2"


def test_minimum_pyyaml_rejects_missing_or_ambiguous_declaration() -> None:
    with pytest.raises(ValueError, match="恰好"):
        mindeps.minimum_pyyaml({"project": {"dependencies": ["pyyaml>=6", "PyYAML>=6.0.2"]}})


def test_minimum_dependency_commands(tmp_path: Path) -> None:
    pyproject = tmp_path / "pyproject.toml"
    pyproject.write_text(
        '[project]\ndependencies = ["httpx>=0.27", "pyyaml>=6.0.2"]\n', encoding="utf-8"
    )
    commands: list[list[str]] = []
    mindeps.test_minimum_dependencies(pyproject, commands.append)
    assert commands == [
        ["uv", "pip", "install", "pyyaml==6.0.2"],
        ["uv", "run", "--no-sync", "pytest"],
    ]
