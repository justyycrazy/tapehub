"""adapter 文档生成器：受管区块替换、锚点校验与词表表格渲染。"""

from __future__ import annotations

import importlib.util
import json
from pathlib import Path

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
    with pytest.raises(SystemExit, match="生成区块"):
        docgen.replace_block(document, BLOCK, "内容")


def test_replace_blocks_rejects_block_without_generator() -> None:
    """生成器已不再产出的区块不能留在文档里冒充受管内容。"""
    retired = (
        "<!-- BEGIN GENERATED: legacy-environment -->\n旧表\n"
        "<!-- END GENERATED: legacy-environment -->\n\n"
    )

    with pytest.raises(SystemExit, match="生成区块 legacy-environment 没有生成器"):
        docgen.replace_blocks(retired + DOCUMENT, {BLOCK: "新内容"})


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
}


def test_protocol_tables_render_vocabulary() -> None:
    """错误码对照与帧表只渲染词表：带状态的帧按取值展开，单元格里的竖线被转义。"""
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


def test_missing_vocabulary_names_the_fix(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(docgen, "VOCABULARY", tmp_path / "vocabulary.json")

    with pytest.raises(SystemExit, match="just gateway-gen-contract"):
        docgen.load_vocabulary()


def test_generate_updates_every_document(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """配置表与协议文档经同一入口更新：锚点齐全才写入，写入后比对即通过。"""
    docs = tmp_path / "docs"
    (docs / "providers").mkdir(parents=True)
    vocabulary = tmp_path / "vocabulary.json"
    vocabulary.write_text(json.dumps(VOCABULARY), encoding="utf-8")
    monkeypatch.setattr(docgen, "DOCS", docs)
    monkeypatch.setattr(docgen, "PROTOCOL", docs / "protocol.md")
    monkeypatch.setattr(docgen, "VOCABULARY", vocabulary)
    providers = []
    for name in docgen.DOCUMENTS:
        path = docs / "providers" / f"{name}.md"
        path.write_text(document([f"{name}-environment"]), encoding="utf-8")
        providers.append(path)
    protocol = docs / "protocol.md"
    protocol.write_text(document(["protocol-errors", "protocol-frames"]), encoding="utf-8")

    assert sorted(docgen.generate(check=True)) == sorted([*providers, protocol])

    assert docgen.generate(check=False) == []
    text = protocol.read_text(encoding="utf-8")
    assert "| `DEMO_A` | 422 | 参数\\|不合法 |" in text
    assert "| `DEMO_B` | 502 | 上游失败 |" in text
    assert "旧内容" not in text
    assert text.startswith("# 标题\n\n手写说明。\n\n")
    assert text.endswith("\n\n尾部。\n")
    assert docgen.generate(check=True) == []
