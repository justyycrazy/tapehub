"""TapeHub 与 Python 适配器之间的版本化数据模型。"""

import re
from datetime import datetime, timedelta, timezone
from enum import StrEnum
from typing import ClassVar, cast

from pydantic import BaseModel, ConfigDict, field_validator, model_validator

from tapehub_adapter_common.zz_generated_models import (
    GeneratedBar,
    GeneratedHeartbeatFrame,
    GeneratedQuote,
)

CN_TIMEZONE = timezone(timedelta(hours=8), name="CST")
ADAPTER_PROTOCOL_VERSION = "adapter_v1"
_INSTRUMENT_RE = re.compile(
    r"^([A-Za-z][A-Za-z0-9]{0,7})-([A-Za-z][A-Za-z0-9]{0,15})-([A-Za-z0-9/][A-Za-z0-9/._-]{0,31})$"
)
_STANDARD_INSTRUMENTS = {
    ("CN", "SSE"): {"stock", "index", "etf", "etf-option"},
    ("CN", "SZSE"): {"stock", "index", "etf", "etf-option"},
    ("CN", "BSE"): {"stock", "index"},
    ("CN", "SHFE"): {"contract", "continuous", "weighted-index", "commodity-option"},
    ("CN", "INE"): {"contract", "continuous", "weighted-index", "commodity-option"},
    ("CN", "DCE"): {"contract", "continuous", "weighted-index", "commodity-option"},
    ("CN", "CZCE"): {"contract", "continuous", "weighted-index", "commodity-option"},
    ("CN", "GFEX"): {"contract", "continuous", "weighted-index", "commodity-option"},
    ("CN", "CFFEX"): {"contract", "continuous", "weighted-index", "index-option"},
    ("HK", "HKEX"): {"stock", "etf"},
    ("US", "NASDAQ"): {"stock", "etf"},
    ("US", "NYSE"): {"stock", "etf"},
    ("US", "CBOE"): {"stock", "etf"},
    ("GLOBAL", "OTC"): {"forex"},
    ("GLOBAL", "CRYPTO"): {"crypto"},
}
_MARKET_EXCHANGES: dict[str, set[str]] = {}
for _market, _exchange in _STANDARD_INSTRUMENTS:
    _MARKET_EXCHANGES.setdefault(_market, set()).add(_exchange)
_CN_SECURITY_RULES = (
    ("000", (("SZSE", "stock"), ("SSE", "index"))),
    ("001", (("SZSE", "stock"),)),
    ("002", (("SZSE", "stock"),)),
    ("003", (("SZSE", "stock"),)),
    ("159", (("SZSE", "etf"),)),
    ("399", (("SZSE", "index"),)),
    ("899", (("BSE", "index"),)),
    ("92", (("BSE", "stock"),)),
    ("3", (("SZSE", "stock"),)),
    ("4", (("BSE", "stock"),)),
    ("5", (("SSE", "etf"),)),
    ("6", (("SSE", "stock"),)),
    ("8", (("BSE", "stock"),)),
)
CN_FUTURES_PRODUCTS = {
    "AD": "SHFE",
    "AG": "SHFE",
    "AL": "SHFE",
    "AO": "SHFE",
    "AU": "SHFE",
    "BR": "SHFE",
    "BU": "SHFE",
    "CU": "SHFE",
    "FU": "SHFE",
    "HC": "SHFE",
    "NI": "SHFE",
    "OP": "SHFE",
    "PB": "SHFE",
    "RB": "SHFE",
    "RU": "SHFE",
    "SN": "SHFE",
    "SP": "SHFE",
    "SS": "SHFE",
    "WR": "SHFE",
    "ZN": "SHFE",
    "BC": "INE",
    "EC": "INE",
    "LU": "INE",
    "NR": "INE",
    "SC": "INE",
    "A": "DCE",
    "B": "DCE",
    "BB": "DCE",
    "BZ": "DCE",
    "C": "DCE",
    "CS": "DCE",
    "EB": "DCE",
    "EG": "DCE",
    "FB": "DCE",
    "I": "DCE",
    "J": "DCE",
    "JD": "DCE",
    "JM": "DCE",
    "L": "DCE",
    "LG": "DCE",
    "LH": "DCE",
    "M": "DCE",
    "P": "DCE",
    "PG": "DCE",
    "PP": "DCE",
    "RR": "DCE",
    "V": "DCE",
    "Y": "DCE",
    "AP": "CZCE",
    "CF": "CZCE",
    "CJ": "CZCE",
    "CY": "CZCE",
    "FG": "CZCE",
    "JR": "CZCE",
    "LR": "CZCE",
    "MA": "CZCE",
    "OI": "CZCE",
    "PF": "CZCE",
    "PK": "CZCE",
    "PL": "CZCE",
    "PM": "CZCE",
    "PR": "CZCE",
    "PX": "CZCE",
    "RI": "CZCE",
    "RM": "CZCE",
    "RS": "CZCE",
    "SA": "CZCE",
    "SF": "CZCE",
    "SH": "CZCE",
    "SM": "CZCE",
    "SO": "CZCE",
    "SR": "CZCE",
    "TA": "CZCE",
    "UR": "CZCE",
    "WH": "CZCE",
    "ZC": "CZCE",
    "LC": "GFEX",
    "LI": "GFEX",
    "PD": "GFEX",
    "PS": "GFEX",
    "PT": "GFEX",
    "SI": "GFEX",
    "IC": "CFFEX",
    "IF": "CFFEX",
    "IH": "CFFEX",
    "IM": "CFFEX",
    "T": "CFFEX",
    "TF": "CFFEX",
    "TL": "CFFEX",
    "TS": "CFFEX",
}
_CN_OPTION_PRODUCTS = {"IO": "CFFEX", "MO": "CFFEX", "HO": "CFFEX"}
_FOREX_CURRENCIES = {"CNY", "HKD", "USD", "EUR", "GBP", "AUD", "NZD", "JPY", "CAD", "CHF"}
_CN_SECURITY_RE = re.compile(r"^[0-9]{6}$")
_US_STOCK_RE = re.compile(r"^[A-Z]{1,5}(?:\.[A-Z])?$")
_CN_CONTRACT_RE = re.compile(r"^(?P<product>[A-Z]{1,2})[0-9]{2}(?P<month>0[1-9]|1[0-2])$")
_CN_CONTINUOUS_RE = re.compile(r"^[A-Z]{1,2}$")
_OPTION_SYMBOL_RE = re.compile(r"^(?P<product>[A-Z]{1,2})\d{4}[CP]\d+(?:\.\d+)?$")
_CN_ETF_OPTION_RES = {"SSE": re.compile(r"^1[0-9]{7}$"), "SZSE": re.compile(r"^9[0-9]{7}$")}
_CRYPTO_PAIR_RE = re.compile(r"^[A-Z0-9]+USD$")


class AssetType(StrEnum):
    ETF = "etf"
    INDEX = "index"
    STOCK = "stock"
    CONTRACT = "contract"
    CONTINUOUS = "continuous"
    WEIGHTED_INDEX = "weighted-index"
    COMMODITY_OPTION = "commodity-option"
    INDEX_OPTION = "index-option"
    ETF_OPTION = "etf-option"
    FOREX = "forex"
    CRYPTO = "crypto"


class Adjust(StrEnum):
    NONE = "none"
    QFQ = "qfq"
    HFQ = "hfq"


def _aware(value: datetime) -> datetime:
    if value.tzinfo is None or value.utcoffset() is None:
        raise ValueError("datetime must include a timezone offset")
    return value.astimezone(CN_TIMEZONE)


def _validate_symbol(asset_type: AssetType, instrument: "Instrument") -> None:
    if asset_type.value not in _STANDARD_INSTRUMENTS.get(
        (instrument.market, instrument.exchange), set()
    ):
        raise ValueError("asset_type does not apply to the instrument market/exchange")
    if asset_type is AssetType.FOREX:
        base, quote = instrument.symbol[:3], instrument.symbol[3:]
        if (
            len(instrument.symbol) != 6
            or base not in _FOREX_CURRENCIES
            or quote not in _FOREX_CURRENCIES
            or base == quote
        ):
            raise ValueError("forex symbol must contain two differing whitelisted currencies")
        return
    if asset_type is AssetType.CRYPTO:
        if len(instrument.symbol) <= 3 or not _CRYPTO_PAIR_RE.fullmatch(instrument.symbol):
            raise ValueError("crypto symbol must be a non-empty alphanumeric base followed by USD")
        return
    if asset_type in (AssetType.CONTRACT, AssetType.CONTINUOUS, AssetType.WEIGHTED_INDEX):
        pattern = _CN_CONTRACT_RE if asset_type is AssetType.CONTRACT else _CN_CONTINUOUS_RE
        matched = pattern.fullmatch(instrument.symbol)
        if matched is None:
            raise ValueError("invalid CN future symbol")
        product = (
            matched.group("product") if asset_type is AssetType.CONTRACT else instrument.symbol
        )
        if CN_FUTURES_PRODUCTS.get(product) != instrument.exchange:
            raise ValueError("CN future product does not belong to the instrument exchange")
        return
    if asset_type is AssetType.ETF_OPTION:
        if not _CN_ETF_OPTION_RES[instrument.exchange].fullmatch(instrument.symbol):
            raise ValueError("invalid ETF option symbol")
        return
    if asset_type in (AssetType.COMMODITY_OPTION, AssetType.INDEX_OPTION):
        matched = _OPTION_SYMBOL_RE.fullmatch(instrument.symbol)
        if matched is None:
            raise ValueError("option symbol must match {PRODUCT}{YYMM}{C|P}{STRIKE}")
        product = matched.group("product")
        exchange = _CN_OPTION_PRODUCTS.get(product) or CN_FUTURES_PRODUCTS.get(product)
        if exchange != instrument.exchange:
            raise ValueError("option product does not belong to the instrument exchange")
        return
    if instrument.market == "US" and not _US_STOCK_RE.fullmatch(instrument.symbol):
        raise ValueError("US security symbol does not match us_stock.pattern")
    if instrument.market == "HK" and (
        not instrument.symbol.isdigit() or len(instrument.symbol) > 5
    ):
        raise ValueError("HK security symbol must contain at most five digits")
    if instrument.market == "CN" and asset_type in (
        AssetType.STOCK,
        AssetType.INDEX,
        AssetType.ETF,
    ):
        if not _CN_SECURITY_RE.fullmatch(instrument.symbol):
            raise ValueError("CN security must have six digits")
        for prefix, candidates in _CN_SECURITY_RULES:
            if instrument.symbol.startswith(prefix):
                if (instrument.exchange, asset_type.value) not in candidates:
                    raise ValueError("CN security prefix does not match exchange/asset_type")
                return
        raise ValueError("unknown CN security prefix")


class Instrument(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(frozen=True, extra="forbid")

    market: str
    exchange: str
    symbol: str

    @model_validator(mode="before")
    @classmethod
    def parse_code(cls, value: object) -> object:
        if isinstance(value, str):
            matched = _INSTRUMENT_RE.fullmatch(value)
            if matched is None:
                raise ValueError("instrument must match {MARKET}-{EXCHANGE}-{SYMBOL}")
            return {
                key: item.upper()
                for key, item in zip(
                    ("market", "exchange", "symbol"), matched.groups(), strict=True
                )
            }
        if isinstance(value, dict):
            fields = cast(dict[str, object], value)
            return {
                key: item.upper() if isinstance(item, str) else item for key, item in fields.items()
            }
        return value

    @model_validator(mode="after")
    def validate_exchange(self) -> "Instrument":
        if self.exchange not in _MARKET_EXCHANGES.get(self.market, set()):
            raise ValueError("exchange is not valid for market")
        return self

    @classmethod
    def parse(cls, value: str) -> "Instrument":
        return cls.model_validate(value)

    @property
    def code(self) -> str:
        return f"{self.market}-{self.exchange}-{self.symbol}"


class BarQuery(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid")

    operation: str
    asset_type: AssetType
    instrument: Instrument
    interval: str
    start: datetime
    end: datetime
    adjust: Adjust
    variant: str

    @field_validator("start", "end")
    @classmethod
    def normalize_boundary(cls, value: datetime) -> datetime:
        return _aware(value)

    @model_validator(mode="after")
    def validate_query(self) -> "BarQuery":
        if not self.operation or not self.interval or not self.variant:
            raise ValueError("operation, interval and variant must not be empty")
        if self.start >= self.end:
            raise ValueError("start must be earlier than end")
        _validate_symbol(self.asset_type, self.instrument)
        return self

    def contains_bar(self, timestamp: datetime) -> bool:
        moment = timestamp
        if self.interval in ("P1D", "P1W", "P1M") and self.asset_type in (
            AssetType.STOCK,
            AssetType.INDEX,
            AssetType.ETF,
        ):
            local = moment.astimezone(CN_TIMEZONE)
            moment = datetime(local.year, local.month, local.day, tzinfo=CN_TIMEZONE)
        return self.start <= moment <= self.end


class QuoteQuery(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid")

    operation: str
    asset_type: AssetType
    instrument: Instrument
    variant: str

    @model_validator(mode="after")
    def validate_query(self) -> "QuoteQuery":
        if not self.operation or not self.variant:
            raise ValueError("operation and variant must not be empty")
        _validate_symbol(self.asset_type, self.instrument)
        return self


class Bar(GeneratedBar):
    @field_validator("timestamp")
    @classmethod
    def normalize_timestamp(cls, value: datetime) -> datetime:
        return _aware(value)


class BarsResult(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid")

    bars: list[Bar]
    source_time: datetime | None = None
    partial: bool = False

    @field_validator("source_time")
    @classmethod
    def normalize_source_time(cls, value: datetime | None) -> datetime | None:
        return _aware(value) if value is not None else None


class Quote(GeneratedQuote):
    @field_validator("timestamp")
    @classmethod
    def normalize_timestamp(cls, value: datetime) -> datetime:
        return _aware(value)


class QuoteResult(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid")

    quote: Quote


class StreamStatus(StrEnum):
    SUBSCRIBED = "subscribed"
    UPSTREAM_DISCONNECTED = "upstream_disconnected"
    RECYCLING = "recycling"
    SUBSCRIPTION_FAILED = "subscription_failed"
    # STREAM_CLOSED 只由缓冲溢出受控终止产生，网关映射公共 stream_closed 后不重连。
    STREAM_CLOSED = "stream_closed"


class StatusFrame(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid")

    status: StreamStatus


class QuoteFrame(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid")

    quote: Quote


class HeartbeatFrame(GeneratedHeartbeatFrame):
    @field_validator("ts")
    @classmethod
    def normalize_timestamp(cls, value: datetime) -> datetime:
        return _aware(value)
