import json
import subprocess
import tomllib
from datetime import date
from pathlib import Path

import pytest
from tools import licensereview

ADAPTERS_ROOT = Path(__file__).resolve().parents[2]
TODAY = date(2026, 12, 11)
BOTH_REASONS = [licensereview.MISSING_METADATA, licensereview.MISSING_FILES]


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
        "reasons": list(BOTH_REASONS),
        "expired_at": "2027-03-31",
        "statement": "维护者知情接受，到期前复核。",
    }
    record.update(overrides)
    return record


def write_exceptions(directory: Path, entries: list[dict[str, object]]) -> Path:
    directory.mkdir(parents=True, exist_ok=True)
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
                "reasons": list(BOTH_REASONS),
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
        "reasons": list(BOTH_REASONS),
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


def test_exception_covers_only_registered_reasons(tmp_path: Path) -> None:
    exceptions = licensereview.load_exceptions(
        write_exceptions(tmp_path, [exception("tqsdk", "3.10.4", reasons=BOTH_REASONS[:1])])
    )

    def summarize(packages: list[dict[str, object]]) -> dict[str, object]:
        path = write_report(tmp_path, "tapehub-tqsdk-adapter", packages)
        return licensereview.summarize([path], exceptions, set(), TODAY)

    distributed = summarize([package("tqsdk", "3.10.4", files=["dist-info/LICENSE"])])
    undistributed = summarize([package("tqsdk", "3.10.4")])

    assert distributed["review_required"] is False
    assert [item["name"] for item in distributed["accepted"]] == ["tqsdk"]
    assert undistributed == {
        "review_required": True,
        "packages": [
            {
                "image": "tapehub-tqsdk-adapter",
                "name": "tqsdk",
                "version": "3.10.4",
                "reasons": list(BOTH_REASONS),
                "status": "out_of_scope",
            }
        ],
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
        [{key: value for key, value in exception().items() if key != "reasons"}],
        [exception(statement=" ")],
        [exception(expired_at="2027/03/31")],
        [exception(expired_at="20270331")],
        [exception(reasons=[])],
        [exception(reasons=licensereview.MISSING_METADATA)],
        [exception(reasons=["不存在的原因"])],
        [exception(reasons=[licensereview.MISSING_METADATA, licensereview.MISSING_METADATA])],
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


def run_main(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    entries: list[dict[str, object]],
    packages: list[dict[str, object]],
    today: date,
) -> Path:
    """在临时目录内运行 main()：镜像报告由桩直接落盘，登记、工作区与日期都指向固定输入。"""
    working = tmp_path / "working"
    working.mkdir()
    monkeypatch.chdir(working)
    monkeypatch.setenv("TAPEHUB_IMAGE_REGISTRY", "registry.example")
    monkeypatch.setenv("TAPEHUB_IMAGE_TAG", "1.0.0")
    monkeypatch.setattr(
        licensereview,
        "copy_report",
        lambda image, destination: destination.write_text(
            json.dumps(packages, ensure_ascii=False), encoding="utf-8"
        ),
    )
    monkeypatch.setattr(
        licensereview, "EXCEPTIONS_FILE", write_exceptions(tmp_path / "config", entries)
    )
    workspace = tmp_path / "adapters" / "pyproject.toml"
    workspace.parent.mkdir()
    workspace.write_text("[tool.uv.workspace]\nmembers = []\n", encoding="utf-8")
    monkeypatch.setattr(licensereview, "WORKSPACE_FILE", workspace)
    monkeypatch.setattr(licensereview, "utc_today", lambda: today)
    return working / "release-assets" / "license-review.json"


def test_main_writes_summary_and_passes_when_nothing_requires_review(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    summary = run_main(
        tmp_path,
        monkeypatch,
        [exception("tqsdk-sm", "1.0.5")],
        [
            package("tqsdk-sm", "1.0.5"),
            package("documented", license_expression="MIT", files=["LICENSE"]),
        ],
        TODAY,
    )

    licensereview.main()

    report = json.loads(summary.read_text(encoding="utf-8"))
    assert report["review_required"] is False
    assert [(item["image"], item["name"]) for item in report["accepted"]] == [
        (image, "tqsdk-sm") for image in licensereview.IMAGES
    ]


def test_main_fails_when_exception_expired_since_approval(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    summary = run_main(
        tmp_path,
        monkeypatch,
        [exception("tqsdk-sm", "1.0.5")],
        [package("tqsdk-sm", "1.0.5")],
        date(2027, 3, 31),
    )

    with pytest.raises(SystemExit) as stopped:
        licensereview.main()

    assert stopped.value.code == (
        "许可证摘要存在待审项，不得发布；补齐许可证文本或登记限期接受的例外"
    )
    report = json.loads(summary.read_text(encoding="utf-8"))
    assert report["review_required"] is True
    assert [item["status"] for item in report["packages"]] == ["expired"] * len(
        licensereview.IMAGES
    )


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
