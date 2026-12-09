"""按 pyproject 声明的最低 PyYAML 版本重跑 probes 测试。"""

from __future__ import annotations

import argparse
import re
import subprocess
import tomllib
from collections.abc import Callable
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[1]
Runner = Callable[[list[str]], None]


def execute(command: list[str]) -> None:
    subprocess.run(command, check=True)


def minimum_pyyaml(document: dict[str, Any]) -> str:
    dependencies = document.get("project", {}).get("dependencies", [])
    versions = []
    for requirement in dependencies:
        match = re.fullmatch(r"pyyaml\s*>=\s*(\d+(?:\.\d+)*)", requirement, re.IGNORECASE)
        if match is not None:
            versions.append(match[1])
    if len(versions) != 1:
        raise ValueError("project.dependencies 必须恰好声明一个 pyyaml>=最低版本")
    return versions[0]


def test_minimum_dependencies(pyproject: Path, runner: Runner = execute) -> None:
    document = tomllib.loads(pyproject.read_text(encoding="utf-8"))
    version = minimum_pyyaml(document)
    runner(["uv", "pip", "install", f"pyyaml=={version}"])
    runner(["uv", "run", "--no-sync", "pytest"])


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--pyproject", type=Path, default=ROOT / "pyproject.toml")
    arguments = parser.parse_args()
    test_minimum_dependencies(arguments.pyproject)


if __name__ == "__main__":
    main()
