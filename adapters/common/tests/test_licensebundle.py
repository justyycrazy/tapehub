import importlib.metadata as metadata
import json
from pathlib import Path

import pytest
from tools import licensebundle


def fake_distribution(root: Path, records: list[str]) -> metadata.PathDistribution:
    info = root / "demo-1.0.0.dist-info"
    info.mkdir(parents=True)
    (info / "METADATA").write_text(
        "Metadata-Version: 2.1\nName: Demo\nVersion: 1.0.0\nLicense-Expression: MIT\n",
        encoding="utf-8",
    )
    (info / "RECORD").write_text("\n".join(records) + "\n", encoding="utf-8")
    return metadata.PathDistribution(info)


def test_collect_copies_license_files_and_metadata(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    root = tmp_path / "site-packages"
    (root / "demo").mkdir(parents=True)
    (root / "demo/LICENSE").write_text("MIT license", encoding="utf-8")
    (root / "demo/NOTICE.txt").write_text("third-party notice", encoding="utf-8")
    (root / "demo/data.txt").write_text("not a license", encoding="utf-8")
    distribution = fake_distribution(
        root,
        ["demo/LICENSE,,", "demo/NOTICE.txt,,", "demo/data.txt,,"],
    )
    monkeypatch.setattr(licensebundle.metadata, "distributions", lambda: [distribution])

    output = tmp_path / "licenses"
    licensebundle.collect(output)

    assert (output / "Demo/demo/LICENSE").read_text(encoding="utf-8") == "MIT license"
    assert (output / "Demo/demo/NOTICE.txt").read_text(encoding="utf-8") == "third-party notice"
    assert not (output / "Demo/demo/data.txt").exists()
    report = json.loads((output / "report.json").read_text(encoding="utf-8"))
    assert report == [
        {
            "name": "Demo",
            "version": "1.0.0",
            "license_expression": "MIT",
            "license": "",
            "files": ["demo/LICENSE", "demo/NOTICE.txt"],
        }
    ]


def test_collect_rejects_parent_and_absolute_paths(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    root = tmp_path / "site-packages"
    root.mkdir()
    outside = tmp_path / "outside"
    outside.mkdir()
    (outside / "LICENSE").write_text("outside", encoding="utf-8")
    absolute = tmp_path / "absolute"
    absolute.mkdir()
    (absolute / "LICENSE").write_text("absolute", encoding="utf-8")
    distribution = fake_distribution(
        root,
        ["../outside/LICENSE,,", f"{absolute}/LICENSE,,"],
    )
    monkeypatch.setattr(licensebundle.metadata, "distributions", lambda: [distribution])

    output = tmp_path / "licenses"
    licensebundle.collect(output)

    report = json.loads((output / "report.json").read_text(encoding="utf-8"))
    assert report[0]["files"] == []
    assert not (output / "Demo").exists()


def test_safe_name() -> None:
    assert licensebundle.safe_name("Demo/Unsafe") == "Demo_Unsafe"
    assert licensebundle.safe_name("...") == "unknown"
