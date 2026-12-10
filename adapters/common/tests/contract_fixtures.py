"""跨语言契约制品的读取与比对：夹具在 golden/，词表在 adapter_v1 根目录。"""

from __future__ import annotations

import json
import os
from pathlib import Path
from typing import Any

ADAPTER_V1 = Path(__file__).resolve().parents[3] / "gateway" / "contracts" / "adapter_v1"
GOLDEN = ADAPTER_V1 / "golden"
VOCABULARY = ADAPTER_V1 / "vocabulary.json"


def load_vocabulary() -> Any:
    """读取 adapter_v1 词表：adapter 可返回的受控错误码、内部 SSE 事件与状态，带说明。"""
    return json.loads(VOCABULARY.read_text(encoding="utf-8"))


def load(name: str) -> Any:
    """按 JSON 值读取夹具。"""
    path = GOLDEN / f"{name}.json"
    if not path.is_file():
        raise AssertionError(
            f"缺少契约夹具 {path.name}：夹具随仓库提交，被误删时从版本基线恢复；"
            "新增或变更后用 just gateway-golden-adapter 或 just adapters-golden-protocol 生成"
        )
    return json.loads(path.read_text(encoding="utf-8"))


def json_value(value: Any) -> Any:
    """经 JSON 往返归一元组、枚举与 pydantic 对象，再与夹具按值比较。"""
    return json.loads(json.dumps(value, ensure_ascii=False, allow_nan=False))


def store(name: str, value: Any) -> None:
    """仅在设置 UPDATE_GOLDEN=1 时写入由 Python 负责的夹具。"""
    if os.getenv("UPDATE_GOLDEN") != "1":
        return
    # CI 里夹具只能被比较：环境变量一旦残留，所有比较都会变成回写，校验静默失效。
    if os.getenv("CI"):
        raise AssertionError("UPDATE_GOLDEN 不能在 CI 中设置")
    text = json.dumps(value, ensure_ascii=False, indent=2, sort_keys=True, allow_nan=False)
    (GOLDEN / f"{name}.json").write_text(text + "\n", encoding="utf-8", newline="\n")
