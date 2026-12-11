"""从实际发布镜像提取许可证报告，并按登记的例外生成缺失项摘要。"""

import json
import os
import subprocess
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
EXCEPTION_FIELDS = ("name", "version", "expired_at", "statement")


@dataclass(frozen=True)
class LicenseException:
    name: str
    version: str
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


def load_exceptions(path: Path) -> dict[tuple[str, str], LicenseException]:
    """读取限期接受的例外；每条必须限定包版本、写明理由并设置到期日，条目按包名和版本排序。"""
    document = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(document, dict) or list(document) != ["exceptions"]:
        raise ValueError("许可证例外必须只包含 exceptions 列表")
    exceptions: dict[tuple[str, str], LicenseException] = {}
    for item in document["exceptions"]:
        if not isinstance(item, dict) or set(item) != set(EXCEPTION_FIELDS):
            raise ValueError(f"许可证例外必须且只能包含 {'、'.join(EXCEPTION_FIELDS)}：{item!r}")
        for field, value in item.items():
            if not isinstance(value, str) or not value.strip():
                raise ValueError(f"许可证例外的 {field} 不能为空：{item!r}")
        expiry = parse_expiry(item["expired_at"], item["name"])
        key = (item["name"], item["version"])
        if key in exceptions:
            raise ValueError(f"许可证例外重复声明：{key[0]} {key[1]}")
        exceptions[key] = LicenseException(key[0], key[1], item["statement"], expiry)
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
        reasons.append("缺少许可证元数据")
    if not package.get("files"):
        reasons.append("未收集到许可证或 notice 文件")
    return reasons


def summarize(
    paths: list[Path],
    exceptions: dict[tuple[str, str], LicenseException],
    first_party: set[str],
    today: date,
) -> dict[str, object]:
    """缺失项分为待审与已登记接受两类；登记在到期日当天起失效，等同未登记。"""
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
            if exception is None:
                review.append({**entry, "reasons": reasons, "status": "unregistered"})
                continue
            matched.add((name, version))
            if exception.expired_at > today:
                accepted.append(
                    {
                        **entry,
                        "reasons": reasons,
                        "expired_at": exception.expired_at.isoformat(),
                        "statement": exception.statement,
                    }
                )
            else:
                review.append({**entry, "reasons": reasons, "status": "expired"})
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
        datetime.now(timezone.utc).date(),
    )
    (output / "license-review.json").write_text(
        json.dumps(report, ensure_ascii=False, indent=2) + "\n",
        encoding="utf-8",
    )


if __name__ == "__main__":
    main()
