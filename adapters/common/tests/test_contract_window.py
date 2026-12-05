"""交易日窗口归一：人工维护的真值表，与 gateway 的 FilterWindow 各自对照。"""

from datetime import datetime

import pytest
from contract_fixtures import load

from tapehub_adapter_common.models import BarQuery


@pytest.mark.parametrize("case", load("window")["cases"], ids=lambda case: case["id"])
def test_contains_bar_matches_truth_table(case: dict) -> None:
    query = BarQuery.model_validate(case["query"])
    assert query.contains_bar(datetime.fromisoformat(case["timestamp"])) is case["expected"]
