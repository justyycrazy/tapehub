"""从实际发布镜像提取许可证报告，并生成需要人工审核的缺失项摘要。"""

import json
import os
import subprocess
from pathlib import Path

IMAGES = (
    "tapehub-akshare-adapter",
    "tapehub-baostock-adapter",
    "tapehub-tqsdk-adapter",
)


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


def summarize(paths: list[Path]) -> dict[str, object]:
    review: list[dict[str, object]] = []
    for path in paths:
        packages = json.loads(path.read_text(encoding="utf-8"))
        for package in packages:
            reasons: list[str] = []
            license_expression = str(package.get("license_expression") or "").strip()
            license_text = str(package.get("license") or "").strip()
            if not license_expression and (not license_text or license_text.upper() == "UNKNOWN"):
                reasons.append("缺少许可证元数据")
            if not package.get("files"):
                reasons.append("未收集到许可证或 notice 文件")
            if reasons:
                review.append(
                    {
                        "image": path.name.removesuffix(".licenses.json"),
                        "name": package["name"],
                        "version": package["version"],
                        "reasons": reasons,
                    }
                )
    return {"review_required": bool(review), "packages": review}


def main() -> None:
    output = Path("release-assets")
    output.mkdir(parents=True, exist_ok=True)
    registry = os.environ["TAPEHUB_IMAGE_REGISTRY"]
    image_tag = os.environ["TAPEHUB_IMAGE_TAG"]
    paths = [output / f"{name}.licenses.json" for name in IMAGES]
    for name, path in zip(IMAGES, paths, strict=True):
        copy_report(f"{registry}/{name}:{image_tag}", path)
    report = summarize(paths)
    (output / "license-review.json").write_text(
        json.dumps(report, ensure_ascii=False, indent=2) + "\n",
        encoding="utf-8",
    )


if __name__ == "__main__":
    main()
