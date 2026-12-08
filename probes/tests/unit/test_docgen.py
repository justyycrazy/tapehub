"""文档生成器：受管区块渲染、模型字段表、陈旧检查与锚点校验。"""

from __future__ import annotations

import importlib.util
from pathlib import Path

import pytest
from pydantic import BaseModel

from tapehub_probes import schema

MODULE_PATH = Path(__file__).resolve().parents[2] / "tools" / "docgen.py"
SPEC = importlib.util.spec_from_file_location("probes_docgen", MODULE_PATH)
assert SPEC is not None and SPEC.loader is not None
docgen = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(docgen)

generate = docgen.generate
replace_block = docgen.replace_block
field_table = docgen.field_table


def document(ids: list[str], inner: str = "旧内容") -> str:
    """带全部受管区块锚点的最小文档。"""
    blocks = "\n\n".join(
        f"<!-- BEGIN GENERATED: {name} -->\n{inner}\n<!-- END GENERATED: {name} -->" for name in ids
    )
    return f"# 标题\n\n手写说明。\n\n{blocks}\n\n尾部。\n"


def write_project(root: Path) -> Path:
    (root / "examples").mkdir()
    (root / "docs").mkdir()
    (root / "examples" / "demo.yaml").write_text("probe: demo\nversion: 1\n", encoding="utf-8")
    path = root / "docs" / "probes.md"
    path.write_text(document(docgen.block_ids()), encoding="utf-8")
    return path


def test_replace_block_preserves_prose() -> None:
    rendered = replace_block(document(["sample"]), "sample", "新内容")

    assert "旧内容" not in rendered
    assert "<!-- BEGIN GENERATED: sample -->\n新内容\n<!-- END GENERATED: sample -->" in rendered
    assert rendered.startswith("# 标题\n\n手写说明。\n\n")
    assert rendered.endswith("\n\n尾部。\n")


@pytest.mark.parametrize(
    "document_text",
    [
        "# 缺少锚点\n",
        "<!-- BEGIN GENERATED: sample -->\n" * 2 + "<!-- END GENERATED: sample -->\n",
        "<!-- BEGIN GENERATED: sample -->\n",
        "<!-- END GENERATED: sample -->\n<!-- BEGIN GENERATED: sample -->\n",
        (
            "<!-- BEGIN GENERATED: sample -->\n"
            "<!-- BEGIN GENERATED: other -->\n"
            "<!-- END GENERATED: other -->\n"
            "<!-- END GENERATED: sample -->\n"
        ),
    ],
    ids=["missing", "duplicate", "unclosed", "reversed", "nested"],
)
def test_replace_block_rejects_broken_markers(document_text: str) -> None:
    with pytest.raises(ValueError, match="生成区块"):
        replace_block(document_text, "sample", "内容")


def test_generate_renders_every_block_and_is_idempotent(tmp_path: Path) -> None:
    path = write_project(tmp_path)

    assert generate(root=tmp_path, check=False) == []
    text = path.read_text(encoding="utf-8")
    assert (
        f"<!-- BEGIN GENERATED: {docgen.EXAMPLE_BLOCK} -->\n"
        "```yaml\nprobe: demo\nversion: 1\n```\n"
        f"<!-- END GENERATED: {docgen.EXAMPLE_BLOCK} -->"
    ) in text
    assert "旧内容" not in text
    # 字段表与示例区块来自同一份文档：每个锚点都被真实内容替换。
    assert text.count("| 字段 | 类型 | 默认 | 约束 | 说明 |") == len(docgen.FIELD_TABLES)
    assert text.startswith("# 标题\n\n手写说明。\n\n")
    assert text.endswith("\n\n尾部。\n")
    assert generate(root=tmp_path, check=True) == []


def test_generate_check_reports_stale_without_writing(tmp_path: Path) -> None:
    path = write_project(tmp_path)

    assert generate(root=tmp_path, check=True) == [path]
    assert path.read_text(encoding="utf-8") == document(docgen.block_ids())


def test_field_table_renders_constraints() -> None:
    pacing = field_table(schema.PacingSpec)
    tolerance = field_table(schema.VariantConsistencySpec)
    top_level = field_table(schema.ProbeFile)
    adjust_diff = field_table(schema.AdjustDiffSpec)
    raw = field_table(schema.RawCaseSpec)

    assert (
        "| `call_interval_s` | float | `1.0` | (0, 3600] "
        "| 相邻两次公共 API 调用之间的最小间隔（秒） |" in pacing
    )
    assert "| `max_calls` | int | `120` | 1..100000 |" in pacing
    assert "| `tolerance` | float | `0.0` | ≥ 0；有限数 |" in tolerance
    assert "| `targets` | map[string, TargetSpec] | 必需 | ≥ 1 项 |" in top_level
    assert "| `raw` | list[RawCaseSpec] | `[]` | ≤ 50 项 |" in top_level
    assert '| `notes` | string | `""` | ≤ 5000 字符 |' in top_level
    assert "| `targets` | list[TargetRef] | 必需 | ≥ 1 项 |" in adjust_diff
    assert "| `fields` | list[BarField] | `[close]` | 1..6 项 |" in adjust_diff
    assert "| `call` | list[CallSpec] | 必需 | 1..20 项 |" in raw
    assert "正则 `^[A-Za-z][A-Za-z0-9._-]*$`" in raw
    assert "正则 `^[a-z][a-z0-9]*(-[a-z0-9]+)*$`" in top_level


def test_field_table_renders_required_default_and_alias() -> None:
    chain = field_table(schema.ChainSpec)
    adjust_diff = field_table(schema.AdjustDiffSpec)
    raw = field_table(schema.RawCaseSpec)
    connection = field_table(schema.ConnectionCaseSpec)

    assert "| `adjust_diff` | AdjustDiffSpec（可为空） | 无 |" in chain
    assert "| `page_limit` | int | `500` | 1..100000 |" in chain
    assert "| `pairs` | list[[Adjust, Adjust]] | `[[none, qfq]]` |" in adjust_diff
    assert "| `assert` | bool | `true` |" in raw
    assert "| `assert` | bool | `true` |" in connection
    assert "assert_" not in raw
    # 模型工厂与标量工厂：一个指向各自的字段表，一个展开为容器字面量。
    assert "| `pacing` | PacingSpec | 内置默认值 |" in field_table(schema.ProbeFile)
    assert "| `skip` | list[SkipSpec] | `[]` |" in chain


def test_field_table_renders_type_names() -> None:
    latency = field_table(schema.LatencySpec)
    top_level = field_table(schema.ProbeFile)
    truncation = field_table(schema.LimitTruncationSpec)

    assert "| `interval` | IntervalCode（可为空） | 无 |" in latency
    assert "| `interval` | IntervalCode | 必需 |" in truncation
    assert "| `max_range` | SpanCode | 必需 |" in truncation
    assert "| `expires` | BareDate（可为空） | 无 |" in field_table(schema.TargetSpec)
    assert "| `min_bars` | int（可为空） | 无 |" in field_table(schema.TargetSpec)
    assert "| `snap` | `month` / `quarter` / `half_year` | `month` |" in field_table(
        schema.HistoryDepthSpec
    )
    assert "| `connection` | list[ConnectionCaseSpec] |" in top_level


def test_literal_alias_table_lists_referenced_aliases() -> None:
    table = docgen.literal_alias_table()

    assert table.startswith("| 别名 | 取值 |\n| --- | --- |")
    assert "| `Adjust` | `none` / `qfq` / `hfq` |" in table
    assert "| `DataType` | `bars` / `quotes` |" in table
    assert "| `BarField` | `open` / `high` / `low` / `close` / `volume` / `amount` |" in table
    # 未被字段表引用的别名不列出。
    assert "AssetType" not in table


def test_field_table_requires_description() -> None:
    class Undocumented(BaseModel):
        value: int = 1

    with pytest.raises(ValueError, match=r"Undocumented\.value 缺少 description"):
        field_table(Undocumented)


def test_every_table_model_is_fully_documented() -> None:
    # 每个受管字段表都能渲染：缺说明的模型会在这里失败。
    tables = [field_table(model) for _, model in docgen.FIELD_TABLES]

    assert len(tables) == len(docgen.FIELD_TABLES)
    assert all(table.startswith("| 字段 | 类型 | 默认 | 约束 | 说明 |") for table in tables)
