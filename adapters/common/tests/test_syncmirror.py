"""镜像同步入口的跨平台命令测试。"""

from __future__ import annotations

import importlib.util
from pathlib import Path

import pytest

MODULE_PATH = Path(__file__).resolve().parents[2] / "tools" / "syncmirror.py"
SPEC = importlib.util.spec_from_file_location("adapter_syncmirror", MODULE_PATH)
assert SPEC is not None and SPEC.loader is not None
syncmirror = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(syncmirror)


def test_sync_mirror_uses_argument_commands_and_requested_index() -> None:
    calls: list[tuple[list[str], dict[str, str] | None]] = []

    def runner(command: list[str], environment: dict[str, str] | None) -> None:
        calls.append((command, environment))

    index = "https://mirror.example/simple"
    syncmirror.sync_mirror(index, runner)

    assert len(calls) == 4
    assert calls[0] == (["uv", "venv", "--allow-existing"], None)
    assert calls[1][0][:2] == ["uv", "export"]
    assert "--frozen" in calls[1][0] and "--require-hashes" not in calls[1][0]
    requirements = calls[1][0][calls[1][0].index("--output-file") + 1]
    assert Path(requirements).name == "requirements.txt"
    assert calls[2] == (
        [
            "uv",
            "pip",
            "install",
            "-r",
            requirements,
            "--index-url",
            index,
            "--require-hashes",
        ],
        None,
    )
    assert calls[3][0] == ["uv", "sync", "--frozen"]
    assert calls[3][1] is not None and calls[3][1]["UV_DEFAULT_INDEX"] == index


def test_sync_mirror_rejects_empty_index() -> None:
    with pytest.raises(ValueError, match="不能为空"):
        syncmirror.sync_mirror(" ")
