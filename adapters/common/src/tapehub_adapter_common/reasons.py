"""公共错误响应与日志允许使用的受控原因标识。"""

from enum import StrEnum


class Reason(StrEnum):
    EASTMONEY_RATE_LIMITED = "eastmoney_rate_limited"
    EASTMONEY_CIRCUIT_OPEN = "eastmoney_circuit_open"
    RECYCLING_BACKOFF = "recycling_backoff"
    GENERATION_REBUILDING = "generation_rebuilding"
    RECYCLING_DRAIN = "recycling_drain"
    INSTRUMENT_NOT_FOUND = "instrument_not_found"
    RUNTIME_FATAL = "runtime_fatal"
    LOGIN_COUNT_LIMIT = "login_count_limit"
    AUTHENTICATION_FAILED = "authentication_failed"
    PERMISSION_DENIED = "permission_denied"
    BLACKLISTED = "blacklisted"
    MISSING_PARAMETER = "missing_parameter"
    INVALID_PARAMETER = "invalid_parameter"
    INVALID_START_DATE = "invalid_start_date"
    INVALID_END_DATE = "invalid_end_date"
    INVALID_DATE_RANGE = "invalid_date_range"
    INVALID_DATE = "invalid_date"
    INVALID_INSTRUMENT = "invalid_instrument"
    INVALID_INDICATOR = "invalid_indicator"
    UNSUPPORTED_DATE_RANGE = "unsupported_date_range"
    UNSUPPORTED_MIXED_INSTRUMENTS = "unsupported_mixed_instruments"
    UNSUPPORTED_INSTRUMENT_TYPE = "unsupported_instrument_type"
    DUPLICATE_INDICATOR = "duplicate_indicator"
    REQUEST_SCHEMA_VALIDATION_FAILED = "request_schema_validation_failed"
    REQUEST_BODY_TOO_LARGE = "request_body_too_large"
    UPSTREAM_TIMEOUT = "upstream_timeout"


LOG_SAFE_REASONS = frozenset(Reason)
