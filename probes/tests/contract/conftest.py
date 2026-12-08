"""契约测试的仓库文件边界：gateway 只开放声明过的结构化契约。"""

from __future__ import annotations

import builtins
import io
import os
from collections.abc import Callable
from pathlib import Path
from typing import Any

import pytest

PROBES_ROOT = Path(__file__).resolve().parents[2]
REPOSITORY_ROOT = PROBES_ROOT.parent
INSTRUMENT_RULES = REPOSITORY_ROOT / "gateway" / "configs" / "instrument_rules.yaml"
PUBLIC_CONTRACTS = REPOSITORY_ROOT / "gateway" / "contracts" / "public_v1"


def _within(path: Path, root: Path) -> bool:
    try:
        path.relative_to(root)
    except ValueError:
        return False
    return True


def _check_path(file: object) -> None:
    if not isinstance(file, str | bytes | os.PathLike):
        return
    path = Path(os.fsdecode(file)).resolve()
    if (
        _within(path, PROBES_ROOT)
        or path == INSTRUMENT_RULES
        or _within(path, PUBLIC_CONTRACTS)
        or not _within(path, REPOSITORY_ROOT)
    ):
        return
    raise AssertionError(f"契约测试不得打开仓库内非契约路径：{path}")


def _guard_path_method(method: Callable[..., Any]) -> Callable[..., Any]:
    def guarded(self: Path, *args: Any, **kwargs: Any) -> Any:
        _check_path(self)
        return method(self, *args, **kwargs)

    return guarded


def _guard_open(function: Callable[..., Any]) -> Callable[..., Any]:
    def guarded(file: object, *args: Any, **kwargs: Any) -> Any:
        _check_path(file)
        return function(file, *args, **kwargs)

    return guarded


@pytest.fixture(autouse=True)
def _repository_file_boundary(monkeypatch: pytest.MonkeyPatch) -> None:
    for name in ("open", "read_text", "read_bytes"):
        monkeypatch.setattr(Path, name, _guard_path_method(getattr(Path, name)))
    monkeypatch.setattr(builtins, "open", _guard_open(builtins.open))
    monkeypatch.setattr(io, "open", _guard_open(io.open))
