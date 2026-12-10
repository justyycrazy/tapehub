"""schema 单元测试：严格校验、公共取值体系与探针文件级规则。"""

from __future__ import annotations

import datetime as dt
from typing import Any

import pytest
from pydantic import ValidationError

from support import merge, probe_document
from tapehub_probes.errors import format_validation_error
from tapehub_probes.schema import (
    _INTERVAL_LIMITS,
    ADJUSTS,
    BEIJING,
    CONTRACT_ASSET_TYPES,
    MARKET_EXCHANGES,
    PROBE_SCHEMA_VERSION,
    AdjustDiffSpec,
    HistoryDepthSpec,
    InstrumentError,
    LimitTruncationSpec,
    ProbeFile,
    TargetRef,
    parse_instrument,
    resolve_target,
    span_back,
    validate_interval,
)

TARGET = {
    "instrument": "CN-SSE-600602",
    "window": {"start": "2025-01-01", "end": "2025-12-31"},
}


def document(**overrides: Any) -> dict[str, Any]:
    return probe_document(**overrides)


# ---------------------------------------------------------------------------
# 基线与版本
# ---------------------------------------------------------------------------


def test_baseline_probe_document_is_valid() -> None:
    probe = ProbeFile.model_validate(document())
    assert probe.version == PROBE_SCHEMA_VERSION
    assert probe.pacing.max_calls == 500
    assert probe.chain is not None and probe.chain.page_limit == 500
    assert probe.connection_budget.max_instances == 64


def test_unsupported_version_is_rejected() -> None:
    with pytest.raises(ValidationError, match="unsupported probe file version"):
        ProbeFile.model_validate(document(version=2))


def test_probe_file_without_any_case_is_rejected() -> None:
    with pytest.raises(ValidationError, match="must define chain and/or raw"):
        ProbeFile.model_validate(document(chain=None))


def test_format_validation_error_lists_locations() -> None:
    with pytest.raises(ValidationError) as excinfo:
        ProbeFile.model_validate(document(pacing={"max_calls": 0}))
    text = format_validation_error(excinfo.value, "探针文件 x.yaml")
    assert "pacing.max_calls" in text
    assert "校验失败" in text


# ---------------------------------------------------------------------------
# extra="forbid"：未知字段在任何层级都立即拒绝
# ---------------------------------------------------------------------------


@pytest.mark.parametrize(
    "override",
    [
        {"unknown_top": 1},
        {"pacing": {"retries": 3}},
        {"targets": {"stock": {**TARGET, "note": "x"}}},
        {"chain": {"retry": True}},
        {"chain": {"stream": {"total_timeout_s": 5}}},
        {"chain": {"adjust_diff": {"targets": ["stock"], "window": TARGET["window"], "x": 1}}},
        {"chain": {"history_depth": {"targets": ["stock"], "earliest": "2000-01-01", "x": 1}}},
        {
            "chain": {
                "limit_truncation": {
                    "targets": ["stock"],
                    "interval": "P1D",
                    "max_range": "P1Y",
                    "x": 1,
                }
            }
        },
        {
            "chain": {
                "variant_consistency": {"targets": ["stock"], "window": TARGET["window"], "x": 1}
            }
        },
        {"chain": {"skip": [{"case": "a", "reason": "r", "x": 1}]}},
        {
            "raw": [
                {
                    "id": "r1",
                    "module": "m",
                    "call": [{"method": "f"}],
                    "expect": {"status": "ok", "min_rows": 1},
                    "x": 1,
                }
            ]
        },
        {
            "raw": [
                {
                    "id": "r1",
                    "module": "m",
                    "requires": {"extras": [], "env": [], "x": 1},
                    "call": [{"method": "f", "kwargs": {}}],
                    "expect": {"status": "ok", "min_rows": 1},
                }
            ]
        },
        {
            "connection": [
                {
                    "id": "c1",
                    "module": "m",
                    "client": {"attr": "C", "x": 1},
                    "first_call": {"method": "f"},
                    "close": {"method": "close"},
                    "x": 1,
                }
            ]
        },
        {"connection_budget": {"instances": 3}},
    ],
)
def test_unknown_fields_are_rejected_at_every_level(override: dict[str, Any]) -> None:
    with pytest.raises(ValidationError) as excinfo:
        ProbeFile.model_validate(document(**override))
    assert any(item["type"] == "extra_forbidden" for item in excinfo.value.errors())


# ---------------------------------------------------------------------------
# 公共取值体系：interval 与窗口跨度
# ---------------------------------------------------------------------------


@pytest.mark.parametrize(
    "code",
    [
        "PT1S",
        "PT1M",
        "PT5M",
        "PT15M",
        "PT30M",
        "PT60M",
        "PT1H",
        "PT2H",
        "PT4H",
        "PT8H",
        "PT24H",
        "P1D",
        "P7D",
        "P31D",
        "P1W",
        "P4W",
        "P1M",
    ],
)
def test_single_component_intervals_accepted(code: str) -> None:
    assert validate_interval(code) == code


@pytest.mark.parametrize(
    "code",
    [
        "P1Y",
        "PT90M",
        "PT25H",
        "PT0M",
        "P32D",
        "P0W",
        "P5W",
        "P2M",
        "P1DT1H",
        "",
        "p1d",
        "1D",
        "PT1M5S",
        "P1,5D",
    ],
)
def test_intervals_outside_public_contract_rejected(code: str) -> None:
    with pytest.raises(ValueError, match="interval"):
        validate_interval(code)


def test_interval_limits_are_inclusive_at_both_ends() -> None:
    templates = ["P{n}D", "P{n}W", "P{n}M", "PT{n}S", "PT{n}M", "PT{n}H"]
    for (_unit, limit), template in zip(_INTERVAL_LIMITS.values(), templates, strict=True):
        for number, accepted in ((1, True), (limit, True), (limit + 1, False), (0, False)):
            code = template.format(n=number)
            try:
                validate_interval(code)
            except ValueError:
                assert not accepted, code
            else:
                assert accepted, code


def test_pt1m_and_p1m_are_distinct_codes() -> None:
    spec = AdjustDiffSpec.model_validate(
        {"targets": ["stock"], "window": TARGET["window"], "intervals": ["PT1M", "P1M"]}
    )
    assert spec.intervals == ["PT1M", "P1M"]


@pytest.mark.parametrize("span", ["P1Y", "P9Y", "P16Y", "P40Y", "P1M", "P2W", "P10D", "P200Y"])
def test_window_span_accepts_year_component(span: str) -> None:
    spec = LimitTruncationSpec.model_validate(
        {"targets": ["stock"], "interval": "P1D", "max_range": span}
    )
    assert spec.max_range == span


@pytest.mark.parametrize("span", ["P0Y", "P201Y", "P1Y2M", "PT1H", "9Y", "P1.5Y", ""])
def test_window_span_rejects_invalid_form(span: str) -> None:
    with pytest.raises(ValidationError):
        LimitTruncationSpec.model_validate(
            {"targets": ["stock"], "interval": "P1D", "max_range": span}
        )


def test_span_back_uses_calendar_arithmetic_and_clamps_month_end() -> None:
    end = dt.datetime(2025, 12, 31, 23, 59, 59, 999999, tzinfo=BEIJING)
    assert span_back(end, "P9Y") == dt.datetime(2016, 12, 31, 23, 59, 59, 999999, tzinfo=BEIJING)
    assert span_back(end, "P10D") == end - dt.timedelta(days=10)
    assert span_back(end, "P1W") == end - dt.timedelta(weeks=1)
    march = dt.datetime(2025, 3, 31, tzinfo=BEIJING)
    assert span_back(march, "P1M") == dt.datetime(2025, 2, 28, tzinfo=BEIJING)
    with pytest.raises(ValueError):
        span_back(end, "P1Y2M")


# ---------------------------------------------------------------------------
# 标准 instrument
# ---------------------------------------------------------------------------


@pytest.mark.parametrize(
    "asset_type,instrument",
    [
        ("stock", "CN-SSE-600602"),
        ("stock", "cn-szse-000001"),
        ("stock", "CN-BSE-920000"),
        ("index", "CN-SSE-000001"),
        ("etf", "CN-SZSE-159915"),
        ("contract", "CN-SHFE-CU2706"),
        ("contract", "CN-CZCE-MA2701"),
        ("continuous", "CN-DCE-M"),
        ("weighted-index", "CN-CFFEX-IF"),
        ("commodity-option", "CN-SHFE-CU2701C102000"),
        ("commodity-option", "CN-GFEX-LC2701C93000"),
        ("index-option", "CN-CFFEX-IO2612C4000"),
        ("etf-option", "CN-SSE-10011427"),
        ("etf-option", "CN-SZSE-90008043"),
        ("forex", "GLOBAL-OTC-EURUSD"),
        ("forex", "GLOBAL-OTC-audusd"),
        ("crypto", "GLOBAL-CRYPTO-BTCUSD"),
        ("crypto", "GLOBAL-CRYPTO-1000SHIBUSD"),
        ("stock", "US-NYSE-GE"),
        ("stock", "HK-HKEX-00002"),
        (None, "GLOBAL-OTC-EUR/USD"),
    ],
)
def test_standard_instruments_accepted(asset_type: str | None, instrument: str) -> None:
    assert parse_instrument(instrument, asset_type).code == instrument.upper()


@pytest.mark.parametrize(
    "asset_type,instrument",
    [
        (None, "600000"),
        (None, "600000.SH"),
        (None, "sh600000"),
        (None, "CN-XXXX-600000"),
        (None, "XX-SSE-600000"),
        (None, "CN-SSE-600 000"),
        ("forex", "GLOBAL-OTC-EUR/USD"),
        ("forex", "GLOBAL-OTC-EURUS"),
        ("forex", "GLOBAL-OTC-USDUSD"),
        ("forex", "GLOBAL-OTC-XXXUSD"),
        ("crypto", "GLOBAL-CRYPTO-BTCUSDT"),
        ("crypto", "GLOBAL-CRYPTO-USD"),
        ("crypto", "GLOBAL-CRYPTO-btc/usd"),
        ("commodity-option", "CN-SSE-CU2701C102000"),
        ("commodity-option", "CN-SHFE-CU2701-C-102000"),
        ("commodity-option", "CN-SHFE-CU27C102000"),
        ("index-option", "CN-SSE-IO2612C4000"),
        ("etf-option", "CN-CFFEX-10011427"),
        ("contract", "CN-CZCE-MA701"),
        ("contract", "CN-CZCE-MA27"),
        ("stock", "CN-SSE-000001"),
        ("stock", "CN-SHFE-CU2701"),
        ("contract", "CN-SHFE-CU2713"),
        ("contract", "CN-DCE-CU2701"),
        ("stock", "US-AMEX-AAPL"),
        ("stock", "CN-CSI-000300"),
        ("etf-option", "CN-SSE-20000001"),
        ("forex", "GLOBAL-OTC-SGDUSD"),
    ],
)
def test_non_standard_instruments_rejected(asset_type: str | None, instrument: str) -> None:
    with pytest.raises(InstrumentError):
        parse_instrument(instrument, asset_type)


def test_market_exchange_vocabulary_matches_public_contract() -> None:
    assert MARKET_EXCHANGES["CN"] == {
        "SSE",
        "SZSE",
        "BSE",
        "SHFE",
        "DCE",
        "CZCE",
        "INE",
        "GFEX",
        "CFFEX",
    }
    assert MARKET_EXCHANGES["US"] == {"NYSE", "NASDAQ", "CBOE"}
    assert MARKET_EXCHANGES["GLOBAL"] == {"OTC", "CRYPTO"}
    assert set(ADJUSTS) == {"none", "qfq", "hfq"}
    assert {"contract", "commodity-option", "index-option", "etf-option"} == CONTRACT_ASSET_TYPES


# ---------------------------------------------------------------------------
# 目标键
# ---------------------------------------------------------------------------


@pytest.mark.parametrize(
    "key,instrument",
    [
        ("stock", "CN-SSE-600602"),
        ("stock@CN", "CN-SZSE-000001"),
        ("stock@CN-SZSE", "CN-SZSE-000001"),
        ("index@CN-BSE", "CN-BSE-899050"),
        ("weighted-index@CN-CFFEX", "CN-CFFEX-IF"),
        ("commodity-option@CN-GFEX", "CN-GFEX-LC2701C93000"),
        ("forex", "GLOBAL-OTC-EURUSD"),
        ("etf-option@CN-SSE", "CN-SSE-10011427"),
    ],
)
def test_target_key_forms_accepted(key: str, instrument: str) -> None:
    probe = ProbeFile.model_validate(
        document(targets={"stock": None, key: {**TARGET, "instrument": instrument}})
    )
    assert list(probe.targets) == [key]


@pytest.mark.parametrize(
    "key,instrument",
    [
        ("Stock", "CN-SSE-600602"),
        ("stock@", "CN-SSE-600602"),
        ("stock@CN-", "CN-SSE-600602"),
        ("stock@cn", "CN-SSE-600602"),
        ("stock@CN-SZSE-EXTRA", "CN-SZSE-000001"),
        ("option", "CN-SSE-600602"),
        ("stock@XX", "CN-SSE-600602"),
        ("stock@CN-XX", "CN-SSE-600602"),
        ("stock@CN-SZSE", "CN-SSE-600602"),
        ("stock@CN", "HK-HKEX-00002"),
        ("stock", "600000"),
        ("forex", "GLOBAL-OTC-EUR/USD"),
    ],
)
def test_invalid_target_keys_rejected(key: str, instrument: str) -> None:
    with pytest.raises(ValidationError):
        ProbeFile.model_validate(
            document(targets={"stock": None, key: {**TARGET, "instrument": instrument}})
        )


def test_bare_key_shadowed_by_same_market_qualified_key_rejected() -> None:
    with pytest.raises(ValidationError, match="shadowed"):
        ProbeFile.model_validate(
            document(
                targets={
                    "stock": TARGET,
                    "stock@CN": {"instrument": "CN-SZSE-000001", "window": TARGET["window"]},
                }
            )
        )


def test_bare_key_with_qualified_keys_for_other_markets_is_valid() -> None:
    probe = ProbeFile.model_validate(
        document(
            targets={
                "stock": TARGET,
                "stock@HK": {"instrument": "HK-HKEX-00002", "window": TARGET["window"]},
            }
        )
    )
    assert set(probe.targets) == {"stock", "stock@HK"}


def test_window_must_be_ordered_and_bare_dates_only() -> None:
    with pytest.raises(ValidationError, match="earlier"):
        ProbeFile.model_validate(
            document(
                targets={
                    "stock": {**TARGET, "window": {"start": "2025-12-31", "end": "2025-01-01"}}
                }
            )
        )
    with pytest.raises(ValidationError):
        ProbeFile.model_validate(
            document(
                targets={
                    "stock": {
                        **TARGET,
                        "window": {"start": "2025-01-01T00:00:00+08:00", "end": "2025-12-31"},
                    }
                }
            )
        )


@pytest.mark.parametrize("asset", ["contract", "commodity-option", "index-option", "etf-option"])
def test_expires_allowed_only_for_contract_like_targets(asset: str) -> None:
    instrument = {
        "contract": "CN-SHFE-CU2706",
        "commodity-option": "CN-SHFE-CU2701C102000",
        "index-option": "CN-CFFEX-IO2612C4000",
        "etf-option": "CN-SSE-10011427",
    }[asset]
    probe = ProbeFile.model_validate(
        document(targets={asset: {**TARGET, "instrument": instrument, "expires": "2026-12-31"}})
    )
    assert probe.targets[asset].expires == dt.date(2026, 12, 31)
    with pytest.raises(ValidationError, match="expires only applies"):
        ProbeFile.model_validate(document(targets={"stock": {**TARGET, "expires": "2026-12-31"}}))


def test_required_fields_must_be_public_bar_fields() -> None:
    ProbeFile.model_validate(document())
    with pytest.raises(ValidationError):
        ProbeFile.model_validate(
            document(targets={"stock": {**TARGET, "required_fields": ["closee"]}})
        )
    with pytest.raises(ValidationError):
        ProbeFile.model_validate(
            document(
                targets={
                    "stock": {
                        **TARGET,
                        "window": {"start": "2025-01-01", "end": "2025-12-31"},
                        "min_bars": -1,
                    }
                }
            )
        )


# ---------------------------------------------------------------------------
# 分析探针的文件级规则
# ---------------------------------------------------------------------------


def history(**overrides: Any) -> dict[str, Any]:
    return merge({"targets": ["stock"], "earliest": "2000-01-01"}, overrides)


def test_latency_validates_dimensions_and_repeat() -> None:
    probe = ProbeFile.model_validate(
        document(
            chain={
                "latency": {
                    "targets": ["stock"],
                    "data_type": "bars",
                    "interval": "P1D",
                    "repeat": 8,
                }
            }
        )
    )
    assert probe.chain is not None and probe.chain.latency is not None
    assert probe.chain.latency.repeat == 8 and probe.chain.latency.adjust is None

    invalid = [
        {"targets": ["stock"]},
        {"targets": ["stock"], "data_type": "quotes", "interval": "P1D"},
        {"targets": ["stock"], "data_type": "quotes", "adjust": "none"},
        {"targets": ["stock"], "interval": "P1D", "repeat": 0},
        {"targets": ["stock"], "interval": "P1D", "repeat": 101},
    ]
    for config in invalid:
        with pytest.raises(ValidationError):
            ProbeFile.model_validate(document(chain={"latency": config}))


def test_history_depth_rejects_contract_like_targets() -> None:
    ProbeFile.model_validate(document(chain={"history_depth": history()}))
    with pytest.raises(ValidationError, match="do not carry"):
        ProbeFile.model_validate(
            document(
                targets={"contract": {**TARGET, "instrument": "CN-SHFE-CU2706"}},
                chain={"history_depth": history(targets=["contract"])},
            )
        )


def test_analysis_targets_must_resolve_to_a_declared_target() -> None:
    unresolved = {
        "adjust_diff": {"targets": ["etf"], "window": TARGET["window"]},
        "history_depth": history(targets=["etf"]),
        "limit_truncation": {"targets": ["etf"], "interval": "P1D", "max_range": "P1Y"},
        "variant_consistency": {"targets": ["etf"], "window": TARGET["window"]},
        "latency": {"targets": ["etf"], "interval": "P1D"},
    }
    for name, config in unresolved.items():
        with pytest.raises(ValidationError, match="do not resolve"):
            ProbeFile.model_validate(document(chain={name: config}))
    with pytest.raises(ValidationError, match="do not resolve"):
        ProbeFile.model_validate(
            document(
                targets={
                    "stock": None,
                    "stock@HK": {"instrument": "HK-HKEX-00002", "window": TARGET["window"]},
                },
                chain={"adjust_diff": {"targets": ["stock@CN"], "window": TARGET["window"]}},
            )
        )


def test_adjust_diff_pairs_fields_and_limits() -> None:
    with pytest.raises(ValidationError, match="compares an adjust with itself"):
        AdjustDiffSpec.model_validate(
            {"targets": ["stock"], "window": TARGET["window"], "pairs": [["qfq", "qfq"]]}
        )
    with pytest.raises(ValidationError):
        AdjustDiffSpec.model_validate(
            {"targets": ["stock"], "window": TARGET["window"], "fields": ["settle"]}
        )
    with pytest.raises(ValidationError, match="duplicates"):
        AdjustDiffSpec.model_validate(
            {"targets": ["stock"], "window": TARGET["window"], "intervals": ["P1D", "P1D"]}
        )
    with pytest.raises(ValidationError):
        HistoryDepthSpec.model_validate(history(era_step_years=0))
    with pytest.raises(ValidationError):
        HistoryDepthSpec.model_validate(history(snap="week"))
    with pytest.raises(ValidationError):
        HistoryDepthSpec.model_validate(history(max_calls=201))


def test_resolve_target_prefers_qualified_key_and_validates_market_on_fallback() -> None:
    targets = ProbeFile.model_validate(
        document(
            targets={
                "stock": TARGET,
                "stock@HK": {"instrument": "HK-HKEX-00002", "window": TARGET["window"]},
            }
        )
    ).targets
    assert resolve_target(targets, TargetRef.model_validate("stock"))[0] == "stock"
    assert resolve_target(targets, TargetRef.model_validate("stock@HK"))[0] == "stock@HK"
    assert resolve_target(targets, TargetRef.model_validate("stock@US")) is None
    assert resolve_target(targets, TargetRef.model_validate("stock@HK-HKEX")) is None
    assert resolve_target(targets, TargetRef.model_validate("stock@CN"))[0] == "stock"


# ---------------------------------------------------------------------------
# skip 与本地 case
# ---------------------------------------------------------------------------


def raw_case(**overrides: Any) -> dict[str, Any]:
    base: dict[str, Any] = {
        "id": "raw-1",
        "module": "some_sdk",
        "call": [{"module_func": "fetch", "kwargs": {"symbol": "x"}}],
        "expect": {"status": "ok", "min_rows": 1},
    }
    return merge(base, overrides)


def connection_case(**overrides: Any) -> dict[str, Any]:
    base: dict[str, Any] = {
        "id": "conn-1",
        "module": "some_sdk",
        "client": {"attr": "Client", "kwargs": {}},
        "first_call": {"method": "fetch", "kwargs": {}},
        "close": {"method": "close"},
        "rounds": 1,
        "concurrent": 1,
    }
    return merge(base, overrides)


def test_skip_requires_reason_and_unique_case() -> None:
    ProbeFile.model_validate(
        document(chain={"skip": [{"case": "stock-P1D-none-demo", "reason": "已知缺口"}]})
    )
    with pytest.raises(ValidationError):
        ProbeFile.model_validate(document(chain={"skip": [{"case": "a", "reason": "   "}]}))
    with pytest.raises(ValidationError, match="duplicate skip"):
        ProbeFile.model_validate(
            document(chain={"skip": [{"case": "a", "reason": "x"}, {"case": "a", "reason": "y"}]})
        )
    with pytest.raises(ValidationError, match="raw/connection"):
        ProbeFile.model_validate(
            document(
                chain={"skip": [{"case": "raw-1", "reason": "x"}]},
                raw=[raw_case()],
            )
        )


def test_skip_case_id_allows_exchange_qualified_target() -> None:
    probe = ProbeFile.model_validate(
        document(chain={"skip": [{"case": "stock@CN-BSE-P1D-none-sina", "reason": "映射层拒绝"}]})
    )
    assert probe.chain is not None and probe.chain.skip[0].case == "stock@CN-BSE-P1D-none-sina"


def test_local_case_ids_are_unique_and_namespaced() -> None:
    with pytest.raises(ValidationError, match="duplicate local case id"):
        ProbeFile.model_validate(document(raw=[raw_case(), raw_case()]))
    with pytest.raises(ValidationError, match="duplicate local case id"):
        ProbeFile.model_validate(
            document(raw=[raw_case()], connection=[connection_case(id="raw-1")])
        )
    with pytest.raises(ValidationError):
        ProbeFile.model_validate(document(raw=[raw_case(id="1bad")]))
    with pytest.raises(ValidationError):
        ProbeFile.model_validate(document(raw=[raw_case(id="bad id")]))


def test_raw_case_with_client_must_declare_close() -> None:
    client = {"attr": "Client", "kwargs": {}}
    ProbeFile.model_validate(document(raw=[raw_case(client=client, close={"method": "close"})]))
    with pytest.raises(ValidationError, match="must declare close"):
        ProbeFile.model_validate(document(raw=[raw_case(client=client)]))
    with pytest.raises(ValidationError, match="close requires client"):
        ProbeFile.model_validate(document(raw=[raw_case(close={"method": "close"})]))
    with pytest.raises(ValidationError, match="without target"):
        ProbeFile.model_validate(
            document(raw=[raw_case(client=client, close={"method": "close", "target": "client"})])
        )


def test_call_spec_rules() -> None:
    with pytest.raises(ValidationError, match="exactly one"):
        ProbeFile.model_validate(
            document(raw=[raw_case(call=[{"method": "f", "module_func": "g"}])])
        )
    with pytest.raises(ValidationError, match="exactly one"):
        ProbeFile.model_validate(document(raw=[raw_case(call=[{"kwargs": {}}])]))
    with pytest.raises(ValidationError):
        ProbeFile.model_validate(
            document(raw=[raw_case(call=[{"target": "client", "module_func": "f"}])])
        )
    with pytest.raises(ValidationError, match="plain attribute path"):
        ProbeFile.model_validate(document(raw=[raw_case(call=[{"method": "__class__"}])]))
    with pytest.raises(ValidationError, match="plain attribute path"):
        ProbeFile.model_validate(
            document(raw=[raw_case(call=[{"module_func": "a.b.__globals__"}])])
        )
    with pytest.raises(ValidationError, match="must start with module_func"):
        ProbeFile.model_validate(document(raw=[raw_case(call=[{"method": "quotes.get"}])]))
    with pytest.raises(ValidationError, match="requires a raw case client"):
        ProbeFile.model_validate(
            document(
                raw=[
                    raw_case(
                        call=[
                            {"module_func": "fetch"},
                            {"method": "quotes.get", "target": "client"},
                        ]
                    )
                ]
            )
        )
    ProbeFile.model_validate(
        document(raw=[raw_case(call=[{"module_func": "fetch"}, {"method": "quotes.get"}])])
    )
    ProbeFile.model_validate(
        document(raw=[raw_case(call=[{"module_func": "fetch", "target": "result"}])])
    )


def test_connection_case_rules() -> None:
    ProbeFile.model_validate(document(connection=[connection_case()]))
    with pytest.raises(ValidationError, match="not module_func"):
        ProbeFile.model_validate(
            document(connection=[connection_case(first_call={"method": None, "module_func": "f"})])
        )
    with pytest.raises(ValidationError, match="implicit"):
        ProbeFile.model_validate(
            document(connection=[connection_case(close={"method": "close", "target": "client"})])
        )
    for bad in ({"rounds": 0}, {"rounds": 11}, {"concurrent": 0}, {"concurrent": 9}):
        with pytest.raises(ValidationError):
            ProbeFile.model_validate(document(connection=[connection_case(**bad)]))


def test_local_requirements_use_probe_namespace() -> None:
    requires = {"extras": ["some_sdk", "pkg.sub"], "env": ["TAPEHUB_PROBES_SOME_SDK_TOKEN"]}
    ProbeFile.model_validate(document(raw=[raw_case(requires=requires)]))
    for bad in (
        {"env": ["TAPEHUB_SOME_SDK_TOKEN"]},
        {"env": ["HOME"]},
        {"extras": ["some-sdk"]},
        {"extras": ["1abc"]},
    ):
        with pytest.raises(ValidationError):
            ProbeFile.model_validate(document(raw=[raw_case(requires=bad)]))


def test_pacing_and_limits_are_bounded() -> None:
    for bad in ({"call_interval_s": 0}, {"timeout_s": 0}, {"max_calls": 0}, {"max_calls": 100001}):
        with pytest.raises(ValidationError):
            ProbeFile.model_validate(document(pacing=bad))
    with pytest.raises(ValidationError):
        ProbeFile.model_validate(document(raw=[raw_case(call=[{"method": "f"}] * 21)]))
    with pytest.raises(ValidationError):
        ProbeFile.model_validate(
            document(connection=[connection_case()], connection_budget={"max_instances": 0})
        )


def test_assert_alias_defaults_to_true() -> None:
    probe = ProbeFile.model_validate(
        document(raw=[raw_case(), raw_case(id="raw-2", **{"assert": False})])
    )
    assert [case.assert_ for case in probe.raw] == [True, False]
