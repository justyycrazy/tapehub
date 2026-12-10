"""按锁文件从指定镜像填充 adapter 虚拟环境。"""

from __future__ import annotations

import argparse
import os
import subprocess
import tempfile
from collections.abc import Callable
from pathlib import Path

Runner = Callable[[list[str], dict[str, str] | None], None]


def execute(command: list[str], environment: dict[str, str] | None = None) -> None:
    subprocess.run(command, check=True, env=environment)


def sync_mirror(index: str, runner: Runner = execute) -> None:
    if not index.strip():
        raise ValueError("镜像地址不能为空")
    with tempfile.TemporaryDirectory(prefix="tapehub-adapter-sync-") as directory:
        requirements = Path(directory) / "requirements.txt"
        runner(["uv", "venv", "--allow-existing"], None)
        runner(
            [
                "uv",
                "export",
                "--frozen",
                "--format",
                "requirements.txt",
                "--no-emit-project",
                "--no-emit-workspace",
                "--no-header",
                "--output-file",
                str(requirements),
            ],
            None,
        )
        runner(
            [
                "uv",
                "pip",
                "install",
                "-r",
                str(requirements),
                "--index-url",
                index,
                "--require-hashes",
            ],
            None,
        )
        environment = os.environ.copy()
        environment["UV_DEFAULT_INDEX"] = index
        runner(["uv", "sync", "--frozen"], environment)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("index", help="Python 包镜像地址")
    arguments = parser.parse_args()
    sync_mirror(arguments.index)


if __name__ == "__main__":
    main()
