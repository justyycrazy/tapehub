"""公共 API 词表：probes 手写的常量必须与 gateway 测试写出的 public_v1 夹具一致。"""

from __future__ import annotations

import json
import typing
from pathlib import Path

from tapehub_probes import schema
from tapehub_probes.executor import StreamStatus

ROOT = Path(__file__).resolve().parents[2]
VOCABULARY = ROOT.parent / "gateway" / "contracts" / "public_v1" / "golden" / "vocabulary.json"
assert VOCABULARY.is_file(), f"缺少公共 API 词表夹具：{VOCABULARY}"
VOCAB: dict[str, typing.Any] = json.loads(VOCABULARY.read_text(encoding="utf-8"))

# _INTERVAL_LIMITS 按捕获组下标存放，这里映射为夹具里的分量名。
LIMIT_NAMES = {1: "day", 2: "week", 3: "month", 4: "second", 5: "minute", 6: "hour"}


def test_asset_types_match_gateway() -> None:
    assert sorted(schema.ASSET_TYPES) == VOCAB["asset_types"]


def test_data_types_match_gateway() -> None:
    assert sorted(typing.get_args(schema.DataType)) == VOCAB["data_types"]


def test_adjustments_match_gateway() -> None:
    assert sorted(schema.ADJUSTS) == VOCAB["adjustments"]


def test_interval_limits_match_gateway() -> None:
    limits = {
        LIMIT_NAMES[index]: limit for index, (_unit, limit) in schema._INTERVAL_LIMITS.items()
    }
    assert limits == VOCAB["interval_limits"]


def test_stream_statuses_match_gateway() -> None:
    assert list(typing.get_args(StreamStatus)) == VOCAB["stream_statuses"]
