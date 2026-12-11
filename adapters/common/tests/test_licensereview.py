import json
import subprocess
import tomllib
from datetime import date
from pathlib import Path

import pytest
from tools import licensereview

ADAPTERS_ROOT = Path(__file__).resolve().parents[2]
TODAY = date(2026, 12, 11)


def package(name: str, version: str = "1.0.0", **overrides: object) -> dict[str, object]:
    record: dict[str, object] = {
        "name": name,
        "version": version,
        "license_expression": "",
        "license": "UNKNOWN",
        "files": [],
    }
    record.update(overrides)
    return record


def write_report(directory: Path, image: str, packages: list[dict[str, object]]) -> Path:
    path = directory / f"{image}.licenses.json"
    path.write_text(json.dumps(packages, ensure_ascii=False), encoding="utf-8")
    return path


def exception(name: str = "demo", version: str = "1.0.0", **overrides: object) -> dict[str, object]:
    record: dict[str, object] = {
        "name": name,
        "version": version,
        "expired_at": "2027-03-31",
        "statement": "维护者知情接受，到期前复核。",
    }
    record.update(overrides)
    return record


def write_exceptions(directory: Path, entries: list[dict[str, object]]) -> Path:
    path = directory / "exceptions.json"
    path.write_text(json.dumps({"exceptions": entries}, ensure_ascii=False), encoding="utf-8")
    return path


def test_unregistered_package_requires_review(tmp_path: Path) -> None:
    path = write_report(
        tmp_path,
        "tapehub-tqsdk-adapter",
        [
            package("tqsdk-sm", "1.0.5"),
            package("documented", license_expression="MIT", license="", files=["LICENSE"]),
        ],
    )

    report = licensereview.summarize([path], {}, set(), TODAY)

    assert report == {
        "review_required": True,
        "packages": [
            {
                "image": "tapehub-tqsdk-adapter",
                "name": "tqsdk-sm",
                "version": "1.0.5",
                "reasons": ["缺少许可证元数据", "未收集到许可证或 notice 文件"],
                "status": "unregistered",
            }
        ],
        "accepted": [],
        "first_party": [],
        "unused_exceptions": [],
    }


def test_registered_exception_is_accepted_until_expiry(tmp_path: Path) -> None:
    path = write_report(tmp_path, "tapehub-tqsdk-adapter", [package("tqsdk-sm", "1.0.5")])
    exceptions = licensereview.load_exceptions(
        write_exceptions(tmp_path, [exception("tqsdk-sm", "1.0.5")])
    )
    entry: dict[str, object] = {
        "image": "tapehub-tqsdk-adapter",
        "name": "tqsdk-sm",
        "version": "1.0.5",
        "reasons": ["缺少许可证元数据", "未收集到许可证或 notice 文件"],
    }

    accepted = licensereview.summarize([path], exceptions, set(), TODAY)

    assert accepted == {
        "review_required": False,
        "packages": [],
        "accepted": [
            {**entry, "expired_at": "2027-03-31", "statement": "维护者知情接受，到期前复核。"}
        ],
        "first_party": [],
        "unused_exceptions": [],
    }

    expired = licensereview.summarize([path], exceptions, set(), date(2027, 3, 31))

    assert expired == {
        "review_required": True,
        "packages": [{**entry, "status": "expired"}],
        "accepted": [],
        "first_party": [],
        "unused_exceptions": [],
    }


def test_exception_applies_only_to_registered_version(tmp_path: Path) -> None:
    path = write_report(tmp_path, "tapehub-tqsdk-adapter", [package("tqsdk-sm", "1.0.6")])
    exceptions = licensereview.load_exceptions(
        write_exceptions(tmp_path, [exception("tqsdk-sm", "1.0.5")])
    )

    report = licensereview.summarize([path], exceptions, set(), TODAY)

    assert report["review_required"] is True
    assert report["packages"][0]["status"] == "unregistered"
    assert report["unused_exceptions"] == [{"name": "tqsdk-sm", "version": "1.0.5"}]


def test_first_party_packages_are_listed_separately(tmp_path: Path) -> None:
    path = write_report(
        tmp_path,
        "tapehub-akshare-adapter",
        [package("tapehub-adapter-common", "0.1.0"), package("webencodings", "0.6.1")],
    )

    report = licensereview.summarize([path], {}, {"tapehub-adapter-common"}, TODAY)

    assert report["first_party"] == [
        {"image": "tapehub-akshare-adapter", "name": "tapehub-adapter-common", "version": "0.1.0"}
    ]
    assert [item["name"] for item in report["packages"]] == ["webencodings"]


def test_workspace_members_are_first_party(tmp_path: Path) -> None:
    for member, name in (("common", "tapehub-adapter-common"), ("demo", "demo-adapter")):
        directory = tmp_path / member
        directory.mkdir()
        (directory / "pyproject.toml").write_text(f'[project]\nname = "{name}"\n', encoding="utf-8")
    (tmp_path / "pyproject.toml").write_text(
        '[tool.uv.workspace]\nmembers = ["common", "demo"]\n', encoding="utf-8"
    )

    assert licensereview.first_party_names(tmp_path / "pyproject.toml") == {
        "tapehub-adapter-common",
        "demo-adapter",
    }


@pytest.mark.parametrize(
    "entries",
    [
        [exception(extra="多余字段")],
        [{key: value for key, value in exception().items() if key != "statement"}],
        [exception(statement=" ")],
        [exception(expired_at="2027/03/31")],
        [exception(expired_at="20270331")],
        [exception(), exception()],
        [exception(name="zeta"), exception(name="alpha")],
    ],
)
def test_invalid_exception_entries_are_rejected(
    tmp_path: Path, entries: list[dict[str, object]]
) -> None:
    with pytest.raises(ValueError):
        licensereview.load_exceptions(write_exceptions(tmp_path, entries))


def test_exception_document_must_only_contain_exceptions(tmp_path: Path) -> None:
    path = tmp_path / "exceptions.json"
    path.write_text(
        json.dumps({"exceptions": [], "note": "多余字段"}, ensure_ascii=False), encoding="utf-8"
    )

    with pytest.raises(ValueError):
        licensereview.load_exceptions(path)


def test_shipped_exceptions_match_lock_file() -> None:
    exceptions = licensereview.load_exceptions(licensereview.EXCEPTIONS_FILE)
    with (ADAPTERS_ROOT / "uv.lock").open("rb") as source:
        locked = {item["name"]: item["version"] for item in tomllib.load(source)["package"]}

    assert list(exceptions) == sorted(exceptions)
    for (name, version), item in exceptions.items():
        assert locked[name] == version
        assert "到期前" in item.statement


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
