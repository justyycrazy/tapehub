"""从独立 YAML 示例、pydantic 模型与实现常量生成 Probes 文档中的受管区块。

在 probes/ 下执行：不带参数时更新区块，--check 只比对并在区块陈旧时以非零状态退出。
"""

from __future__ import annotations

import argparse
import os
import re
import sys
import tempfile
import typing
from collections import Counter
from collections.abc import Iterable, Iterator
from datetime import date
from pathlib import Path
from types import NoneType
from typing import Any, get_args, get_origin

from pydantic import BaseModel
from pydantic.fields import FieldInfo

from tapehub_probes import executor, raw, report, schema

ROOT = Path(__file__).resolve().parents[1]
DOCUMENT = ROOT / "docs" / "probes.md"
DOCUMENT_NAME = "docs/probes.md"
EXAMPLE_BLOCK = "probe-file-example"
ALIAS_BLOCK = "probe-file-type-aliases"
RUNTIME_LIMITS_BLOCK = "probe-runtime-limits"
# 文档里的全部起止标记；区块名用来确认每个锚点都还有生成器。
MARKER = re.compile(r"<!-- (?:BEGIN|END) GENERATED: ([^>]+) -->")

# 探针文件格式里由模型渲染的字段表；其余小模型的规则是跨字段语义，保持散文。
FIELD_TABLES: tuple[tuple[str, type[BaseModel]], ...] = (
    ("probe-file-top-level", schema.ProbeFile),
    ("probe-file-pacing", schema.PacingSpec),
    ("probe-file-targets", schema.TargetSpec),
    ("probe-file-chain", schema.ChainSpec),
    ("probe-file-stream", schema.StreamSpec),
    ("probe-file-adjust-diff", schema.AdjustDiffSpec),
    ("probe-file-history-depth", schema.HistoryDepthSpec),
    ("probe-file-limit-truncation", schema.LimitTruncationSpec),
    ("probe-file-variant-consistency", schema.VariantConsistencySpec),
    ("probe-file-latency", schema.LatencySpec),
    ("probe-file-raw", schema.RawCaseSpec),
    ("probe-file-connection", schema.ConnectionCaseSpec),
    ("probe-file-connection-budget", schema.ConnectionBudget),
)

_SCALARS = {str: "string", int: "int", float: "float", bool: "bool", date: "date"}


def _alias_index() -> tuple[dict[int, str], dict[int, str], dict[int, str]]:
    """类型别名在 schema 模块顶层声明，按对象身份反查名称。

    pydantic 会把顶层的 ``Annotated`` 别名拆成基础类型加校验器，校验器对象也要入索引。
    返回（别名名、校验器所属别名名、Literal 别名名）三张表。
    """
    names: dict[int, str] = {}
    validators: dict[int, str] = {}
    literals: dict[int, str] = {}
    for name, value in vars(schema).items():
        args = get_args(value)
        if name.startswith("_") or not args:
            continue
        names[id(value)] = name
        if get_origin(value) is typing.Literal:
            literals[id(value)] = name
        for item in args[1:]:
            validators[id(item)] = name
    return names, validators, literals


_ALIAS_NAMES, _ALIAS_VALIDATORS, _LITERAL_ALIASES = _alias_index()

# (是否含等号, 边界值)
_Bound = tuple[bool, Any]


def _walk(annotation: Any) -> Iterator[Any]:
    """按前序遍历注解及其嵌套参数。"""
    yield annotation
    for arg in get_args(annotation):
        yield from _walk(arg)


def _type_name(annotation: Any, metadata: Iterable[Any] = ()) -> str:
    if id(annotation) in _ALIAS_NAMES:
        return _ALIAS_NAMES[id(annotation)]
    origin = get_origin(annotation)
    if origin is None:
        for item in metadata:
            if id(item) in _ALIAS_VALIDATORS:
                return _ALIAS_VALIDATORS[id(item)]
        return _SCALARS.get(annotation, getattr(annotation, "__name__", str(annotation)))
    args = get_args(annotation)
    if origin is typing.Literal:
        return " / ".join(f"`{value}`" for value in args)
    if len(args) == 2 and NoneType in args:
        other = args[1] if args[0] is NoneType else args[0]
        return f"{_type_name(other)}（可为空）"
    if origin is tuple:
        return "[" + ", ".join(_type_name(arg) for arg in args) + "]"
    if origin in (list, dict):
        keyword = "list" if origin is list else "map"
        return f"{keyword}[{', '.join(_type_name(arg) for arg in args)}]"
    return str(annotation)


def _interval(lower: _Bound | None, upper: _Bound | None, unit: str) -> str:
    """渲染为 `(0, 3600]`、`1..100000`、`≥ 0`，单位跟在整个表达式之后。"""
    suffix = f" {unit}" if unit else ""
    if lower is None:
        return f"{'≤' if upper[0] else '<'} {upper[1]}{suffix}"
    if upper is None:
        return f"{'≥' if lower[0] else '>'} {lower[1]}{suffix}"
    if lower[0] and upper[0]:
        return f"{lower[1]}..{upper[1]}{suffix}"
    opening, closing = "[" if lower[0] else "(", "]" if upper[0] else ")"
    return f"{opening}{lower[1]}, {upper[1]}{closing}{suffix}"


def _constraints(field: FieldInfo) -> str:
    """把 Field 约束渲染为一格：取值范围、长度、正则与有限性。"""
    lower: _Bound | None = None
    upper: _Bound | None = None
    length_lower: _Bound | None = None
    length_upper: _Bound | None = None
    extras: list[str] = []
    for item in field.metadata:
        for kind in ("gt", "ge"):
            if getattr(item, kind, None) is not None:
                lower = (kind == "ge", getattr(item, kind))
        for kind in ("lt", "le"):
            if getattr(item, kind, None) is not None:
                upper = (kind == "le", getattr(item, kind))
        if getattr(item, "min_length", None) is not None:
            length_lower = (True, item.min_length)
        if getattr(item, "max_length", None) is not None:
            length_upper = (True, item.max_length)
        if getattr(item, "pattern", None):
            extras.append(f"正则 `{item.pattern}`")
        if getattr(item, "allow_inf_nan", True) is False:
            extras.append("有限数")
    unit = "字符" if field.annotation is str else "项"
    parts: list[str] = []
    if lower is not None or upper is not None:
        parts.append(_interval(lower, upper, ""))
    if length_lower is not None or length_upper is not None:
        parts.append(_interval(length_lower, length_upper, unit))
    return "；".join([*parts, *extras])


def _render_value(value: Any) -> str:
    """默认值按 YAML 风格渲染：字符串不加引号，布尔小写，容器用方括号与花括号。"""
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, (list, tuple)):
        return "[" + ", ".join(_render_value(item) for item in value) + "]"
    if isinstance(value, dict):
        return "{" + ", ".join(f"{key}: {_render_value(item)}" for key, item in value.items()) + "}"
    if isinstance(value, str):
        return value or '""'
    if isinstance(value, float):
        return repr(value)
    return str(value)


def _cell(text: str) -> str:
    return text.replace("|", "\\|").replace("\n", " ")


def field_table(model: type[BaseModel]) -> str:
    """把模型的字段、类型、默认值、约束与说明渲染为一张 Markdown 表。"""
    lines = ["| 字段 | 类型 | 默认 | 约束 | 说明 |", "| --- | --- | --- | --- | --- |"]
    for name, field in model.model_fields.items():
        if not field.description:
            raise ValueError(f"{model.__name__}.{name} 缺少 description：字段表的说明只写在模型里")
        value = field.get_default(call_default_factory=True)
        if field.is_required():
            default = "必需"
        elif value is None:
            default = "无"
        elif isinstance(value, BaseModel):
            default = "内置默认值"
        else:
            default = f"`{_render_value(value)}`"
        lines.append(
            f"| `{field.alias or name}` | {_cell(_type_name(field.annotation, field.metadata))} "
            f"| {default} | {_cell(_constraints(field))} | {_cell(field.description)} |"
        )
    return "\n".join(lines)


def literal_alias_table(tables: Iterable[tuple[str, type[BaseModel]]] = FIELD_TABLES) -> str:
    """字段表引用到的 Literal 别名及其取值，免得取值清单在说明里手抄。"""
    used: dict[str, Any] = {}
    for _, model in tables:
        for field in model.model_fields.values():
            for annotation in _walk(field.annotation):
                name = _LITERAL_ALIASES.get(id(annotation))
                if name is not None:
                    used[name] = annotation
    lines = ["| 别名 | 取值 |", "| --- | --- |"]
    for name in sorted(used):
        values = " / ".join(f"`{value}`" for value in get_args(used[name]))
        lines.append(f"| `{name}` | {values} |")
    return "\n".join(lines)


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


def replace_blocks(document: str, blocks: dict[str, str]) -> str:
    retired = sorted(set(MARKER.findall(document)) - set(blocks))
    if retired:
        raise ValueError(f"生成区块 {'、'.join(retired)} 没有生成器")
    for block in sorted(blocks):
        document = replace_block(document, block, blocks[block])
    return document


def block_content(document: str, block: str) -> str:
    """取文档中区块的现有内容，不含起止标记；标记缺失时返回空串。"""
    begin, end = f"<!-- BEGIN GENERATED: {block} -->", f"<!-- END GENERATED: {block} -->"
    start, finish = document.find(begin), document.find(end)
    if start < 0 or finish < start:
        return ""
    return document[start + len(begin) : finish]


def block_lines(block: str) -> list[str]:
    return block.strip("\n").split("\n")


def changed_lines(lines: list[str], other: list[str]) -> list[str]:
    """返回 lines 中未被 other 抵消的行并保持原顺序；两侧各调用一次即得到消失与新增的行。"""
    remaining = Counter(other)
    changed = []
    for line in lines:
        if remaining[line] > 0:
            remaining[line] -= 1
            continue
        changed.append(line)
    return changed


def stale_blocks(name: str, document: str, expected: dict[str, str]) -> str:
    """描述一份陈旧文档：逐块比较现有内容与期望内容，先列消失的行，再列新增的行。"""
    report = f"生成区块陈旧：{name}\n"
    for block in sorted(expected):
        current, wanted = block_lines(block_content(document, block)), block_lines(expected[block])
        removed, added = changed_lines(current, wanted), changed_lines(wanted, current)
        if not removed and not added:
            continue
        report += f"  {block}:\n"
        report += "".join(f"  - {line}\n" for line in removed)
        report += "".join(f"  + {line}\n" for line in added)
    return report


def write_atomic(path: Path, content: str) -> None:
    """先写同目录的临时文件再替换，写入中断不会留下半份文档。"""
    descriptor, name = tempfile.mkstemp(dir=path.parent, prefix=".docgen-")
    try:
        with os.fdopen(descriptor, "w", encoding="utf-8", newline="\n") as stream:
            stream.write(content)
        os.replace(name, path)
    except BaseException:
        Path(name).unlink(missing_ok=True)
        raise


def runtime_limits_table() -> str:
    rows = [
        ("每 case 的 bar 样本", report.SAMPLE_BAR_LIMIT, "根"),
        ("raw 样本的列表项或映射键", raw.RAW_SAMPLE_LIMIT, "项"),
        ("raw 结果的裁剪深度", raw._DEPTH_LIMIT, "层"),
        ("raw 结果的单个字符串", raw._STRING_LIMIT, "字符"),
        ("公共 SSE 单行与完整帧", executor.MAX_SSE_FRAME_BYTES // (1 << 20), "MiB"),
    ]
    lines = ["| 项目 | 上限 |", "| --- | --- |"]
    lines.extend(f"| {label} | `{value}` {unit} |" for label, value, unit in rows)
    return "\n".join(lines)


def block_ids() -> list[str]:
    return sorted(
        [EXAMPLE_BLOCK, ALIAS_BLOCK, RUNTIME_LIMITS_BLOCK, *(name for name, _ in FIELD_TABLES)]
    )


def blocks(root: Path) -> dict[str, str]:
    """全部受管区块的内容：独立示例、类型别名表、字段表与运行期上限。"""
    example = (root / "examples" / "demo.yaml").read_text(encoding="utf-8").replace("\r\n", "\n")
    content = {
        EXAMPLE_BLOCK: f"```yaml\n{example.strip('\n')}\n```",
        ALIAS_BLOCK: literal_alias_table(),
        RUNTIME_LIMITS_BLOCK: runtime_limits_table(),
    }
    content.update({name: field_table(model) for name, model in FIELD_TABLES})
    return content


def generate(*, root: Path | None = None, check: bool) -> list[Path]:
    """更新全部受管区块；check 时只返回文档陈旧的路径。root 缺省取 ROOT，便于替换成临时工程。"""
    root = ROOT if root is None else root
    path = root / DOCUMENT_NAME
    current = path.read_text(encoding="utf-8").replace("\r\n", "\n")
    expected = replace_blocks(current, blocks(root))
    if expected == current:
        return []
    if check:
        return [path]
    write_atomic(path, expected)
    return []


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="生成 Probes 文档的受管区块")
    parser.add_argument("--check", action="store_true", help="只检查，不写文件")
    args = parser.parse_args(argv)
    try:
        stale = generate(check=args.check)
        reports = [
            stale_blocks(
                DOCUMENT_NAME,
                path.read_text(encoding="utf-8").replace("\r\n", "\n"),
                blocks(ROOT),
            )
            for path in stale
        ]
    except (OSError, ValueError) as error:
        print(str(error), file=sys.stderr)
        return 1
    if reports:
        print(f"{''.join(reports)}请执行 just probes-gen 更新", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
