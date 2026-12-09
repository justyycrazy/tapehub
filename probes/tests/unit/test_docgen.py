"""文档生成器：受管区块渲染、模型字段表、陈旧检查与锚点校验。"""

from __future__ import annotations

import importlib.util
from datetime import date
from pathlib import Path
from typing import Annotated, Literal, get_args

import pytest
from pydantic import BaseModel, Field, StringConstraints

MODULE_PATH = Path(__file__).resolve().parents[2] / "tools" / "docgen.py"
SPEC = importlib.util.spec_from_file_location("probes_docgen", MODULE_PATH)
assert SPEC is not None and SPEC.loader is not None
docgen = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(docgen)

generate = docgen.generate
replace_block = docgen.replace_block
replace_blocks = docgen.replace_blocks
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


def test_replace_blocks_rejects_block_without_generator() -> None:
    """生成器已不再产出的区块不能留在文档里冒充受管内容。"""
    text = document(["sample"]) + "\n" + document(["retired"])

    with pytest.raises(ValueError, match="生成区块 retired 没有生成器"):
        replace_blocks(text, {"sample": "新内容"})


def test_stale_blocks_lists_changed_lines() -> None:
    """陈旧报告逐块比较：先列消失的行，再列新增的行，未变化的块不列出。"""
    text = (
        "<!-- BEGIN GENERATED: kept -->\n| a |\n<!-- END GENERATED: kept -->\n\n"
        "<!-- BEGIN GENERATED: table -->\n| 旧 |\n| 留 |\n<!-- END GENERATED: table -->\n"
    )

    blocks = {"kept": "| a |", "table": "| 新 |\n| 留 |"}

    assert docgen.stale_blocks("docs/probes.md", text, blocks) == (
        "生成区块陈旧：docs/probes.md\n  table:\n  - | 旧 |\n  + | 新 |\n"
    )


def test_main_reports_stale_blocks_without_writing(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """--check 以非零状态退出并逐块给出差异，文档保持原样；不带参数时原子写入后返回 0。"""
    path = write_project(tmp_path)
    monkeypatch.setattr(docgen, "ROOT", tmp_path)

    assert docgen.main(["--check"]) == 1

    captured = capsys.readouterr()
    assert "生成区块陈旧：docs/probes.md" in captured.err
    assert f"  {docgen.EXAMPLE_BLOCK}:\n  - 旧内容\n  + ```yaml" in captured.err
    assert captured.err.endswith("请执行 just probes-gen 更新\n")
    assert path.read_text(encoding="utf-8") == document(docgen.block_ids())

    assert docgen.main([]) == 0
    assert "旧内容" not in path.read_text(encoding="utf-8")
    assert [item.name for item in path.parent.glob(".docgen-*")] == []


def test_generate_refuses_retired_block_without_writing(tmp_path: Path) -> None:
    """写入与比对两种模式都拒绝旧锚点，文档保持原样。"""
    path = write_project(tmp_path)
    path.write_text(
        path.read_text(encoding="utf-8") + "\n" + document(["retired"]), encoding="utf-8"
    )
    before = path.read_text(encoding="utf-8")

    for check in (False, True):
        with pytest.raises(ValueError, match="生成区块 retired 没有生成器"):
            generate(root=tmp_path, check=check)
    assert path.read_text(encoding="utf-8") == before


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


SyntheticCode = Annotated[str, StringConstraints(min_length=1, pattern="^[a-z]+$")]
SyntheticLiteral = Literal["alpha", "beta"]


class SyntheticModel(BaseModel):
    code: SyntheticCode = Field(description="代码|说明")
    pacing: float = Field(default=1.0, gt=0, le=3600, description="间隔")
    values: list[SyntheticLiteral] = Field(
        default=["alpha"], min_length=1, max_length=2, description="取值"
    )
    pair: tuple[Literal["none"], Literal["qfq"]] = Field(
        default=("none", "qfq"), description="组合"
    )
    enabled: bool = Field(default=True, alias="assert", description="开关")
    expires: date | None = Field(default=None, description="到期")


def test_field_table_renders_synthetic_model(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(
        docgen,
        "_ALIAS_NAMES",
        {id(SyntheticCode): "SyntheticCode", id(SyntheticLiteral): "SyntheticLiteral"},
    )
    monkeypatch.setattr(
        docgen, "_ALIAS_VALIDATORS", {id(get_args(SyntheticCode)[1]): "SyntheticCode"}
    )
    monkeypatch.setattr(docgen, "_LITERAL_ALIASES", {id(SyntheticLiteral): "SyntheticLiteral"})

    assert (
        field_table(SyntheticModel)
        == """| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `code` | SyntheticCode | 必需 | ≥ 1 字符；正则 `^[a-z]+$` | 代码\\|说明 |
| `pacing` | float | `1.0` | (0, 3600] | 间隔 |
| `values` | list[SyntheticLiteral] | `[alpha]` | 1..2 项 | 取值 |
| `pair` | [`none`, `qfq`] | `[none, qfq]` |  | 组合 |
| `assert` | bool | `true` |  | 开关 |
| `expires` | date（可为空） | 无 |  | 到期 |"""
    )
    assert (
        docgen.literal_alias_table((("synthetic", SyntheticModel),))
        == """| 别名 | 取值 |
| --- | --- |
| `SyntheticLiteral` | `alpha` / `beta` |"""
    )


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


def test_runtime_limits_table_reads_implementation_constants(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(docgen.report, "SAMPLE_BAR_LIMIT", 7)
    monkeypatch.setattr(docgen.raw, "RAW_SAMPLE_LIMIT", 9)
    monkeypatch.setattr(docgen.raw, "_DEPTH_LIMIT", 11)
    monkeypatch.setattr(docgen.raw, "_STRING_LIMIT", 13)
    monkeypatch.setattr(docgen.executor, "MAX_SSE_FRAME_BYTES", 3 << 20)

    assert docgen.runtime_limits_table() == (
        "| 项目 | 上限 |\n"
        "| --- | --- |\n"
        "| 每 case 的 bar 样本 | `7` 根 |\n"
        "| raw 样本的列表项或映射键 | `9` 项 |\n"
        "| raw 结果的裁剪深度 | `11` 层 |\n"
        "| raw 结果的单个字符串 | `13` 字符 |\n"
        "| 公共 SSE 单行与完整帧 | `3` MiB |"
    )
