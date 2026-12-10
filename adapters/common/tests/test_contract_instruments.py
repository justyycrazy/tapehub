"""标的规则：与 gateway 的 instrument_rules.yaml 派生事实对照同一份夹具。"""

import pytest
from contract_fixtures import load
from pydantic import ValidationError

from tapehub_adapter_common.models import (
    _CN_OPTION_PRODUCTS,
    _CN_SECURITY_RULES,
    _FOREX_CURRENCIES,
    _STANDARD_INSTRUMENTS,
    CN_FUTURES_PRODUCTS,
    QuoteQuery,
)

FIXTURE = load("instrument_rules")


def test_futures_products_match_gateway() -> None:
    assert CN_FUTURES_PRODUCTS == FIXTURE["products"]


def test_option_products_match_gateway() -> None:
    assert _CN_OPTION_PRODUCTS == FIXTURE["option_products"]


def test_standard_combinations_match_gateway() -> None:
    standard = {
        f"{market}-{exchange}": sorted(assets)
        for (market, exchange), assets in _STANDARD_INSTRUMENTS.items()
    }
    assert standard == FIXTURE["standard"]


def test_security_rules_match_gateway() -> None:
    security = [
        {
            "prefix": prefix,
            "candidates": [
                {"exchange": exchange, "asset": asset} for exchange, asset in candidates
            ],
        }
        for prefix, candidates in _CN_SECURITY_RULES
    ]
    assert security == FIXTURE["security"]


def test_forex_currencies_match_gateway() -> None:
    assert sorted(_FOREX_CURRENCIES) == FIXTURE["currencies"]


@pytest.mark.parametrize(
    "case", FIXTURE["inputs"], ids=lambda case: f"{case['instrument']}/{case['asset']}"
)
def test_instrument_entry_matches_gateway(case: dict) -> None:
    try:
        query = QuoteQuery(
            operation="x",
            asset_type=case["asset"],
            instrument=case["instrument"],
            variant="x",
        )
    except ValidationError:
        actual: dict = {"accept": False, "code": None}
    else:
        actual = {"accept": True, "code": query.instrument.code}
    assert actual == {"accept": case["accept"], "code": case["code"]}
