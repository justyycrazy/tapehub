"""从当前 Python 环境收集第三方许可证、notice 与可审计元数据。"""

import argparse
import importlib.metadata as metadata
import json
import re
import shutil
from pathlib import Path

LICENSE_NAMES = ("LICENSE", "LICENCE", "COPYING", "NOTICE")


def safe_name(value: str) -> str:
    return re.sub(r"[^A-Za-z0-9_.-]+", "_", value).strip(".") or "unknown"


def collect(output: Path) -> None:
    output.mkdir(parents=True, exist_ok=True)
    report: list[dict[str, object]] = []
    distributions = sorted(
        metadata.distributions(),
        key=lambda distribution: safe_name(distribution.metadata.get("Name", "unknown")).lower(),
    )
    for distribution in distributions:
        name = distribution.metadata.get("Name", "unknown")
        directory = output / safe_name(name)
        copied: list[str] = []
        root = Path(distribution.locate_file("")).resolve()
        for item in distribution.files or []:
            if item.is_absolute() or ".." in item.parts:
                continue
            if not item.name.upper().startswith(LICENSE_NAMES):
                continue
            source = Path(distribution.locate_file(item)).resolve()
            if not source.is_file() or not source.is_relative_to(root):
                continue
            relative = Path(*item.parts)
            target = directory / relative
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(source, target)
            copied.append(relative.as_posix())
        report.append(
            {
                "name": name,
                "version": distribution.version,
                "license_expression": distribution.metadata.get("License-Expression", ""),
                "license": distribution.metadata.get("License", ""),
                "files": copied,
            }
        )
    (output / "report.json").write_text(
        json.dumps(report, ensure_ascii=False, indent=2) + "\n",
        encoding="utf-8",
    )


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("output", type=Path)
    arguments = parser.parse_args()
    collect(arguments.output)


if __name__ == "__main__":
    main()
