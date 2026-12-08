"""从独立 YAML 示例生成 Probes 文档中的受管区块。

在 probes/ 下执行：不带参数时更新区块，--check 只比对并在区块陈旧时以非零状态退出。
"""

from __future__ import annotations

import argparse
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
BLOCK = "probe-file-example"


def replace_block(document: str, block: str, content: str) -> str:
    begin = f"<!-- BEGIN GENERATED: {block} -->"
    end = f"<!-- END GENERATED: {block} -->"
    if document.count(begin) != 1 or document.count(end) != 1:
        raise ValueError(f"生成区块 {block} 必须各有一个起止标记")
    start = document.index(begin) + len(begin)
    finish = document.index(end)
    if start > finish:
        raise ValueError(f"生成区块 {block} 的起止标记顺序错误")
    inner = document[start:finish]
    if "<!-- BEGIN GENERATED:" in inner or "<!-- END GENERATED:" in inner:
        raise ValueError(f"生成区块 {block} 不得嵌套")
    return f"{document[:start]}\n{content.strip('\n')}\n{document[finish:]}"


def generate(*, root: Path = ROOT, check: bool) -> list[Path]:
    """更新完整示例区块；check 时只返回文档陈旧的路径。"""
    example = (root / "examples" / "demo.yaml").read_text(encoding="utf-8").replace("\r\n", "\n")
    path = root / "docs" / "probes.md"
    current = path.read_text(encoding="utf-8").replace("\r\n", "\n")
    content = f"```yaml\n{example.strip('\n')}\n```"
    expected = replace_block(current, BLOCK, content)
    if expected == current:
        return []
    if check:
        return [path]
    path.write_text(expected, encoding="utf-8", newline="\n")
    return []


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="生成 Probes 完整示例文档区块")
    parser.add_argument("--check", action="store_true", help="只检查，不写文件")
    args = parser.parse_args(argv)
    try:
        stale = generate(check=args.check)
    except (OSError, ValueError) as error:
        print(str(error), file=sys.stderr)
        return 1
    if stale:
        print("完整示例文档区块陈旧；请执行 uv run python tools/docgen.py 更新", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
