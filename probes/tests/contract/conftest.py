"""契约测试的仓库文件边界：把 tests/support.py 的路径判定装到运行时的文件读取入口上。"""

from __future__ import annotations

import builtins
import io
from collections.abc import Callable
from pathlib import Path
from typing import Any

import pytest

from support import assert_contract_read


def _guard_path_method(method: Callable[..., Any]) -> Callable[..., Any]:
    def guarded(self: Path, *args: Any, **kwargs: Any) -> Any:
        assert_contract_read(self)
        return method(self, *args, **kwargs)

    return guarded


def _guard_open(function: Callable[..., Any]) -> Callable[..., Any]:
    def guarded(file: object, *args: Any, **kwargs: Any) -> Any:
        assert_contract_read(file)
        return function(file, *args, **kwargs)

    return guarded


@pytest.fixture(autouse=True)
def _repository_file_boundary(monkeypatch: pytest.MonkeyPatch) -> None:
    for name in ("open", "read_text", "read_bytes"):
        monkeypatch.setattr(Path, name, _guard_path_method(getattr(Path, name)))
    monkeypatch.setattr(builtins, "open", _guard_open(builtins.open))
    monkeypatch.setattr(io, "open", _guard_open(io.open))
