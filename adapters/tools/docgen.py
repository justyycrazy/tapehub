"""从各 adapter 的实现声明与 adapter_v1 契约制品生成文档中的受管区块。

在 adapters/ 下执行：不带参数时更新区块，--check 只比对并在区块陈旧时以非零状态退出。
区块语义与 gateway 的 tools/docgen 一致：全部文档渲染成功后才写入，写入为原子替换，
陈旧时逐块列出差异。
"""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
import tempfile
from collections import Counter
from collections.abc import Mapping, Sequence
from pathlib import Path
from types import ModuleType
from typing import Any

from tapehub_adapter_akshare import request_mapper as akshare_request
from tapehub_adapter_akshare import response_mapper as akshare_response
from tapehub_adapter_akshare.environment import SETTINGS as AKSHARE_SETTINGS
from tapehub_adapter_baostock import adapter as baostock_adapter
from tapehub_adapter_baostock import request_mapper as baostock_request
from tapehub_adapter_baostock import response_mapper as baostock_response
from tapehub_adapter_baostock.environment import SETTINGS as BAOSTOCK_SETTINGS
from tapehub_adapter_common.config import Setting
from tapehub_adapter_tqsdk import adapter as tqsdk_adapter
from tapehub_adapter_tqsdk import request_mapper as tqsdk_request
from tapehub_adapter_tqsdk import response_mapper as tqsdk_response
from tapehub_adapter_tqsdk import runtime as tqsdk_runtime
from tapehub_adapter_tqsdk.environment import SETTINGS as TQSDK_SETTINGS

ADAPTERS = Path(__file__).resolve().parents[1]
DOCS = ADAPTERS / "docs"
PROTOCOL = DOCS / "protocol.md"
ADAPTER_V1 = ADAPTERS.parent / "gateway" / "contracts" / "adapter_v1"
VOCABULARY = ADAPTER_V1 / "vocabulary.json"
PROTOCOL_SAMPLE = ADAPTER_V1 / "golden" / "protocol.json"
DOCUMENTS = {
    "akshare": AKSHARE_SETTINGS,
    "baostock": BAOSTOCK_SETTINGS,
    "tqsdk": TQSDK_SETTINGS,
}
# 文档里的全部起止标记；区块名用来确认每个锚点都有生成器。
MARKER = re.compile(r"<!-- (?:BEGIN|END) GENERATED: ([^>]+) -->")
SIDES = {"gateway": "TapeHub", "adapter": "adapter"}


class Fact:
    """一条发布到文档的实现事实：登记模块常量的取值直接读声明，派生事实显式给出取值。"""

    def __init__(
        self,
        label: str,
        unit: str = "",
        module: ModuleType | None = None,
        name: str = "",
        value: Any = None,
    ) -> None:
        self.label, self.unit, self.module, self.name, self.value = label, unit, module, name, value

    def resolve(self) -> Any:
        return getattr(self.module, self.name) if self.module is not None else self.value


# 事实表要核对数值常量是否全部登记的模块。
ADAPTER_MODULES = {
    "akshare": (akshare_request, akshare_response),
    "baostock": (baostock_adapter, baostock_request, baostock_response),
    "tqsdk": (tqsdk_adapter, tqsdk_request, tqsdk_response, tqsdk_runtime),
}

# 各 adapter 文档的事实表：映射与白名单显式登记，模块级数值常量必须全部登记，未登记即生成失败。
ADAPTER_FACTS = {
    "akshare": (
        Fact("美股交易所到东财市场代码的映射", module=akshare_request, name="_US_EM_MARKET_CODES"),
        Fact("东财的周期参数映射", module=akshare_request, name="_PERIOD_BY_INTERVAL"),
        Fact("复权参数映射", module=akshare_request, name="_ADJUST_CODES"),
        Fact(
            "各 operation 的 extensions 映射（上游列 → 标准字段）",
            value={
                operation: mapping["extensions"]
                for operation, mapping in akshare_response._MAPPINGS.items()
                if mapping.get("extensions")
            },
        ),
        Fact(
            "各 operation 的 volume 换算系数，未列出的不换算",
            value={
                operation: mapping["volume_scale"]
                for operation, mapping in akshare_response._MAPPINGS.items()
                if mapping.get("volume_scale", 1.0) != 1.0
            },
        ),
    ),
    "baostock": (
        Fact(
            "上游单次响应达到该行数时标记 partial", "count", baostock_adapter, "_UPSTREAM_ROW_LIMIT"
        ),
        Fact("SDK 每页行数", "count", baostock_adapter, "_SDK_PAGE_SIZE"),
        Fact("未登录的错误码", module=baostock_adapter, name="_NO_LOGIN_ERROR_CODE"),
        Fact("网络类错误码的前缀", module=baostock_adapter, name="_NETWORK_ERROR_CODE_PREFIX"),
        Fact(
            "映射为 INVALID_REQUEST 的上游错误码",
            module=baostock_adapter,
            name="_REQUEST_ERROR_REASONS",
        ),
        Fact(
            "以受控 reason 区分的账号类上游错误码",
            module=baostock_adapter,
            name="_ACCOUNT_ERROR_REASONS",
        ),
        Fact("周期到上游 frequency 的映射", module=baostock_request, name="_PERIOD_BY_INTERVAL"),
        Fact("复权到上游 adjustflag 的映射", module=baostock_request, name="_ADJUST_CODES"),
        Fact(
            "个股日线 extensions 映射（上游列 → 标准字段）",
            module=baostock_response,
            name="_STOCK_DAILY_EXTENSIONS",
        ),
        Fact(
            "指数与 ETF 日线 extensions 映射（上游列 → 标准字段）",
            module=baostock_response,
            name="_INDEX_DAILY_EXTENSIONS",
        ),
        Fact(
            "周月线 extensions 映射（上游列 → 标准字段）",
            module=baostock_response,
            name="_WEEKLY_MONTHLY_EXTENSIONS",
        ),
    ),
    "tqsdk": (
        Fact(
            "单次 K 线请求固定取最新 N 根，再按请求闭区间过滤",
            "count",
            tqsdk_request,
            "UPSTREAM_MAX_BARS",
        ),
        Fact("周期到上游 K 线持续秒数的映射", module=tqsdk_request, name="_DURATION_SECONDS"),
        Fact("复权到上游 adj_type 的映射", module=tqsdk_request, name="_ADJ_TYPE"),
        Fact("交易所的 symbol 改写规则", module=tqsdk_request, name="_SYMBOL_REWRITES"),
        Fact("主连与加权指数的上游前缀", module=tqsdk_request, name="_ASSET_PREFIXES"),
        Fact("结构期权原生符号模板", module=tqsdk_request, name="_OPTION_FORMATS"),
        Fact(
            "ETF 期权数字码直拼的交易所",
            module=tqsdk_request,
            name="_ETF_OPTION_EXCHANGES",
        ),
        Fact("bars extensions 白名单", module=tqsdk_response, name="_BAR_EXTENSIONS"),
        Fact("quotes extensions 白名单", module=tqsdk_response, name="_QUOTE_EXTENSIONS"),
        Fact(
            "adapter 注入的快照 extensions 字段",
            module=tqsdk_response,
            name="_SNAPSHOT_AGE_EXTENSION",
        ),
        Fact(
            "Runtime 持续非 READY 超过该时长后由适配器替换",
            "second",
            tqsdk_adapter,
            "_RUNTIME_REPLACE_GRACE_SECONDS",
        ),
        Fact(
            "转 FATAL 后允许新 Runtime 的指数冷却起点",
            "second",
            tqsdk_adapter,
            "_FATAL_RETRY_INITIAL_SECONDS",
        ),
        Fact("转 FATAL 后指数冷却的上限", "second", tqsdk_adapter, "_FATAL_RETRY_CAP_SECONDS"),
        Fact("等待快照首包时轮询缓存的间隔", "second", tqsdk_adapter, "_SNAPSHOT_POLL_INTERVAL"),
        Fact(
            "连续 wait_update 异常达到该次数即代际重建",
            "count",
            tqsdk_runtime,
            "_WATCHDOG_STREAK_LIMIT",
        ),
        Fact(
            "代际重建与构造失败后的指数退避起点",
            "second",
            tqsdk_runtime,
            "_REBUILD_BACKOFF_SECONDS",
        ),
        Fact("构造失败退避的上限", "second", tqsdk_runtime, "_CONSTRUCT_BACKOFF_CAP_SECONDS"),
        Fact(
            "连续构造失败达到该次数即转 FATAL", "count", tqsdk_runtime, "_CONSTRUCT_ATTEMPT_LIMIT"
        ),
        Fact("单个 symbol 订阅重试的次数上限", "count", tqsdk_runtime, "_SUBSCRIBE_ATTEMPT_LIMIT"),
        Fact(
            "两次 K 线序列回收之间的最小间隔",
            "second",
            tqsdk_runtime,
            "_KLINE_RECYCLE_MIN_INTERVAL_SECONDS",
        ),
        Fact("每日代际回收的北京时间整点", "clock_hour", tqsdk_runtime, "_DAILY_RECYCLE_HOUR"),
        Fact(
            "不存在合约负缓存的保留时长", "second", tqsdk_runtime, "_NONEXISTENT_CACHE_TTL_SECONDS"
        ),
        Fact("不存在合约负缓存的条数上限", "count", tqsdk_runtime, "_NONEXISTENT_CACHE_LIMIT"),
        Fact(
            "不存在合约触发重建后的退避起点",
            "second",
            tqsdk_runtime,
            "_NONEXISTENT_BACKOFF_INITIAL_SECONDS",
        ),
        Fact(
            "不存在合约重建退避的上限", "second", tqsdk_runtime, "_NONEXISTENT_BACKOFF_CAP_SECONDS"
        ),
        Fact(
            "代际 READY 后稳定存活达到该时长才复位退避连击",
            "second",
            tqsdk_runtime,
            "_NONEXISTENT_STABLE_RESET_SECONDS",
        ),
        Fact(
            "recycling_backoff 的 retry_after 额外包含的构建余量",
            "second",
            tqsdk_runtime,
            "_RETRY_AFTER_BUILD_MARGIN_SECONDS",
        ),
        Fact(
            "重复权限 WARNING 的限频窗口",
            "second",
            tqsdk_runtime,
            "_PERMISSION_LOG_INTERVAL_SECONDS",
        ),
    ),
}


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


def fenced(language: str, content: str) -> str:
    return f"```{language}\n{content.strip(chr(10))}\n```"


def scalar(value: Any) -> str:
    value = getattr(value, "value", value)
    if isinstance(value, str):
        return f"`{value}`" if value else '`""`'
    return str(value)


def quantity(value: int | float, unit: str) -> str:
    """按单位渲染数值：时长与字节换算为易读单位，整点写成时刻，其余原样。"""
    if unit == "second":
        for size, label in ((86400, "天"), (3600, "小时"), (60, "分钟")):
            if value >= size and value % size == 0:
                return f"`{value // size:g}` {label}"
        return f"`{value:g}` 秒"
    if unit == "byte":
        for size, label in ((1 << 20, "MiB"), (1 << 10, "KiB")):
            if value >= size and value % size == 0:
                return f"`{value // size}` {label}"
        return f"`{value}` 字节"
    if unit == "clock_hour":
        return f"`{int(value):02d}:00`"
    if unit == "count":
        return f"`{value:g}`" if isinstance(value, float) else f"`{value}`"
    return f"{value:g}" if isinstance(value, float) else str(value)


def sort_key(item: Any) -> str:
    return str(getattr(item, "value", item))


def render_value(value: Any, unit: str = "") -> str:
    """把声明渲染成一格：映射按键排序写成 k → v，容器逐项连接，数值按单位换算。"""
    if isinstance(value, Mapping):
        return "、".join(
            f"{scalar(key)} → {nested(item)}"
            for key, item in sorted(value.items(), key=lambda i: sort_key(i[0]))
        )
    if isinstance(value, (set, frozenset)):
        return "、".join(scalar(item) for item in sorted(value, key=sort_key))
    if isinstance(value, (list, tuple)):
        return "、".join(scalar(item) for item in value)
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        return quantity(value, unit)
    return scalar(value)


def nested(item: Any) -> str:
    text = render_value(item)
    return f"{{{text}}}" if isinstance(item, (Mapping, set, frozenset, list, tuple)) else text


def undocumented_constants() -> list[str]:
    """未登记进事实表的模块级数值常量；新增常量必须登记，否则文档无从得知。"""
    registered = {fact.name for facts in ADAPTER_FACTS.values() for fact in facts}
    missing = []
    for modules in ADAPTER_MODULES.values():
        for module in modules:
            for name, value in vars(module).items():
                numeric = isinstance(value, (int, float)) and not isinstance(value, bool)
                if name.isupper() and numeric and name not in registered:
                    missing.append(f"{module.__name__}.{name}")
    return sorted(missing)


def facts_table(adapter: str) -> str:
    missing = undocumented_constants()
    if missing:
        raise ValueError("未登记进事实表的数值常量：" + "、".join(missing))
    lines = ["| 项目 | 取值 |", "| --- | --- |"]
    for fact in ADAPTER_FACTS[adapter]:
        lines.append(f"| {fact.label} | {cell(render_value(fact.resolve(), fact.unit))} |")
    return "\n".join(lines)


def protocol_tables(vocabulary: dict[str, Any]) -> dict[str, str]:
    """协议文档的受管区块：错误码对照、帧表与参数表，取值与说明全部来自 adapter_v1 词表。"""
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
    parameters = ["| 参数 | 取值 | 实现方 | 说明 |", "| --- | --- | --- | --- |"]
    for item in vocabulary["parameters"]:
        taken = render_value(item["value"], item["unit"])
        parameters.append(
            f"| `{item['name']}` | {taken} | {SIDES[item['side']]} | {cell(item['description'])} |"
        )
    return {
        "protocol-errors": "\n".join(errors),
        "protocol-frames": "\n".join(frames),
        "protocol-parameters": "\n".join(parameters),
    }


def protocol_samples(sample: dict[str, Any]) -> dict[str, str]:
    """协议文档的样本：注册、bars 请求与响应、错误包络与 SSE 帧一律渲染 golden/protocol.json。"""

    def json_sample(name: str) -> str:
        return fenced("json", json.dumps(sample[name], ensure_ascii=False, indent=2))

    frames = "\n\n".join(
        f"event: {frame['event']}\n"
        f"data: {json.dumps(frame['data'], ensure_ascii=False, separators=(',', ':'))}"
        for frame in sample["frames"]
    )
    return {
        "protocol-registration-request": json_sample("registration"),
        "protocol-registration-response": json_sample("registration_response"),
        "protocol-bars-request": json_sample("bars_request"),
        "protocol-bars-response": json_sample("bars"),
        "protocol-error-envelope": json_sample("error_envelope"),
        "protocol-frames-sample": fenced("text", frames),
    }


def load_json(path: Path) -> dict[str, Any]:
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except OSError as error:
        raise OSError(
            f"缺少 adapter_v1 制品 {path.name}：请先运行 just gateway-gen-contract"
        ) from error


def blocks() -> dict[Path, dict[str, str]]:
    """各文档及其受管区块：三家 Provider 文档的配置表与事实表，协议文档的表与样本。"""
    documents = {}
    for name, settings in DOCUMENTS.items():
        documents[DOCS / "providers" / f"{name}.md"] = {
            f"{name}-environment": environment_table(settings),
            f"{name}-facts": facts_table(name),
        }
    documents[PROTOCOL] = protocol_tables(load_json(VOCABULARY)) | protocol_samples(
        load_json(PROTOCOL_SAMPLE)
    )
    return documents


def replace_block(document: str, block: str, content: str) -> str:
    begin, end = f"<!-- BEGIN GENERATED: {block} -->", f"<!-- END GENERATED: {block} -->"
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


def replace_blocks(document: str, expected: dict[str, str]) -> str:
    retired = sorted(set(MARKER.findall(document)) - set(expected))
    if retired:
        raise ValueError(f"生成区块 {'、'.join(retired)} 没有生成器")
    for block in sorted(expected):
        document = replace_block(document, block, expected[block])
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


def render() -> list[tuple[Path, str, dict[str, str], str]]:
    """逐文档读取并渲染，返回 (路径, 现有内容, 期望区块, 渲染结果)；任一文档锚点损坏即整体失败。"""
    rendered = []
    for path, expected_blocks in blocks().items():
        current = path.read_text(encoding="utf-8").replace("\r\n", "\n")
        rendered.append((path, current, expected_blocks, replace_blocks(current, expected_blocks)))
    return rendered


def generate(*, check: bool) -> list[Path]:
    """更新全部受管区块；check 时只返回区块陈旧的文档，写入要等全部文档渲染成功。"""
    stale = [item for item in render() if item[3] != item[1]]
    if not check:
        for path, _current, _blocks, expected in stale:
            write_atomic(path, expected)
        return []
    return [path for path, *_rest in stale]


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="从环境变量声明与 adapter_v1 词表生成 adapter 文档的受管区块"
    )
    parser.add_argument("--check", action="store_true", help="只比对，不写文件")
    args = parser.parse_args(argv)
    try:
        stale = generate(check=args.check)
        expected = blocks() if stale else {}
        reports = [
            stale_blocks(
                path.relative_to(DOCS).as_posix(),
                path.read_text(encoding="utf-8").replace("\r\n", "\n"),
                expected[path],
            )
            for path in stale
        ]
    except (OSError, ValueError) as error:
        print(str(error), file=sys.stderr)
        return 1
    if reports:
        print(f"{''.join(reports)}请执行 just adapters-gen 更新", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
