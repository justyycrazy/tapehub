"""跨语言契约夹具的读取与比对。夹具位于 gateway/contracts/adapter_v1/golden。"""

from __future__ import annotations

import json
import os
from pathlib import Path
from typing import Any

GOLDEN = Path(__file__).resolve().parents[3] / "gateway" / "contracts" / "adapter_v1" / "golden"


def load(name: str) -> Any:
    """按 JSON 值读取夹具。"""
    path = GOLDEN / f"{name}.json"
    if not path.is_file():
        raise AssertionError(
            f"缺少契约夹具 {path.name}：先运行 UPDATE_GOLDEN=1 uv run pytest common/tests"
        )
    return json.loads(path.read_text(encoding="utf-8"))


def json_value(value: Any) -> Any:
    """经 JSON 往返归一元组、枚举与 pydantic 对象，再与夹具按值比较。"""
    return json.loads(json.dumps(value, ensure_ascii=False, allow_nan=False))


def store(name: str, value: Any) -> None:
    """仅在设置 UPDATE_GOLDEN=1 时写入由 Python 负责的夹具。"""
    if os.getenv("UPDATE_GOLDEN") == "1":
        text = json.dumps(value, ensure_ascii=False, indent=2, sort_keys=True, allow_nan=False)
        (GOLDEN / f"{name}.json").write_text(text + "\n", encoding="utf-8", newline="\n")
