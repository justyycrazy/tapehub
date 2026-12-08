"""adapter 文档生成器：受管区块替换与锚点校验。"""

from __future__ import annotations

import importlib.util
from pathlib import Path

import pytest

MODULE_PATH = Path(__file__).resolve().parents[2] / "tools" / "docgen.py"
SPEC = importlib.util.spec_from_file_location("adapters_docgen", MODULE_PATH)
assert SPEC is not None and SPEC.loader is not None
docgen = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(docgen)
BLOCK = "sample"

DOCUMENT = f"""# 标题

手写说明。

<!-- BEGIN GENERATED: {BLOCK} -->
旧内容
<!-- END GENERATED: {BLOCK} -->

尾部。
"""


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


def test_replace_block_rejects_block_without_generator() -> None:
    """生成器已不再产出的区块不能留在文档里冒充受管内容。"""
    retired = (
        "<!-- BEGIN GENERATED: legacy-environment -->\n旧表\n"
        "<!-- END GENERATED: legacy-environment -->\n\n"
    )

    with pytest.raises(SystemExit, match="生成区块 legacy-environment 没有生成器"):
        docgen.replace_block(retired + DOCUMENT, BLOCK, "新内容")
