"""从各 adapter 的环境变量声明与 adapter_v1 词表生成文档中的受管区块。

在 adapters/ 下执行：不带参数时更新区块，--check 只比对并在区块陈旧时以非零状态退出。
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from collections.abc import Sequence
from pathlib import Path
from typing import Any

from tapehub_adapter_akshare.environment import SETTINGS as AKSHARE_SETTINGS
from tapehub_adapter_baostock.environment import SETTINGS as BAOSTOCK_SETTINGS
from tapehub_adapter_common.config import Setting
from tapehub_adapter_tqsdk.environment import SETTINGS as TQSDK_SETTINGS

ADAPTERS = Path(__file__).resolve().parents[1]
DOCS = ADAPTERS / "docs"
PROTOCOL = DOCS / "protocol.md"
VOCABULARY = ADAPTERS.parent / "gateway" / "contracts" / "adapter_v1" / "vocabulary.json"
DOCUMENTS = {
    "akshare": AKSHARE_SETTINGS,
    "baostock": BAOSTOCK_SETTINGS,
    "tqsdk": TQSDK_SETTINGS,
}
# 文档里的全部起止标记；区块名用来确认每个锚点都有生成器。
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


def cell(text: str) -> str:
    return text.replace("|", "\\|").replace("\n", " ")


def protocol_tables(vocabulary: dict[str, Any]) -> dict[str, str]:
    """协议文档的受管区块：受控错误码对照与 SSE 帧表，取值与说明全部来自 adapter_v1 词表。"""
    errors = ["| 错误码 | HTTP | 含义 |", "| --- | --- | --- |"]
    for item in vocabulary["errors"]:
        errors.append(f"| `{item['code']}` | {item['status']} | {cell(item['description'])} |")
    frames = ["| event | data | 语义 |", "| --- | --- | --- |"]
    for event in vocabulary["stream_events"]:
        data = ", ".join(event["data_fields"])
        if event.get("statuses"):
            # 带状态的帧按取值展开，每个取值一行语义。
            for status in event["statuses"]:
                value = f'{{{data}:"{status["status"]}"}}'
                frames.append(f"| {event['event']} | `{value}` | {cell(status['description'])} |")
        else:
            frames.append(f"| {event['event']} | `{{{data}}}` | {cell(event['description'])} |")
    return {"protocol-errors": "\n".join(errors), "protocol-frames": "\n".join(frames)}


def load_vocabulary() -> dict[str, Any]:
    try:
        return json.loads(VOCABULARY.read_text(encoding="utf-8"))
    except OSError as error:
        raise SystemExit(
            f"缺少 adapter_v1 词表 {VOCABULARY.name}：请先运行 just gateway-gen-contract"
        ) from error


def blocks() -> dict[Path, dict[str, str]]:
    """各文档及其受管区块：三家 Provider 文档的配置表，协议文档的错误码对照与帧表。"""
    documents = {}
    for name, settings in DOCUMENTS.items():
        documents[DOCS / "providers" / f"{name}.md"] = {
            f"{name}-environment": environment_table(settings)
        }
    documents[PROTOCOL] = protocol_tables(load_vocabulary())
    return documents


def replace_block(document: str, block: str, content: str) -> str:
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


def replace_blocks(document: str, expected: dict[str, str]) -> str:
    retired = sorted(set(MARKER.findall(document)) - set(expected))
    if retired:
        raise SystemExit(f"生成区块 {'、'.join(retired)} 没有生成器")
    for block in sorted(expected):
        document = replace_block(document, block, expected[block])
    return document


def generate(*, check: bool) -> list[Path]:
    """更新全部受管区块；check 时只返回区块陈旧的文档。"""
    stale = []
    for path, expected_blocks in blocks().items():
        current = path.read_text(encoding="utf-8").replace("\r\n", "\n")
        expected = replace_blocks(current, expected_blocks)
        if expected == current:
            continue
        if check:
            stale.append(path)
        else:
            path.write_text(expected, encoding="utf-8", newline="\n")
    return stale


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="从环境变量声明与 adapter_v1 词表生成 adapter 文档的受管区块"
    )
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
