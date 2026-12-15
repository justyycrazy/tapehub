"""探针文件 schema 与公共契约取值（pydantic v2）。

规范化约束：

- 所有模型 ``extra="forbid"``：未知键一律拒绝，防止拼写错误静默失效；
- 取值只复用 TapeHub 公共 API 契约（gateway 的 ``contracts/public_v1``）中的标准
  词汇：asset_type、adjust、exchange、标准 instrument 与单分量 ISO 8601
  interval。本模块不 import TapeHub 或 adapter 源码，词汇表按公开契约
  在本项目中独立声明；
- 本模块只做静态校验：不检查环境、不导入可选 SDK、不发起任何网络访问。

探针文件格式版本见 ``PROBE_SCHEMA_VERSION``；不兼容变更必须升版本。
"""

from __future__ import annotations

import calendar
import re
from collections.abc import Mapping
from dataclasses import dataclass
from datetime import date, datetime, timedelta, timezone
from enum import StrEnum
from typing import Annotated, ClassVar, Literal

from pydantic import (
    AfterValidator,
    BaseModel,
    BeforeValidator,
    ConfigDict,
    Field,
    ValidationInfo,
    field_validator,
    model_validator,
)

PROBE_SCHEMA_VERSION = 1

# 探针工具及全部证据的时间口径：北京时间（+08:00）
BEIJING = timezone(timedelta(hours=8))

ASSET_TYPES = frozenset(
    {
        "stock",
        "index",
        "etf",
        "contract",
        "continuous",
        "weighted-index",
        "commodity-option",
        "index-option",
        "etf-option",
        "forex",
        "crypto",
    }
)
AssetType = Literal[
    "stock",
    "index",
    "etf",
    "contract",
    "continuous",
    "weighted-index",
    "commodity-option",
    "index-option",
    "etf-option",
    "forex",
    "crypto",
]
Adjust = Literal["none", "qfq", "hfq"]
ADJUSTS: tuple[Adjust, ...] = ("none", "qfq", "hfq")
DataType = Literal["bars", "quotes"]
Delivery = Literal["rest", "sse"]

# 有时间期限的合约级资产：不承载资产类历史深度，targets 可声明 expires
CONTRACT_ASSET_TYPES = frozenset({"contract", "commodity-option", "index-option", "etf-option"})

BAR_FIELDS: tuple[str, ...] = ("open", "high", "low", "close", "volume", "amount")
BarField = Literal["open", "high", "low", "close", "volume", "amount"]
# 公共 Quote 契约的全部字段（public_v1 实时快照）：SSE quote 帧与快照同构
QUOTE_FIELDS: tuple[str, ...] = (
    "timestamp",
    "last_price",
    "bid_price1",
    "bid_volume1",
    "bid_price2",
    "bid_volume2",
    "bid_price3",
    "bid_volume3",
    "bid_price4",
    "bid_volume4",
    "bid_price5",
    "bid_volume5",
    "ask_price1",
    "ask_volume1",
    "ask_price2",
    "ask_volume2",
    "ask_price3",
    "ask_volume3",
    "ask_price4",
    "ask_volume4",
    "ask_price5",
    "ask_volume5",
    "volume",
    "amount",
    "extensions",
)
# 可用价格三要素：全部为 null 视为快照无可用价格
QUOTE_PRICE_FIELDS: tuple[str, ...] = ("last_price", "bid_price1", "ask_price1")

# 本地 raw/connection 凭据的变量命名空间：与 TapeHub 部署凭据（TAPEHUB_*）隔离，
# 防止探针进程误读网关或 adapter 的部署凭据
LOCAL_ENV_PREFIX = "TAPEHUB_PROBES_"
_LOCAL_ENV_RE = re.compile(r"^TAPEHUB_PROBES_[A-Z0-9_]{1,80}$")
_LOCAL_EXTRA_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*$")

PROVIDER_NAME_RE = re.compile(r"^[a-z][a-z0-9]*(-[a-z0-9]+)*$")
# 本地（raw / connection）case id：普通标识符，作为独立命名空间与 chain 区分
CASE_ID_RE = re.compile(r"^[A-Za-z][A-Za-z0-9._-]*$")
# chain case id：目标键可带 ``@MARKET-EXCHANGE`` 限定段，因此允许 ``@``
CHAIN_CASE_ID_RE = re.compile(r"^[A-Za-z][A-Za-z0-9._@-]*$")

STANDARD_INSTRUMENTS: dict[tuple[str, str], frozenset[str]] = {
    ("CN", "SSE"): frozenset({"stock", "index", "etf", "etf-option"}),
    ("CN", "SZSE"): frozenset({"stock", "index", "etf", "etf-option"}),
    ("CN", "BSE"): frozenset({"stock", "index"}),
    ("CN", "SHFE"): frozenset({"contract", "continuous", "weighted-index", "commodity-option"}),
    ("CN", "INE"): frozenset({"contract", "continuous", "weighted-index", "commodity-option"}),
    ("CN", "DCE"): frozenset({"contract", "continuous", "weighted-index", "commodity-option"}),
    ("CN", "CZCE"): frozenset({"contract", "continuous", "weighted-index", "commodity-option"}),
    ("CN", "GFEX"): frozenset({"contract", "continuous", "weighted-index", "commodity-option"}),
    ("CN", "CFFEX"): frozenset({"contract", "continuous", "weighted-index", "index-option"}),
    ("HK", "HKEX"): frozenset({"stock", "etf"}),
    ("US", "NASDAQ"): frozenset({"stock", "etf"}),
    ("US", "NYSE"): frozenset({"stock", "etf"}),
    ("US", "CBOE"): frozenset({"stock", "etf"}),
    ("GLOBAL", "OTC"): frozenset({"forex"}),
    ("GLOBAL", "CRYPTO"): frozenset({"crypto"}),
}
MARKET_EXCHANGES: dict[str, frozenset[str]] = {}
for _market, _exchange in STANDARD_INSTRUMENTS:
    MARKET_EXCHANGES[_market] = MARKET_EXCHANGES.get(_market, frozenset()) | {_exchange}
OPTION_EXCHANGES: dict[str, frozenset[str]] = {
    asset: frozenset(
        exchange
        for market, exchange in STANDARD_INSTRUMENTS
        if market == "CN" and asset in STANDARD_INSTRUMENTS[(market, exchange)]
    )
    for asset in ("commodity-option", "index-option", "etf-option")
}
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
_FOREX_CURRENCIES = frozenset(
    {"CNY", "HKD", "USD", "EUR", "GBP", "AUD", "NZD", "JPY", "CAD", "CHF"}
)
_INSTRUMENT_RE = re.compile(
    r"^([A-Za-z][A-Za-z0-9]{0,7})-([A-Za-z][A-Za-z0-9]{0,15})-([A-Za-z0-9/][A-Za-z0-9/._-]{0,31})$"
)
_CN_SECURITY_RE = re.compile(r"^[0-9]{6}$")
_US_STOCK_RE = re.compile(r"^[A-Z]{1,5}(?:\.[A-Z])?$")
_HK_MAX_DIGITS = 5
_CN_CONTRACT_RE = re.compile(r"^(?P<product>[A-Z]{1,2})[0-9]{2}(?P<month>0[1-9]|1[0-2])$")
_CN_CONTINUOUS_RE = re.compile(r"^[A-Z]{1,2}$")
_OPTION_SYMBOL_RE = re.compile(r"^(?P<product>[A-Z]{1,2})[0-9]{4}[CP][0-9]+(?:\.[0-9]+)?$")
_CN_ETF_OPTION_RES = {"SSE": re.compile(r"^1[0-9]{7}$"), "SZSE": re.compile(r"^9[0-9]{7}$")}
_CRYPTO_PAIR_RE = re.compile(r"^[A-Z0-9]+USD$")


class CaseVerdict(StrEnum):
    """探针判定：统一五种结论，语义见 docs/probes.md。"""

    CONFIRMED = "confirmed"
    FAILED = "failed"
    SUSPECT = "suspect"
    SKIPPED = "skipped"
    OBSERVE = "observe"


class CaseKind(StrEnum):
    """探针类型：前八种走公共链路（chain），后两种是本地 SDK 实验。"""

    AVAILABILITY = "availability"
    QUOTE = "quote_availability"
    STREAM = "stream_availability"
    ADJUST_DIFF = "adjust_diff"
    HISTORY_DEPTH = "history_depth"
    LIMIT_TRUNCATION = "limit_truncation"
    VARIANT_CONSISTENCY = "variant_consistency"
    LATENCY = "latency"
    RAW = "raw"
    CONNECTION = "connection"


CHAIN_KINDS: frozenset[str] = frozenset(
    kind.value for kind in CaseKind if kind not in (CaseKind.RAW, CaseKind.CONNECTION)
)


class InstrumentError(ValueError):
    """标准 instrument 不符合公共契约。"""


@dataclass(frozen=True, slots=True)
class Instrument:
    """标准代码 ``{MARKET}-{EXCHANGE}-{SYMBOL}``（统一大写）。"""

    market: str
    exchange: str
    symbol: str

    @property
    def code(self) -> str:
        return f"{self.market}-{self.exchange}-{self.symbol}"


def parse_instrument(value: str, asset_type: str | None = None) -> Instrument:
    """按公共标准码组合及各资产专属约束校验并统一大写。"""
    match = _INSTRUMENT_RE.fullmatch(value)
    if match is None:
        raise InstrumentError(
            f"invalid instrument {value!r}: expected {{MARKET}}-{{EXCHANGE}}-{{SYMBOL}}"
        )
    instrument = Instrument(match[1].upper(), match[2].upper(), match[3].upper())
    if instrument.exchange not in MARKET_EXCHANGES.get(instrument.market, frozenset()):
        raise InstrumentError(
            f"invalid instrument {value!r}: exchange {instrument.exchange} is not valid "
            + f"for market {instrument.market}"
        )
    if asset_type is None:
        return instrument
    if asset_type not in STANDARD_INSTRUMENTS.get(
        (instrument.market, instrument.exchange), frozenset()
    ):
        raise InstrumentError(
            f"invalid instrument {value!r}: asset type {asset_type} does not apply to "
            + f"{instrument.market}-{instrument.exchange}"
        )
    if asset_type in ("forex", "crypto"):
        _validate_pair(asset_type, value, instrument.symbol)
    elif asset_type in ("contract", "continuous", "weighted-index"):
        _validate_cn_future(instrument, asset_type)
    elif asset_type == "etf-option":
        pattern = _CN_ETF_OPTION_RES[instrument.exchange]
        if not pattern.fullmatch(instrument.symbol):
            raise InstrumentError(f"invalid instrument {value!r}: invalid ETF option symbol")
    elif asset_type in ("commodity-option", "index-option"):
        _validate_cn_option(instrument, value)
    elif instrument.market == "US" and not _US_STOCK_RE.fullmatch(instrument.symbol):
        raise InstrumentError(f"invalid instrument {value!r}: invalid US security symbol")
    elif instrument.market == "HK" and (
        not instrument.symbol.isdigit() or len(instrument.symbol) > _HK_MAX_DIGITS
    ):
        raise InstrumentError(f"invalid instrument {value!r}: invalid HK security symbol")
    elif instrument.market == "CN" and asset_type in ("stock", "index", "etf"):
        _validate_cn_security(instrument, asset_type, value)
    return instrument


def _validate_cn_security(instrument: Instrument, asset_type: str, value: str) -> None:
    if not _CN_SECURITY_RE.fullmatch(instrument.symbol):
        raise InstrumentError(f"invalid instrument {value!r}: CN security must have six digits")
    for prefix, candidates in _CN_SECURITY_RULES:
        if instrument.symbol.startswith(prefix):
            if (instrument.exchange, asset_type) in candidates:
                return
            raise InstrumentError(
                f"invalid instrument {value!r}: symbol does not match "
                + f"{instrument.exchange}/{asset_type}"
            )
    raise InstrumentError(f"invalid instrument {value!r}: unknown CN security prefix")


def _validate_cn_future(instrument: Instrument, asset_type: str) -> None:
    if instrument.market != "CN":
        raise InstrumentError("CN futures must use the CN market")
    if asset_type == "contract":
        matched = _CN_CONTRACT_RE.fullmatch(instrument.symbol)
    else:
        matched = _CN_CONTINUOUS_RE.fullmatch(instrument.symbol)
    if matched is None:
        raise InstrumentError(f"invalid CN future symbol {instrument.symbol!r}")
    product = matched.group("product") if asset_type == "contract" else instrument.symbol
    exchange = CN_FUTURES_PRODUCTS.get(product)
    if exchange is None or exchange != instrument.exchange:
        raise InstrumentError(
            f"invalid CN future product/exchange: {instrument.symbol!r}/{instrument.exchange}"
        )


def _validate_cn_option(instrument: Instrument, value: str) -> None:
    matched = _OPTION_SYMBOL_RE.fullmatch(instrument.symbol)
    if matched is None:
        raise InstrumentError(
            f"invalid instrument {value!r}: option symbol must match "
            + "{PRODUCT}{YYMM}{C|P}{STRIKE}"
        )
    product = matched.group("product")
    exchange = _CN_OPTION_PRODUCTS.get(product) or CN_FUTURES_PRODUCTS.get(product)
    if exchange != instrument.exchange:
        raise InstrumentError(
            f"invalid instrument {value!r}: option product {product} does not belong to "
            + f"{instrument.exchange}"
        )


def _validate_pair(asset_type: str, value: str, symbol: str) -> None:
    if asset_type == "forex":
        base, quote = symbol[:3], symbol[3:]
        if (
            len(symbol) != 6
            or base not in _FOREX_CURRENCIES
            or quote not in _FOREX_CURRENCIES
            or base == quote
        ):
            raise InstrumentError(
                f"invalid instrument {value!r}: forex symbol must be two differing "
                + "three-letter currencies from the whitelist (no '/' allowed)"
            )
        return
    if len(symbol) <= len("USD") or not _CRYPTO_PAIR_RE.fullmatch(symbol):
        raise InstrumentError(
            f"invalid instrument {value!r}: crypto symbol must be a non-empty alphanumeric "
            + "base followed by USD"
        )


# 单分量 ISO 8601 Duration：各分量上限与公共契约一致（项目最大月线）
_INTERVAL_RE = re.compile(
    r"^P(?:([0-9]+)D|([0-9]+)W|([0-9]+)M)$|^PT(?:([0-9]+)S|([0-9]+)M|([0-9]+)H)$"
)
_INTERVAL_LIMITS = {
    1: ("D", 31),
    2: ("W", 4),
    3: ("M", 1),
    4: ("S", 60),
    5: ("M", 60),
    6: ("H", 24),
}


def validate_interval(value: str) -> str:
    """校验公共 API 接受的单分量 interval（不支持年、组合周期与超过月线）。"""
    match = _INTERVAL_RE.fullmatch(value)
    if match is None:
        raise ValueError(
            f"interval {value!r} is not a supported single-component ISO 8601 duration "
            + "(P{n}D/P{n}W/P{n}M/PT{n}S/PT{n}M/PT{n}H)"
        )
    for index, (unit, limit) in _INTERVAL_LIMITS.items():
        group = match[index]
        if group is None:
            continue
        if not 1 <= int(group) <= limit:
            raise ValueError(f"interval {value!r} exceeds the project maximum ({unit} <= {limit})")
    return value


# 探针本地的日历窗口跨度（limit_truncation 回溯窗口用）：不是 API interval，
# 允许年分量，只用于在探针进程内推算窗口起点，永不发送给 TapeHub
_SPAN_RE = re.compile(r"^P([0-9]+)([YMWD])$")


def validate_span(value: str) -> str:
    """校验窗口跨度：``P{{n}}Y`` / ``P{{n}}M`` / ``P{{n}}W`` / ``P{{n}}D``，单分量且 1..200。"""
    match = _SPAN_RE.fullmatch(value)
    if match is None or not 1 <= int(match[1]) <= 200:
        raise ValueError(
            f"span {value!r} must be a single P{{n}}Y/P{{n}}M/P{{n}}W/P{{n}}D within 1..200"
        )
    return value


def span_back(end: datetime, span: str) -> datetime:
    """从 end 按日历跨度回退窗口起点（年/月按日历回退并 clamp 到月末）。"""
    _ = validate_span(span)
    match = _SPAN_RE.fullmatch(span)
    assert match is not None, "span 已通过 validate_span"
    amount, unit = int(match[1]), match[2]
    year, month = end.year, end.month
    if unit == "Y":
        year -= amount
    elif unit == "M":
        total = year * 12 + (month - 1) - amount
        year, month_zero = divmod(total, 12)
        month = month_zero + 1
    day = min(end.day, calendar.monthrange(year, month)[1])
    base = end.replace(year=year, month=month, day=day)
    return base - timedelta(weeks=amount if unit == "W" else 0, days=amount if unit == "D" else 0)


def _require_tz(value: datetime) -> datetime:
    if value.tzinfo is None or value.utcoffset() is None:
        raise ValueError("datetime 必须携带时区偏移")
    return value


AwareDatetime = Annotated[datetime, AfterValidator(_require_tz)]
IntervalCode = Annotated[str, AfterValidator(validate_interval)]
SpanCode = Annotated[str, AfterValidator(validate_span)]

_BARE_DATE_RE = re.compile(r"^\d{4}-\d{2}-\d{2}$")


def _bare_date(value: object) -> object:
    """探针文件里的日期只接受裸日期：起止时刻由探针按北京时间解释。

    YAML 会把带时刻的值解析成 datetime，pydantic 的 date 又会静默截断——必须在
    此处拒绝，避免「看似生效、实则被改写」的窗口。
    """
    if isinstance(value, datetime):
        raise ValueError("必须是裸日期（YYYY-MM-DD）；带时刻的 datetime 不被接受")
    if isinstance(value, str) and not _BARE_DATE_RE.fullmatch(value):
        raise ValueError("必须是裸日期（YYYY-MM-DD）；带时刻的 datetime 不被接受")
    return value


BareDate = Annotated[date, BeforeValidator(_bare_date)]


class _Strict(BaseModel):
    """公共基类：禁止未知字段，默认值同样参与校验。"""

    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid", validate_default=True)


_TARGET_REF_RE = re.compile(r"^([a-z][a-z0-9-]*)(?:@([A-Z][A-Z0-9]*)(?:-([A-Z][A-Z0-9]*))?)?$")


class TargetRef(_Strict):
    """目标引用，三种形式：

    ``{asset_type}``、``{asset_type}@{MARKET}`` 或 ``{asset_type}@{MARKET}-{EXCHANGE}``。
    """

    asset_type: AssetType
    market: str | None = None
    exchange: str | None = None

    @model_validator(mode="before")
    @classmethod
    def _parse_ref(cls, value: object) -> object:
        if isinstance(value, str):
            match = _TARGET_REF_RE.fullmatch(value)
            if match is None:
                raise ValueError(
                    f"invalid target reference {value!r}: expected '<asset_type>', "
                    + "'<asset_type>@<MARKET>' or '<asset_type>@<MARKET>-<EXCHANGE>'"
                )
            return {
                "asset_type": match[1],
                "market": match[2],
                "exchange": match[3],
            }
        return value

    @model_validator(mode="after")
    def _validate_qualifiers(self) -> TargetRef:
        if self.market is not None and self.market not in MARKET_EXCHANGES:
            raise ValueError(f"target reference {self.key!r}: unknown market {self.market!r}")
        if self.exchange is not None:
            if self.market is None:
                raise ValueError(
                    f"target reference {self.key!r}: exchange qualifier requires a market"
                )
            if self.exchange not in MARKET_EXCHANGES[self.market]:
                raise ValueError(
                    f"target reference {self.key!r}: exchange {self.exchange!r} is not valid "
                    + f"for market {self.market}"
                )
        return self

    @property
    def key(self) -> str:
        """探针文件中的目标键 / case id 前缀。"""
        if self.market is None:
            return self.asset_type
        if self.exchange is not None:
            return f"{self.asset_type}@{self.market}-{self.exchange}"
        return f"{self.asset_type}@{self.market}"


class LocalRequires(_Strict):
    """本地执行前提（仅 raw/connection）：缺失时该 case 跳过并写入报告。"""

    extras: list[str] = Field(default_factory=list)
    env: list[str] = Field(default_factory=list)

    @field_validator("extras")
    @classmethod
    def _extras(cls, value: list[str]) -> list[str]:
        for name in value:
            if not _LOCAL_EXTRA_RE.fullmatch(name):
                raise ValueError(f"invalid extras module name {name!r}")
        return value

    @field_validator("env")
    @classmethod
    def _env(cls, value: list[str]) -> list[str]:
        for name in value:
            if not _LOCAL_ENV_RE.fullmatch(name):
                raise ValueError(
                    f"invalid env reference {name!r}: local probe credentials must use the "
                    + f"{LOCAL_ENV_PREFIX}* namespace"
                )
        return value


class PacingSpec(_Strict):
    """节流与调用预算：探针消耗真实配额，默认保守；预算层级与计数口径见 docs/probes.md。"""

    call_interval_s: float = Field(
        default=1.0,
        gt=0,
        le=3600,
        description="相邻两次公共 API 调用之间的最小间隔（秒）",
    )
    timeout_s: float = Field(
        default=30.0, gt=0, le=900, description="单次调用的超时（秒）；SSE 另有分阶段期限"
    )
    max_calls: int = Field(
        default=120,
        ge=1,
        le=100000,
        description="文件级预算：公共 API 操作与本地 SDK 调用**合计**的领取上限",
    )


class WindowSpec(_Strict):
    """闭区间时间窗口（按日期解释：start 为北京时间零点，end 为北京时间当日末）。"""

    start: BareDate
    end: BareDate

    @model_validator(mode="after")
    def _ordered(self) -> WindowSpec:
        if self.start >= self.end:
            raise ValueError("window.start must be earlier than window.end")
        return self


class TargetSpec(_Strict):
    """单个目标的基准标的与默认窗口。"""

    instrument: str = Field(
        description="标准 instrument `{MARKET}-{EXCHANGE}-{SYMBOL}`，按资产类型校验专属约束"
    )
    window: WindowSpec = Field(description="基准窗口的闭区间，**只写日期** `YYYY-MM-DD`")
    min_bars: int | None = Field(
        default=None,
        ge=0,
        le=1000000,
        description="`availability` 期望：返回 bar 数少于它判 `failed`",
    )
    required_fields: list[BarField] = Field(
        default_factory=list,
        max_length=6,
        description=("`availability` 期望：这些 bar 字段在全部返回 bar 中都是 `null` 判 `failed`"),
    )
    expires: BareDate | None = Field(
        default=None,
        description=(
            "合约 / 期权目标的到期边界；只允许有时间期限的合约级资产"
            "（`contract`、`commodity-option`、`index-option`、`etf-option`）"
        ),
    )


class SkipSpec(_Strict):
    """显式跳过某条 chain case，必须给出原因（进报告，防止静默漏探）。"""

    case: str = Field(pattern=CHAIN_CASE_ID_RE.pattern)
    reason: str = Field(min_length=1, max_length=500)

    @field_validator("reason")
    @classmethod
    def _reason_not_blank(cls, value: str) -> str:
        stripped = value.strip()
        if not stripped:
            raise ValueError("skip.reason must not be blank")
        return stripped


class AdjustDiffSpec(_Strict):
    """复权生效性探针：同窗口对比 baseline 与 compared 的价格序列。"""

    targets: list[TargetRef] = Field(min_length=1, description="对比哪些目标")
    window: WindowSpec = Field(description="对比窗口（闭区间，只写日期）")
    pairs: list[tuple[Adjust, Adjust]] = Field(
        default_factory=lambda: [("none", "qfq")],
        description="复权对比对；两端不得相同",
    )
    fields: list[BarField] = Field(
        default_factory=lambda: ["close"],
        min_length=1,
        max_length=6,
        description="参与对比的价格字段，不得重复",
    )
    intervals: list[IntervalCode] = Field(
        default_factory=list,
        description="显式收敛 interval 维度；空表示该能力声明的全部周期",
    )

    @field_validator("pairs")
    @classmethod
    def _pairs(cls, value: list[tuple[Adjust, Adjust]]) -> list[tuple[Adjust, Adjust]]:
        for baseline, compared in value:
            if baseline == compared:
                raise ValueError(
                    f"adjust_diff pair ({baseline}, {compared}) compares an adjust with itself"
                )
        return value

    @field_validator("fields", "intervals")
    @classmethod
    def _no_duplicates(cls, value: list[str], info: ValidationInfo) -> list[str]:
        if len(set(value)) != len(value):
            raise ValueError(f"{info.field_name} contains duplicates")
        return value


class HistoryDepthSpec(_Strict):
    """历史深度探针：声明抽验（快路径）+ 纪元回溯网格二分（慢路径）两段式。

    ``max_calls`` 是每条 case 的子预算；``earliest`` 是搜索下界；``snap`` 是慢路径收敛
    对齐的日历边界粒度。
    """

    targets: list[TargetRef] = Field(
        min_length=1,
        description="必须是持续性目标；合约 / 期权目标不承载资产类历史深度，声明即报错",
    )
    earliest: BareDate = Field(description="搜索下界")
    era_step_years: int = Field(default=5, ge=1, le=50, description="纪元回溯的档宽（年）")
    max_calls: int = Field(default=24, ge=1, le=200, description="**每条 case** 的子预算")
    intervals: list[IntervalCode] = Field(
        default_factory=list, description="显式收敛 interval 维度"
    )
    snap: Literal["month", "quarter", "half_year"] = Field(
        default="month", description="慢路径收敛对齐的日历边界粒度"
    )

    @field_validator("intervals")
    @classmethod
    def _no_duplicates(cls, value: list[str]) -> list[str]:
        if len(set(value)) != len(value):
            raise ValueError("intervals contains duplicates")
        return value


class VariantConsistencySpec(_Strict):
    """跨 variant 一致性探针：同一 (asset_type, interval, adjust) 的查询在全部声明
    variant 下的序列应当一致。``tolerance`` 为绝对容差，差异幅度始终如实记录。
    """

    targets: list[TargetRef] = Field(min_length=1, description="对比哪些目标")
    window: WindowSpec = Field(description="对比窗口")
    fields: list[BarField] = Field(
        default_factory=lambda: ["close"],
        min_length=1,
        max_length=6,
        description="参与对比的字段",
    )
    intervals: list[IntervalCode] = Field(
        default_factory=list, description="显式收敛 interval 维度"
    )
    adjust: Adjust = Field(
        default="none",
        description=(
            "跨源对比使用的复权口径；默认仅比较不复权序列，"
            "复权绝对价由各 Provider 的 `adjust_diff` 独立验证"
        ),
    )
    tolerance: float = Field(
        default=0.0, ge=0, allow_inf_nan=False, description="绝对容差；差异幅度始终如实记录"
    )

    @field_validator("fields", "intervals")
    @classmethod
    def _no_duplicates(cls, value: list[str], info: ValidationInfo) -> list[str]:
        if len(set(value)) != len(value):
            raise ValueError(f"{info.field_name} contains duplicates")
        return value


class LimitTruncationSpec(_Strict):
    """公共链路截断观察：最长窗口下单次公共请求的 count、partial 与窗口覆盖。

    只描述公共链路的聚合行为，不从响应反推「上游单次请求上限」；``expect_partial`` 非空时
    才断言 ``partial``，否则只观察。
    """

    targets: list[TargetRef] = Field(min_length=1, description="观察哪些目标")
    interval: IntervalCode = Field(description="单一周期")
    max_range: SpanCode = Field(
        description=(
            "回溯窗口跨度 `P{n}Y` / `P{n}M` / `P{n}W` / `P{n}D`。"
            "这是探针本地推算窗口起点用的，**永不发送**给 TapeHub"
        ),
    )
    request_limit: int | None = Field(
        default=None,
        ge=1,
        le=100000,
        description="显式发送的公共 `limit`；缺省取 `chain.page_limit`",
    )
    expect_partial: bool | None = Field(
        default=None,
        description="非空时断言公共链路对该窗口的 `partial` 标记；缺省只观察",
    )


class LatencySpec(_Strict):
    """同一公共请求的限速重复调用与耗时观测。"""

    targets: list[TargetRef] = Field(
        min_length=1, description="对哪些目标测量；按目标 × variant 展开"
    )
    data_type: DataType = Field(default="bars", description="重复调用哪一种公共 REST 接口")
    interval: IntervalCode | None = Field(
        default=None, description="bars 必填且必须已声明；quotes 不得设置"
    )
    adjust: Adjust | None = Field(
        default=None, description="bars 缺省取该能力的声明回退值；quotes 不得设置"
    )
    repeat: int = Field(
        default=10,
        ge=1,
        le=100,
        description="同一参数顺序重复调用次数；逐次领取文件预算并受 `call_interval_s` 限速",
    )

    @model_validator(mode="after")
    def _dimensions_match_data_type(self) -> LatencySpec:
        if self.data_type == "bars" and self.interval is None:
            raise ValueError("bars latency probe requires interval")
        if self.data_type == "quotes" and (self.interval is not None or self.adjust is not None):
            raise ValueError("quotes latency probe does not accept interval or adjust")
        return self


class StreamSpec(_Strict):
    """SSE 探针的分阶段期限：不套用普通 REST 总超时。"""

    first_status_timeout_s: float = Field(
        default=30.0, gt=0, le=900, description="等待首个状态帧（`subscribed`）的秒数"
    )
    first_quote_timeout_s: float = Field(
        default=90.0, gt=0, le=900, description="等待首个 quote 帧的秒数"
    )


class ChainSpec(_Strict):
    """公共链路探针配置：黑盒验证目标 TapeHub 的实际交付链路。"""

    include_declared: bool = Field(
        default=True,
        description=(
            "是否按目录声明矩阵展开 `availability` / `quote_availability` / `stream_availability`"
        ),
    )
    skip: list[SkipSpec] = Field(
        default_factory=list,
        description="显式跳过某条 chain case。`reason` 必填（进报告，防止静默漏探）",
    )
    page_limit: int = Field(
        default=500,
        ge=1,
        le=100000,
        description="bars 分析探针显式发送的公共分页 `limit`",
    )
    stream: StreamSpec = Field(default_factory=StreamSpec, description="SSE 探针的分阶段期限")
    adjust_diff: AdjustDiffSpec | None = Field(default=None, description="复权生效性探针")
    history_depth: HistoryDepthSpec | None = Field(default=None, description="历史深度探针")
    limit_truncation: LimitTruncationSpec | None = Field(
        default=None, description="公共链路截断观察"
    )
    variant_consistency: VariantConsistencySpec | None = Field(
        default=None, description="跨 variant 一致性探针"
    )
    latency: LatencySpec | None = Field(
        default=None, description="同一公共请求的限速重复调用与耗时统计"
    )


def _validate_attr_path(value: str, label: str) -> str:
    """SDK 属性/方法点链：每段为普通标识符，拒绝 dunder（如 ``__class__``）。"""
    for part in value.split("."):
        if not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", part) or part.startswith("__"):
            raise ValueError(f"{label} {value!r} is not a plain attribute path")
    return value


class ClientSpec(_Strict):
    """SDK 客户端构造：``<module>.attr(**kwargs)``。"""

    attr: str
    kwargs: dict[str, object] = Field(default_factory=dict)

    @field_validator("attr")
    @classmethod
    def _attr(cls, value: str) -> str:
        return _validate_attr_path(value, "client.attr")


class CallSpec(_Strict):
    """单次 SDK 调用：首条作用于 client，后续条作用于上一条结果（链式）。"""

    method: str | None = None
    module_func: str | None = None
    kwargs: dict[str, object] = Field(default_factory=dict)
    target: Literal["client", "result"] | None = None

    @model_validator(mode="after")
    def _one_target(self) -> CallSpec:
        if bool(self.method) == bool(self.module_func):
            raise ValueError("call must specify exactly one of method / module_func")
        if self.method is not None:
            _ = _validate_attr_path(self.method, "call.method")
        if self.module_func is not None:
            _ = _validate_attr_path(self.module_func, "call.module_func")
        if self.target == "client" and self.method is None:
            raise ValueError("call.target=client requires method")
        return self


class CtorSpec(_Strict):
    """``$ctor`` 嵌套构造引用：``<module>.attr(**kwargs)``，仅用于不做网络调用的凭据/配置对象。"""

    attr: str
    module: str | None = None
    kwargs: dict[str, object] = Field(default_factory=dict)

    @field_validator("attr")
    @classmethod
    def _attr(cls, value: str) -> str:
        return _validate_attr_path(value, "$ctor.attr")

    @field_validator("module")
    @classmethod
    def _module(cls, value: str | None) -> str | None:
        if value is not None and not _LOCAL_EXTRA_RE.fullmatch(value):
            raise ValueError(f"invalid module name {value!r}")
        return value


class ExpectSpec(_Strict):
    """raw 探针期望。``error_contains`` 传空串表示任意错误均可。"""

    status: Literal["ok", "error"] = "ok"
    min_rows: int | None = Field(default=None, ge=0, le=10000000)
    min_fields: list[str] = Field(default_factory=list, max_length=50)
    error_contains: str | None = Field(default=None, max_length=500)

    @model_validator(mode="after")
    def _consistent(self) -> ExpectSpec:
        if self.status == "error" and self.error_contains is None:
            raise ValueError("error expectation requires error_contains")
        if self.status == "ok" and self.min_rows is None and not self.min_fields:
            raise ValueError("ok expectation requires min_rows or min_fields")
        return self


class RawCaseSpec(_Strict):
    """声明式 raw 探针：按配置反射调用 SDK，不做任何 Provider 专属代码。"""

    id: str = Field(
        pattern=CASE_ID_RE.pattern,
        description="本地 case id（独立命名空间，不得与 chain case id 冲突）",
    )
    purpose: str = Field(default="", max_length=1000, description="用途说明")
    requires: LocalRequires = Field(
        default_factory=LocalRequires,
        description=(
            "本地执行前提：`extras` 是需已安装的模块名，`env` 是需已配置的环境变量名"
            "（强制 `TAPEHUB_PROBES_*`）。缺失时该 case 记 `skipped` 并列出缺失项的名字"
        ),
    )
    module: str = Field(description="SDK 模块名；**懒导入**，case 开始执行时才 import")
    client: ClientSpec | None = Field(
        default=None,
        description=(
            "客户端构造 `<module>.<attr>(**kwargs)`。声明了 `client` 就**必须**声明 `close`"
        ),
    )
    call: list[CallSpec] = Field(min_length=1, max_length=20, description="依次执行的调用")
    close: CallSpec | None = Field(
        default=None, description="客户端的释放方法，必须是 `method` 形式"
    )
    expect: ExpectSpec = Field(description="期望")
    assert_: bool = Field(
        default=True,
        alias="assert",
        description="`false` 表示只观察（结果恒为 `observe`），不参与判定",
    )

    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid", populate_by_name=True)

    @field_validator("module")
    @classmethod
    def _module(cls, value: str) -> str:
        if not _LOCAL_EXTRA_RE.fullmatch(value):
            raise ValueError(f"invalid module name {value!r}")
        return value

    @model_validator(mode="after")
    def _close_is_client_method(self) -> RawCaseSpec:
        if self.client is not None and self.close is None:
            raise ValueError("raw case with a client must declare close")
        if self.close is not None:
            if self.client is None:
                raise ValueError("close requires client")
            if self.close.module_func is not None or self.close.target is not None:
                raise ValueError("close must be a client method (method), without target")
        if self.client is None:
            if self.call[0].method is not None:
                raise ValueError("raw case without client must start with module_func")
            if any(call.target == "client" for call in self.call):
                raise ValueError("call.target=client requires a raw case client")
        return self


class ConnectionCaseSpec(_Strict):
    """连接探针：客户端「创建 → 首次取数 → 释放」的生命周期计时与共存验证。"""

    id: str = Field(
        pattern=CASE_ID_RE.pattern,
        description="本地 case id（独立命名空间，不得与 chain case id 冲突）",
    )
    purpose: str = Field(default="", max_length=1000, description="用途说明")
    requires: LocalRequires = Field(
        default_factory=LocalRequires,
        description="本地执行前提；缺失时该 case 记 `skipped` 并列出缺失项的名字",
    )
    module: str = Field(description="SDK 模块名；懒导入")
    client: ClientSpec = Field(description="客户端构造")
    first_call: CallSpec = Field(description="首次取数：必须是 client 上的 `method`")
    close: CallSpec = Field(description="释放方式：必须是 client 上的 `method`。所有路径都尽力释放")
    rounds: int = Field(default=1, ge=1, le=10, description="顺序执行的轮数")
    concurrent: int = Field(default=1, ge=1, le=8, description="每轮并发创建的客户端数")
    assert_: bool = Field(
        default=True, alias="assert", description="`false` 表示只观察，不参与判定"
    )

    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid", populate_by_name=True)

    @field_validator("module")
    @classmethod
    def _module(cls, value: str) -> str:
        if not _LOCAL_EXTRA_RE.fullmatch(value):
            raise ValueError(f"invalid module name {value!r}")
        return value

    @model_validator(mode="after")
    def _calls_are_client_methods(self) -> ConnectionCaseSpec:
        for label, call in (("first_call", self.first_call), ("close", self.close)):
            if call.module_func is not None:
                raise ValueError(f"{label} must be a client method (method), not module_func")
            if call.target is not None:
                raise ValueError(f"{label} target is implicit (always the case's own client)")
        return self


class ConnectionBudget(_Strict):
    """connection 子预算：本文件全部 connection case 合计可创建的客户端实例上限。"""

    max_instances: int = Field(
        default=64,
        ge=1,
        le=200,
        description="本文件全部 connection case 合计可创建的客户端实例上限",
    )


def resolve_target(
    targets: Mapping[str, TargetSpec], ref: TargetRef
) -> tuple[str, TargetSpec] | None:
    """按目标引用解析基准标的；解析失败返回 ``None``（由调用方决定是否硬报错）。

    - 市场限定引用优先命中限定键 ``asset@MARKET``；未命中时回退裸键，但仅当裸键
      标的的市场与请求市场一致（回退会产生失配证据）；
    - 交易所限定引用只精确命中同名键，不回退；
    - 不限定引用直接命中裸键。
    """
    if ref.market is None:
        spec = targets.get(ref.asset_type)
        return (ref.asset_type, spec) if spec is not None else None
    qualified = targets.get(ref.key)
    if qualified is not None:
        return (ref.key, qualified)
    if ref.exchange is not None:
        return None
    plain = targets.get(ref.asset_type)
    if plain is None:
        return None
    if parse_instrument(plain.instrument).market != ref.market:
        return None
    return (ref.asset_type, plain)


class ProbeFile(_Strict):
    """探针文件顶层模型，与 ``cases/<provider>.yaml`` 一一对应。"""

    probe: str = Field(
        pattern=PROVIDER_NAME_RE.pattern,
        description="Provider 名（小写字母、数字与连字符），与文件名一致",
    )
    version: int = Field(description="探针文件 schema 版本，须等于 `PROBE_SCHEMA_VERSION`")
    pacing: PacingSpec = Field(
        default_factory=PacingSpec, description="节流与调用预算，见 [预算与节流](#预算与节流)"
    )
    targets: dict[str, TargetSpec] = Field(
        min_length=1,
        description=(
            "目标表。键是目标引用：`{asset_type}`、`{asset_type}@{MARKET}` "
            "或 `{asset_type}@{MARKET}-{EXCHANGE}`"
        ),
    )
    chain: ChainSpec | None = Field(default=None, description="公共链路探针配置")
    raw: list[RawCaseSpec] = Field(
        default_factory=list, max_length=50, description="声明外 raw 探针"
    )
    connection: list[ConnectionCaseSpec] = Field(
        default_factory=list, max_length=20, description="连接探针"
    )
    connection_budget: ConnectionBudget = Field(
        default_factory=ConnectionBudget, description="连接探针的实例子预算"
    )
    notes: str = Field(default="", max_length=5000, description="备注，进证据")

    @model_validator(mode="after")
    def _validate(self) -> ProbeFile:
        if self.version != PROBE_SCHEMA_VERSION:
            raise ValueError(
                f"unsupported probe file version {self.version!r}; expected {PROBE_SCHEMA_VERSION}"
            )
        if self.chain is None and not self.raw and not self.connection:
            raise ValueError("probe file must define chain and/or raw and/or connection cases")
        instruments: dict[str, Instrument] = {}
        for key, spec in self.targets.items():
            ref = TargetRef.model_validate(key)
            instrument = parse_instrument(spec.instrument, ref.asset_type)
            instruments[key] = instrument
            if ref.market is not None and instrument.market != ref.market:
                raise ValueError(
                    f"target key {key!r} instrument {spec.instrument!r} does not match "
                    + f"qualifier market={ref.market!r}"
                )
            if ref.exchange is not None and instrument.exchange != ref.exchange:
                raise ValueError(
                    f"target key {key!r} instrument {spec.instrument!r} does not match "
                    + f"qualifier market={ref.market!r} exchange={ref.exchange!r}"
                )
            if spec.expires is not None and ref.asset_type not in CONTRACT_ASSET_TYPES:
                raise ValueError(
                    f"target {key!r}: expires only applies to contract/option asset types"
                )
        # 裸键与同市场限定键并存时裸键永远不会被使用（遮蔽）：加载期诚实失败
        for key in self.targets:
            ref = TargetRef.model_validate(key)
            if ref.market is None:
                shadow = f"{ref.asset_type}@{instruments[key].market}"
                if shadow in self.targets:
                    raise ValueError(
                        f"target {key!r} is shadowed by {shadow!r}: keep only one target for "
                        + "that (asset_type, market)"
                    )
        self._validate_ids()
        self._validate_analysis_refs()
        return self

    def _validate_ids(self) -> None:
        seen: dict[str, str] = {}
        for case in (*self.raw, *self.connection):
            if case.id in seen:
                raise ValueError(f"duplicate local case id {case.id!r}")
            seen[case.id] = "local"
        chain = self.chain
        if chain is None:
            return
        skip_seen: set[str] = set()
        for skip in chain.skip:
            if skip.case in skip_seen:
                raise ValueError(f"duplicate skip entry for case {skip.case!r}")
            skip_seen.add(skip.case)
            if skip.case in seen:
                raise ValueError(f"skip entry {skip.case!r} refers to a raw/connection case")

    def _validate_analysis_refs(self) -> None:
        chain = self.chain
        if chain is None:
            return
        configs = (
            ("adjust_diff", chain.adjust_diff.targets if chain.adjust_diff else []),
            ("history_depth", chain.history_depth.targets if chain.history_depth else []),
            ("limit_truncation", chain.limit_truncation.targets if chain.limit_truncation else []),
            (
                "variant_consistency",
                chain.variant_consistency.targets if chain.variant_consistency else [],
            ),
            ("latency", chain.latency.targets if chain.latency else []),
        )
        unresolved: list[str] = []
        for name, refs in configs:
            for ref in refs:
                if resolve_target(self.targets, ref) is None:
                    unresolved.append(f"{name}:{ref.key}")
                if name == "history_depth" and ref.asset_type in CONTRACT_ASSET_TYPES:
                    raise ValueError(
                        f"history_depth target {ref.key!r}: contract/option targets do not carry "
                        + "asset-class history depth; use a persistent target instead"
                    )
        if unresolved:
            raise ValueError(
                f"analysis probe targets do not resolve to any declared target: {unresolved}"
            )
