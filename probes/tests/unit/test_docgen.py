"""文档生成器：受管区块渲染、陈旧检查与锚点校验。"""

from __future__ import annotations

import importlib.util
from pathlib import Path

import pytest

MODULE_PATH = Path(__file__).resolve().parents[2] / "tools" / "docgen.py"
SPEC = importlib.util.spec_from_file_location("probes_docgen", MODULE_PATH)
assert SPEC is not None and SPEC.loader is not None
docgen = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(docgen)
BLOCK = docgen.BLOCK
generate = docgen.generate
replace_block = docgen.replace_block

DOCUMENT = f"""# 标题

手写说明。

<!-- BEGIN GENERATED: {BLOCK} -->
旧内容
<!-- END GENERATED: {BLOCK} -->

尾部。
"""


def write_project(root: Path, document: str = DOCUMENT) -> Path:
    (root / "examples").mkdir()
    (root / "docs").mkdir()
    (root / "examples" / "demo.yaml").write_text("probe: demo\nversion: 1\n", encoding="utf-8")
    path = root / "docs" / "probes.md"
    path.write_text(document, encoding="utf-8")
    return path


def test_generate_renders_example_and_is_idempotent(tmp_path: Path) -> None:
    path = write_project(tmp_path)

    assert generate(root=tmp_path, check=False) == []
    text = path.read_text(encoding="utf-8")
    assert (
        f"<!-- BEGIN GENERATED: {BLOCK} -->\n"
        "```yaml\nprobe: demo\nversion: 1\n```\n"
        f"<!-- END GENERATED: {BLOCK} -->"
    ) in text
    assert text.startswith("# 标题\n\n手写说明。\n\n")
    assert text.endswith("\n\n尾部。\n")
    assert generate(root=tmp_path, check=True) == []


def test_generate_check_reports_stale_without_writing(tmp_path: Path) -> None:
    path = write_project(tmp_path)

    assert generate(root=tmp_path, check=True) == [path]
    assert path.read_text(encoding="utf-8") == DOCUMENT


@pytest.mark.parametrize(
    "document",
    [
        "# 缺少锚点\n",
        f"<!-- BEGIN GENERATED: {BLOCK} -->\n" * 2 + f"<!-- END GENERATED: {BLOCK} -->\n",
        f"<!-- END GENERATED: {BLOCK} -->\n<!-- BEGIN GENERATED: {BLOCK} -->\n",
        (
            f"<!-- BEGIN GENERATED: {BLOCK} -->\n"
            "<!-- BEGIN GENERATED: other -->\n"
            "<!-- END GENERATED: other -->\n"
            f"<!-- END GENERATED: {BLOCK} -->\n"
        ),
    ],
    ids=["missing", "duplicate", "reversed", "nested"],
)
def test_replace_block_rejects_broken_markers(document: str) -> None:
    with pytest.raises(ValueError, match="生成区块"):
        replace_block(document, BLOCK, "内容")
