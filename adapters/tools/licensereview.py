"""从实际发布镜像提取许可证报告，按登记的例外生成缺失项摘要；存在待审项时以非零状态结束。"""

import json
import os
import subprocess
import sys
import tomllib
from dataclasses import dataclass
from datetime import date, datetime, timezone
from pathlib import Path

IMAGES = (
    "tapehub-akshare-adapter",
    "tapehub-baostock-adapter",
    "tapehub-tqsdk-adapter",
)
ADAPTERS_ROOT = Path(__file__).resolve().parents[1]
EXCEPTIONS_FILE = ADAPTERS_ROOT / "licenses" / "exceptions.json"
WORKSPACE_FILE = ADAPTERS_ROOT / "pyproject.toml"
MISSING_METADATA = "缺少许可证元数据"
MISSING_FILES = "未收集到许可证或 notice 文件"
REASONS = (MISSING_METADATA, MISSING_FILES)
EXCEPTION_FIELDS = ("name", "version", "reasons", "expired_at", "statement")


@dataclass(frozen=True)
class LicenseException:
    name: str
    version: str
    reasons: frozenset[str]
    statement: str
    expired_at: date


def copy_report(image: str, destination: Path) -> None:
    container = subprocess.run(
        ["docker", "create", image],
        check=True,
        capture_output=True,
        text=True,
    ).stdout.strip()
    if not container:
        raise RuntimeError(f"无法为 {image} 创建临时容器")
    try:
        subprocess.run(
            ["docker", "cp", f"{container}:/licenses/python/report.json", str(destination)],
            check=True,
        )
    finally:
        subprocess.run(["docker", "rm", container], check=True)


def parse_expiry(value: str, name: str) -> date:
    """到期日只接受 YYYY-MM-DD；标准库还接受紧凑写法等 ISO 格式，回写后不一致的一并拒绝。"""
    message = f"许可证例外 {name} 的到期日必须为 YYYY-MM-DD：{value!r}"
    try:
        expiry = date.fromisoformat(value)
    except ValueError as error:
        raise ValueError(message) from error
    if expiry.isoformat() != value:
        raise ValueError(message)
    return expiry


def parse_reasons(value: object, item: dict[str, object]) -> frozenset[str]:
    """例外只豁免登记范围内的缺失类型，范围之外的新问题仍然待审。"""
    if (
        not isinstance(value, list)
        or not value
        or any(not isinstance(reason, str) or reason not in REASONS for reason in value)
        or len(set(value)) != len(value)
    ):
        raise ValueError(f"许可证例外的 reasons 必须是 {REASONS} 的非空子集：{item!r}")
    return frozenset(value)


def load_exceptions(path: Path) -> dict[tuple[str, str], LicenseException]:
    """读取限期接受的例外；每条必须限定包版本和缺失类型、写明理由并设置到期日，按包名和版本排序。"""
    document = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(document, dict) or list(document) != ["exceptions"]:
        raise ValueError("许可证例外必须只包含 exceptions 列表")
    exceptions: dict[tuple[str, str], LicenseException] = {}
    for item in document["exceptions"]:
        if not isinstance(item, dict) or set(item) != set(EXCEPTION_FIELDS):
            raise ValueError(f"许可证例外必须且只能包含 {'、'.join(EXCEPTION_FIELDS)}：{item!r}")
        for field in ("name", "version", "expired_at", "statement"):
            value = item[field]
            if not isinstance(value, str) or not value.strip():
                raise ValueError(f"许可证例外的 {field} 不能为空：{item!r}")
        reasons = parse_reasons(item["reasons"], item)
        expiry = parse_expiry(item["expired_at"], item["name"])
        key = (item["name"], item["version"])
        if key in exceptions:
            raise ValueError(f"许可证例外重复声明：{key[0]} {key[1]}")
        exceptions[key] = LicenseException(key[0], key[1], reasons, item["statement"], expiry)
    if list(exceptions) != sorted(exceptions):
        raise ValueError("许可证例外必须按包名和版本排序")
    return exceptions


def first_party_names(path: Path) -> set[str]:
    """工作区成员即自有包，其许可证随镜像内的项目许可证分发。"""
    with path.open("rb") as source:
        workspace = tomllib.load(source)
    names = set()
    for member in workspace["tool"]["uv"]["workspace"]["members"]:
        with (path.parent / member / "pyproject.toml").open("rb") as source:
            names.add(tomllib.load(source)["project"]["name"])
    return names


def missing_reasons(package: dict[str, object]) -> list[str]:
    reasons: list[str] = []
    license_expression = str(package.get("license_expression") or "").strip()
    license_text = str(package.get("license") or "").strip()
    if not license_expression and (not license_text or license_text.upper() == "UNKNOWN"):
        reasons.append(MISSING_METADATA)
    if not package.get("files"):
        reasons.append(MISSING_FILES)
    return reasons


def summarize(
    paths: list[Path],
    exceptions: dict[tuple[str, str], LicenseException],
    first_party: set[str],
    today: date,
) -> dict[str, object]:
    """缺失项分为待审与已登记接受两类；登记在到期日当天起失效，且只豁免登记范围内的缺失类型。"""
    review: list[dict[str, object]] = []
    accepted: list[dict[str, object]] = []
    own: list[dict[str, object]] = []
    matched: set[tuple[str, str]] = set()
    for path in paths:
        image = path.name.removesuffix(".licenses.json")
        for package in json.loads(path.read_text(encoding="utf-8")):
            name = package["name"]
            version = package["version"]
            entry: dict[str, object] = {"image": image, "name": name, "version": version}
            if name in first_party:
                own.append(entry)
                continue
            reasons = missing_reasons(package)
            if not reasons:
                continue
            exception = exceptions.get((name, version))
            finding = {**entry, "reasons": reasons}
            if exception is None:
                review.append({**finding, "status": "unregistered"})
                continue
            matched.add((name, version))
            uncovered = [reason for reason in reasons if reason not in exception.reasons]
            if exception.expired_at <= today:
                review.append({**finding, "status": "expired"})
            elif uncovered:
                review.append({**finding, "status": "out_of_scope"})
            else:
                accepted.append(
                    {
                        **finding,
                        "expired_at": exception.expired_at.isoformat(),
                        "statement": exception.statement,
                    }
                )
    unused = [
        {"name": name, "version": version} for name, version in sorted(exceptions.keys() - matched)
    ]
    return {
        "review_required": bool(review),
        "packages": review,
        "accepted": accepted,
        "first_party": own,
        "unused_exceptions": unused,
    }


def utc_today() -> date:
    return datetime.now(timezone.utc).date()


def main() -> None:
    output = Path("release-assets")
    output.mkdir(parents=True, exist_ok=True)
    registry = os.environ["TAPEHUB_IMAGE_REGISTRY"]
    image_tag = os.environ["TAPEHUB_IMAGE_TAG"]
    paths = [output / f"{name}.licenses.json" for name in IMAGES]
    for name, path in zip(IMAGES, paths, strict=True):
        copy_report(f"{registry}/{name}:{image_tag}", path)
    report = summarize(
        paths,
        load_exceptions(EXCEPTIONS_FILE),
        first_party_names(WORKSPACE_FILE),
        utc_today(),
    )
    (output / "license-review.json").write_text(
        json.dumps(report, ensure_ascii=False, indent=2) + "\n",
        encoding="utf-8",
    )
    if report["review_required"]:
        for item in report["packages"]:
            print(
                f"待审 {item['image']} {item['name']} {item['version']}（{item['status']}）："
                f"{'、'.join(item['reasons'])}",
                file=sys.stderr,
            )
        raise SystemExit("许可证摘要存在待审项，不得发布；补齐许可证文本或登记限期接受的例外")


if __name__ == "__main__":
    main()
