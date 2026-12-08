"""从各 adapter 的环境变量声明生成 Provider 文档中的配置表区块。

在 adapters/ 下执行：不带参数时更新区块，--check 只比对并在区块陈旧时以非零状态退出。
"""

from __future__ import annotations

import argparse
import re
import sys
from collections.abc import Sequence
from pathlib import Path

from tapehub_adapter_akshare.environment import SETTINGS as AKSHARE_SETTINGS
from tapehub_adapter_baostock.environment import SETTINGS as BAOSTOCK_SETTINGS
from tapehub_adapter_common.config import Setting
from tapehub_adapter_tqsdk.environment import SETTINGS as TQSDK_SETTINGS

DOCS = Path(__file__).resolve().parents[1] / "docs" / "providers"
DOCUMENTS = {
    "akshare": AKSHARE_SETTINGS,
    "baostock": BAOSTOCK_SETTINGS,
    "tqsdk": TQSDK_SETTINGS,
}
# 每份文档只有一个受管区块；标记里的区块名用来确认它正是本次生成的那一个。
MARKER = re.compile(r"<!-- (?:BEGIN|END) GENERATED: (\S+) -->")


def render_default(value: str | int | float) -> str:
    if isinstance(value, str):
        return f"`{value}`" if value else "空"
    return f"`{str(value).removesuffix('.0')}`"


def environment_table(settings: Sequence[Setting]) -> str:
    lines = ["| 变量 | 默认 | 说明 |", "| --- | --- | --- |"]
    for setting in settings:
        default = render_default(setting.default)
        lines.append(f"| `{setting.name}` | {default} | {setting.description} |")
    return "\n".join(lines)


def replace_block(document: str, block: str, content: str) -> str:
    retired = sorted(set(MARKER.findall(document)) - {block})
    if retired:
        raise SystemExit(f"生成区块 {'、'.join(retired)} 没有生成器")
    begin, end = f"<!-- BEGIN GENERATED: {block} -->", f"<!-- END GENERATED: {block} -->"
    if document.count(begin) != 1 or document.count(end) != 1:
        raise SystemExit(f"生成区块 {block} 必须各有一个起止标记")
    start = document.index(begin) + len(begin)
    finish = document.index(end)
    if start > finish:
        raise SystemExit(f"生成区块 {block} 的起止标记顺序错误")
    inner = document[start:finish]
    if "<!-- BEGIN GENERATED:" in inner or "<!-- END GENERATED:" in inner:
        raise SystemExit(f"生成区块 {block} 不得嵌套")
    return f"{document[:start]}\n{content}\n{document[finish:]}"


def generate(*, check: bool) -> list[Path]:
    """更新三份文档的配置表区块；check 时只返回区块陈旧的文档。"""
    stale = []
    for name, settings in DOCUMENTS.items():
        path = DOCS / f"{name}.md"
        current = path.read_text(encoding="utf-8").replace("\r\n", "\n")
        expected = replace_block(current, f"{name}-environment", environment_table(settings))
        if expected == current:
            continue
        if check:
            stale.append(path)
        else:
            path.write_text(expected, encoding="utf-8", newline="\n")
    return stale


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="从环境变量声明生成 adapter 文档的配置表区块")
    parser.add_argument("--check", action="store_true", help="只比对，不写文件")
    args = parser.parse_args(argv)
    stale = generate(check=args.check)
    if stale:
        names = "、".join(path.name for path in stale)
        print(f"生成区块陈旧：{names}；请执行 just adapters-gen 更新", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
