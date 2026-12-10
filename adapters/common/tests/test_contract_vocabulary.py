"""词表与标的词法：与 gateway 的 Domain 注册表对照同一份夹具。"""

from contract_fixtures import load
from pydantic import ValidationError

from tapehub_adapter_common.models import Adjust, AssetType, Instrument

FIXTURE = load("vocabulary")


def normalize(value: str) -> str | None:
    try:
        return Instrument.parse(value).code
    except ValidationError:
        return None


def test_asset_types_match_gateway() -> None:
    assert sorted(item.value for item in AssetType) == FIXTURE["asset_types"]


def test_adjustments_match_gateway() -> None:
    assert sorted(item.value for item in Adjust) == FIXTURE["adjustments"]


def test_instrument_lexical_acceptance_matches_gateway() -> None:
    assert {value: normalize(value) for value in FIXTURE["instruments"]} == FIXTURE["instruments"]
