"""以 Go instrument_rules.yaml 派生 Probes 标的语义契约。"""

from __future__ import annotations

from pathlib import Path

import pytest
import yaml

from tapehub_probes.schema import (
    _CN_OPTION_PRODUCTS,
    _CN_SECURITY_RULES,
    _FOREX_CURRENCIES,
    _HK_MAX_DIGITS,
    _US_STOCK_RE,
    CN_FUTURES_PRODUCTS,
    STANDARD_INSTRUMENTS,
    InstrumentError,
    parse_instrument,
)

ROOT = Path(__file__).resolve().parents[2]
RULES = ROOT.parent / "gateway" / "configs" / "instrument_rules.yaml"


@pytest.fixture(scope="module")
def rules() -> dict:
    assert RULES.is_file(), f"缺少标的规则：{RULES}"
    return yaml.safe_load(RULES.read_text(encoding="utf-8"))


def combinations(rules: dict) -> dict[tuple[str, str], frozenset[str]]:
    result = {
        (entry["market"], entry["exchange"]): frozenset(entry["asset_types"])
        for entry in rules["standard_instruments"]
    }
    for name in ("forex", "crypto"):
        entry = rules[name]
        result[(entry["market"], entry["exchange"])] = frozenset({entry["asset_type"]})
    return result


def accept(code: str, asset_type: str) -> bool:
    try:
        parse_instrument(code, asset_type)
    except InstrumentError:
        return False
    return True


def test_standard_combinations_match_go_rules(rules: dict) -> None:
    assert combinations(rules) == STANDARD_INSTRUMENTS


def test_security_and_currency_shapes_match_go_rules(rules: dict) -> None:
    assert rules["us_stock"]["pattern"] == _US_STOCK_RE.pattern
    assert rules["hk_stock"]["max_digits"] == _HK_MAX_DIGITS
    assert frozenset(rules["forex"]["currencies"]) == _FOREX_CURRENCIES
    for code, asset_type in [
        ("US-NASDAQ-AAPL-EXTRA", "stock"),
        ("US-NASDAQ-12345", "stock"),
        ("US-NASDAQ-A/B", "stock"),
        ("HK-HKEX-ABC", "stock"),
        ("HK-HKEX-1.2.3", "stock"),
    ]:
        assert not accept(code, asset_type), code


def test_cn_security_rules_match_go_rules(rules: dict) -> None:
    expected = tuple(
        sorted(
            (
                (
                    prefix,
                    tuple(
                        (candidate["exchange"], candidate["asset_type"])
                        for candidate in rule["candidates"]
                    ),
                )
                for rule in rules["cn_security"]["rules"]
                for prefix in rule["prefixes"]
            ),
            key=lambda item: (-len(item[0]), item[0]),
        )
    )
    assert expected == _CN_SECURITY_RULES
    for rule in rules["cn_security"]["rules"]:
        for prefix in rule["prefixes"]:
            symbol = (prefix + "000000")[:6]
            for candidate in rule["candidates"]:
                code = f"CN-{candidate['exchange']}-{symbol}"
                assert accept(code, candidate["asset_type"]), code


def test_every_listed_derivative_product_matches_go_rules(rules: dict) -> None:
    assert rules["cn_futures"]["products"] == CN_FUTURES_PRODUCTS
    assert rules["cn_options"]["products"] == _CN_OPTION_PRODUCTS
    standard = combinations(rules)
    for product, exchange in rules["cn_futures"]["products"].items():
        for asset_type in standard[("CN", exchange)]:
            symbol = {
                "contract": f"{product}2701",
                "continuous": product,
                "weighted-index": product,
                "commodity-option": f"{product}2701C3500.5",
            }.get(asset_type)
            if symbol is not None:
                assert accept(f"CN-{exchange}-{symbol}", asset_type), (exchange, symbol, asset_type)
        other = next(item for item in set(CN_FUTURES_PRODUCTS.values()) if item != exchange)
        assert not accept(f"CN-{other}-{product}2701", "contract")
    for product, exchange in rules["cn_options"]["products"].items():
        assert accept(f"CN-{exchange}-{product}2701C3500.5", "index-option")


def test_remaining_standard_assets_have_representative_valid_symbols(rules: dict) -> None:
    for (market, exchange), assets in combinations(rules).items():
        for asset_type in assets:
            if market == "CN":
                continue
            symbol = {
                "stock": "AAPL" if market == "US" else "00700",
                "etf": "AAPL" if market == "US" else "00700",
                "forex": "AUDUSD",
                "crypto": "BTCUSD",
            }.get(asset_type)
            if symbol is not None:
                assert accept(f"{market}-{exchange}-{symbol}", asset_type)


def test_go_rejections_are_also_rejected(rules: dict) -> None:
    del rules
    rejected = [
        ("CN-SSE-000001", "stock"),
        ("CN-SHFE-CU2701", "stock"),
        ("CN-SHFE-CU2700", "contract"),
        ("CN-SHFE-CU2713", "contract"),
        ("CN-DCE-CU2701", "contract"),
        ("CN-CZCE-MA701", "contract"),
        ("CN-SSE-20000001", "etf-option"),
        ("CN-DCE-IO2701C3500", "index-option"),
        ("CN-DCE-IO2701C3500", "commodity-option"),
        ("CN-CSI-000300", "index"),
        ("US-AMEX-AAPL", "stock"),
        ("US-OTC-AAPL", "stock"),
        ("US-IEX-SPY", "etf"),
        ("GLOBAL-OTC-SGDUSD", "forex"),
        ("GLOBAL-OTC-USDUSD", "forex"),
        ("GLOBAL-CRYPTO-BTCUSDT", "crypto"),
        ("GLOBAL-OTC-AUDUSD", "crypto"),
    ]
    for code, asset_type in rejected:
        assert not accept(code, asset_type), (code, asset_type)
