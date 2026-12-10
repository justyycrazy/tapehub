"""adapter 文档生成器：受管区块替换、锚点校验与词表表格渲染。"""

from __future__ import annotations

import importlib.util
import json
from pathlib import Path
from typing import Any

import pytest

MODULE_PATH = Path(__file__).resolve().parents[2] / "tools" / "docgen.py"
SPEC = importlib.util.spec_from_file_location("adapters_docgen", MODULE_PATH)
assert SPEC is not None and SPEC.loader is not None
docgen = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(docgen)
BLOCK = "sample"


def document(ids: list[str], inner: str = "旧内容") -> str:
    """带指定受管区块锚点的最小文档。"""
    blocks = "\n\n".join(
        f"<!-- BEGIN GENERATED: {name} -->\n{inner}\n<!-- END GENERATED: {name} -->" for name in ids
    )
    return f"# 标题\n\n手写说明。\n\n{blocks}\n\n尾部。\n"


DOCUMENT = document([BLOCK])


def test_replace_block_preserves_prose() -> None:
    rendered = docgen.replace_block(DOCUMENT, BLOCK, "新内容")

    assert "旧内容" not in rendered
    assert f"<!-- BEGIN GENERATED: {BLOCK} -->\n新内容\n<!-- END GENERATED: {BLOCK} -->" in rendered
    assert rendered.startswith("# 标题\n\n手写说明。\n\n")
    assert rendered.endswith("\n\n尾部。\n")


def test_replace_block_trims_content_newlines() -> None:
    """区块内容的首尾换行一律去掉，与 gateway 的 tools/docgen 一致。"""
    rendered = docgen.replace_block(document([BLOCK]), BLOCK, "\n\n| a |\n\n")

    assert f"<!-- BEGIN GENERATED: {BLOCK} -->\n| a |\n<!-- END GENERATED: {BLOCK} -->" in rendered


@pytest.mark.parametrize(
    "document",
    [
        "# 缺少锚点\n",
        f"<!-- BEGIN GENERATED: {BLOCK} -->\n" * 2 + f"<!-- END GENERATED: {BLOCK} -->\n",
        f"<!-- BEGIN GENERATED: {BLOCK} -->\n",
        f"<!-- END GENERATED: {BLOCK} -->\n<!-- BEGIN GENERATED: {BLOCK} -->\n",
        (
            f"<!-- BEGIN GENERATED: {BLOCK} -->\n"
            "<!-- BEGIN GENERATED: other -->\n"
            "<!-- END GENERATED: other -->\n"
            f"<!-- END GENERATED: {BLOCK} -->\n"
        ),
    ],
    ids=["missing", "duplicate", "unclosed", "reversed", "nested"],
)
def test_replace_block_rejects_broken_markers(document: str) -> None:
    with pytest.raises(ValueError, match="生成区块"):
        docgen.replace_block(document, BLOCK, "内容")


def test_replace_blocks_rejects_block_without_generator() -> None:
    """生成器已不再产出的区块不能留在文档里冒充受管内容。"""
    retired = (
        "<!-- BEGIN GENERATED: legacy-environment -->\n旧表\n"
        "<!-- END GENERATED: legacy-environment -->\n\n"
    )

    with pytest.raises(ValueError, match="生成区块 legacy-environment 没有生成器"):
        docgen.replace_blocks(retired + DOCUMENT, {BLOCK: "新内容"})


def test_stale_blocks_lists_changed_lines() -> None:
    """陈旧报告逐块比较：先列消失的行，再列新增的行，未变化的块不列出。"""
    text = (
        "<!-- BEGIN GENERATED: kept -->\n| a |\n<!-- END GENERATED: kept -->\n\n"
        f"<!-- BEGIN GENERATED: {BLOCK} -->\n| 旧 |\n| 留 |\n<!-- END GENERATED: {BLOCK} -->\n"
    )
    blocks = {BLOCK: "| 新 |\n| 留 |", "kept": "| a |"}

    assert docgen.stale_blocks("docs/api.md", text, blocks) == (
        f"生成区块陈旧：docs/api.md\n  {BLOCK}:\n  - | 旧 |\n  + | 新 |\n"
    )


VOCABULARY = {
    "errors": [
        {"code": "DEMO_A", "status": 422, "description": "参数|不合法"},
        {"code": "DEMO_B", "status": 502, "description": "上游失败"},
    ],
    "stream_events": [
        {
            "event": "status",
            "data_fields": ["status"],
            "description": "订阅状态通知",
            "statuses": [
                {"status": "subscribed", "description": "订阅建立"},
                {"status": "recycling", "description": "代际重建"},
            ],
        },
        {"event": "heartbeat", "data_fields": ["type", "ts"], "description": "内部保活"},
    ],
    "parameters": [
        {
            "name": "stream_read_watchdog",
            "side": "gateway",
            "value": 45,
            "unit": "second",
            "description": "读看门狗",
        },
        {
            "name": "response_max",
            "side": "gateway",
            "value": 67108864,
            "unit": "byte",
            "description": "响应上限",
        },
        {
            "name": "registration_backoff",
            "side": "adapter",
            "value": 0.2,
            "unit": "second",
            "description": "注册退避",
        },
    ],
}

PROTOCOL_SAMPLE = {
    "registration": {
        "provider": "demo",
        "instance_id": "adapter_demo",
        "base_url": "http://demo:8000",
        "protocol_version": "adapter_v1",
        "manifest_digest": "sha256:00",
    },
    "registration_response": {
        "registration_id": "reg_demo",
        "heartbeat_interval_seconds": 5,
        "lease_seconds": 15,
    },
    "bars_request": {"operation": "demo_bars", "variant": "demo"},
    "bars": {"bars": [], "source_time": None, "partial": False},
    "error_envelope": {"error": {"code": "UPSTREAM_ERROR", "message": "failed"}},
    "frames": [
        {"event": "heartbeat", "data": {"type": "heartbeat", "ts": "2026-01-05T09:30:00+08:00"}},
        {"event": "status", "data": {"status": "subscribed"}},
    ],
}

PROTOCOL_BLOCKS = [
    "protocol-errors",
    "protocol-frames",
    "protocol-parameters",
    "protocol-registration-request",
    "protocol-registration-response",
    "protocol-bars-request",
    "protocol-bars-response",
    "protocol-error-envelope",
    "protocol-frames-sample",
]


@pytest.mark.parametrize(
    ("value", "unit", "expected"),
    [
        (86400, "second", "`1` 天"),
        (120.0, "second", "`2` 分钟"),
        (0.05, "second", "`0.05` 秒"),
        (65536, "byte", "`64` KiB"),
        (1048576, "byte", "`1` MiB"),
        (1000, "byte", "`1000` 字节"),
        (4, "clock_hour", "`04:00`"),
        (3, "count", "`3`"),
        ({"P1M": 1, "P1D": 2}, "", "`P1D` → 2、`P1M` → 1"),
        ({"stock": ["SH", "SZ"]}, "", "`stock` → {`SH`、`SZ`}"),
        (("open_oi", "close_oi"), "", "`open_oi`、`close_oi`"),
        ({"none": ""}, "", '`none` → `""`'),
    ],
)
def test_render_value(value: Any, unit: str, expected: str) -> None:
    """映射按键排序、容器逐项连接，数值按单位换算为易读形式。"""
    assert docgen.render_value(value, unit) == expected


def test_protocol_tables_render_vocabulary() -> None:
    """错误码对照、帧表与参数表只渲染词表：带状态的帧按取值展开，单元格里的竖线被转义。"""
    tables = docgen.protocol_tables(VOCABULARY)

    assert tables["protocol-errors"] == (
        "| 错误码 | HTTP | 含义 |\n| --- | --- | --- |\n"
        "| `DEMO_A` | 422 | 参数\\|不合法 |\n"
        "| `DEMO_B` | 502 | 上游失败 |"
    )
    assert tables["protocol-frames"] == (
        "| event | data | 语义 |\n| --- | --- | --- |\n"
        '| status | `{status:"subscribed"}` | 订阅建立 |\n'
        '| status | `{status:"recycling"}` | 代际重建 |\n'
        "| heartbeat | `{type, ts}` | 内部保活 |"
    )
    assert tables["protocol-parameters"] == (
        "| 参数 | 取值 | 实现方 | 说明 |\n| --- | --- | --- | --- |\n"
        "| `stream_read_watchdog` | `45` 秒 | TapeHub | 读看门狗 |\n"
        "| `response_max` | `64` MiB | TapeHub | 响应上限 |\n"
        "| `registration_backoff` | `0.2` 秒 | adapter | 注册退避 |"
    )


def test_protocol_samples_render_golden() -> None:
    """协议文档的样本逐字渲染 golden/protocol.json：JSON 保持键序，SSE 帧用空行分隔。"""
    blocks = docgen.protocol_samples(PROTOCOL_SAMPLE)

    assert blocks["protocol-registration-response"] == (
        "```json\n"
        '{\n  "registration_id": "reg_demo",\n'
        '  "heartbeat_interval_seconds": 5,\n  "lease_seconds": 15\n}'
        "\n```"
    )
    assert blocks["protocol-frames-sample"] == (
        "```text\n"
        "event: heartbeat\n"
        'data: {"type":"heartbeat","ts":"2026-01-05T09:30:00+08:00"}\n'
        "\n"
        "event: status\n"
        'data: {"status":"subscribed"}\n'
        "```"
    )


def test_every_adapter_numeric_constant_is_documented() -> None:
    """三家 adapter 的模块级数值常量都登记进了事实表，每张表都能渲染。"""
    assert docgen.undocumented_constants() == []
    for adapter, facts in docgen.ADAPTER_FACTS.items():
        assert docgen.facts_table(adapter).startswith("| 项目 | 取值 |\n| --- | --- |\n")
        assert len(facts) >= 5


def test_facts_table_fails_closed_on_undocumented_constant(monkeypatch: pytest.MonkeyPatch) -> None:
    """新增数值常量不登记即生成失败，错误信息指出未登记的常量。"""
    monkeypatch.setattr(docgen.tqsdk_runtime, "_UNDOCUMENTED_DEMO", 7, raising=False)

    with pytest.raises(ValueError, match="tapehub_adapter_tqsdk.runtime._UNDOCUMENTED_DEMO"):
        docgen.facts_table("tqsdk")


def test_missing_contract_artifact_names_the_fix(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(docgen, "PROTOCOL_SAMPLE", tmp_path / "protocol.json")

    with pytest.raises(OSError, match="just gateway-gen-contract"):
        docgen.load_json(docgen.PROTOCOL_SAMPLE)


def write_project(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, protocol_blocks: list[str]
) -> dict[str, Path]:
    """带全部锚点的最小文档集；协议文档的锚点由调用方指定，用来构造损坏场景。"""
    docs = tmp_path / "docs"
    (docs / "providers").mkdir(parents=True)
    (tmp_path / "vocabulary.json").write_text(json.dumps(VOCABULARY), encoding="utf-8")
    (tmp_path / "protocol.json").write_text(json.dumps(PROTOCOL_SAMPLE), encoding="utf-8")
    monkeypatch.setattr(docgen, "DOCS", docs)
    monkeypatch.setattr(docgen, "PROTOCOL", docs / "protocol.md")
    monkeypatch.setattr(docgen, "VOCABULARY", tmp_path / "vocabulary.json")
    monkeypatch.setattr(docgen, "PROTOCOL_SAMPLE", tmp_path / "protocol.json")
    paths = {"protocol": docs / "protocol.md"}
    paths["protocol"].write_text(document(protocol_blocks), encoding="utf-8")
    for name in docgen.DOCUMENTS:
        path = docs / "providers" / f"{name}.md"
        path.write_text(document([f"{name}-environment", f"{name}-facts"]), encoding="utf-8")
        paths[name] = path
    return paths


def test_generate_updates_every_document(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """配置表、事实表与协议文档经同一入口更新：锚点齐全才写入，写入后不留临时文件，比对即通过。"""
    paths = write_project(tmp_path, monkeypatch, PROTOCOL_BLOCKS)

    assert sorted(docgen.generate(check=True)) == sorted(paths.values())

    assert docgen.generate(check=False) == []
    text = paths["protocol"].read_text(encoding="utf-8")
    assert "| `DEMO_A` | 422 | 参数\\|不合法 |" in text
    assert "| `registration_backoff` | `0.2` 秒 | adapter |" in text
    assert "旧内容" not in text
    assert text.startswith("# 标题\n\n手写说明。\n\n")
    assert text.endswith("\n\n尾部。\n")
    assert "| 单次 K 线请求固定取最新 N 根" in paths["tqsdk"].read_text(encoding="utf-8")
    assert docgen.generate(check=True) == []
    assert [path.name for path in (tmp_path / "docs").rglob(".docgen-*")] == []


def test_generate_writes_nothing_when_any_document_is_broken(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """任一文档锚点损坏即整体失败：排在前面的文档也不得落盘。"""
    paths = write_project(tmp_path, monkeypatch, [])
    before = {name: path.read_text(encoding="utf-8") for name, path in paths.items()}

    for check in (False, True):
        with pytest.raises(ValueError, match="生成区块 protocol-bars-request 必须各有一个起止标记"):
            docgen.generate(check=check)
        assert {name: path.read_text(encoding="utf-8") for name, path in paths.items()} == before


def test_main_reports_stale_blocks_without_writing(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """--check 以非零状态退出并逐块给出差异，文档保持原样；不带参数时写入后返回 0。"""
    paths = write_project(tmp_path, monkeypatch, PROTOCOL_BLOCKS)

    assert docgen.main(["--check"]) == 1

    captured = capsys.readouterr()
    assert "生成区块陈旧：protocol.md" in captured.err
    assert "  protocol-errors:\n  - 旧内容\n  + | 错误码 | HTTP | 含义 |" in captured.err
    assert "生成区块陈旧：providers/tqsdk.md" in captured.err
    assert captured.err.endswith("请执行 just adapters-gen 更新\n")
    assert paths["protocol"].read_text(encoding="utf-8") == document(PROTOCOL_BLOCKS)

    assert docgen.main([]) == 0
    assert "旧内容" not in paths["protocol"].read_text(encoding="utf-8")
