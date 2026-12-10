import json
import subprocess
from pathlib import Path

import pytest
from tools import licensereview


def test_summarize_reports_missing_metadata_and_files(tmp_path: Path) -> None:
    path = tmp_path / "tapehub-tqsdk-adapter.licenses.json"
    path.write_text(
        json.dumps(
            [
                {
                    "name": "tqsdk-sm",
                    "version": "1.0.5",
                    "license_expression": "",
                    "license": "UNKNOWN",
                    "files": [],
                },
                {
                    "name": "documented",
                    "version": "1.0.0",
                    "license_expression": "MIT",
                    "license": "",
                    "files": ["LICENSE"],
                },
            ]
        ),
        encoding="utf-8",
    )

    report = licensereview.summarize([path])

    assert report == {
        "review_required": True,
        "packages": [
            {
                "image": "tapehub-tqsdk-adapter",
                "name": "tqsdk-sm",
                "version": "1.0.5",
                "reasons": ["缺少许可证元数据", "未收集到许可证或 notice 文件"],
            }
        ],
    }


def test_copy_report_removes_temporary_container(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    calls: list[list[str]] = []

    def run(arguments: list[str], **_: object) -> subprocess.CompletedProcess[str]:
        calls.append(arguments)
        if arguments[:2] == ["docker", "create"]:
            return subprocess.CompletedProcess(arguments, 0, stdout="container-id\n")
        return subprocess.CompletedProcess(arguments, 0, stdout="")

    monkeypatch.setattr(licensereview.subprocess, "run", run)
    destination = tmp_path / "report.json"
    licensereview.copy_report("registry.example/image:1.0.0", destination)

    assert calls == [
        ["docker", "create", "registry.example/image:1.0.0"],
        ["docker", "cp", "container-id:/licenses/python/report.json", str(destination)],
        ["docker", "rm", "container-id"],
    ]
