"""内部协议错误；只向 TapeHub 暴露受控错误码与摘要。"""


class AdapterError(Exception):
    code: str = "UPSTREAM_ERROR"
    status: int = 502

    def __init__(
        self,
        message: str,
        *,
        details: dict[str, object] | None = None,
        code: str | None = None,
        status: int | None = None,
    ) -> None:
        super().__init__(message)
        self.message: str = message
        self.details: dict[str, object] = details or {}
        if code is not None:
            self.code = code
        if status is not None:
            self.status = status


class InvalidRequestError(AdapterError):
    code: str = "INVALID_REQUEST"
    status: int = 422


class ProviderDisabledError(AdapterError):
    code: str = "PROVIDER_DISABLED"
    status: int = 409


class ProviderNotImplementedError(AdapterError):
    code: str = "PROVIDER_NOT_IMPLEMENTED"
    status: int = 501


class UnsupportedCapabilityError(AdapterError):
    code: str = "UNSUPPORTED_CAPABILITY"
    status: int = 422


class UpstreamTimeoutError(AdapterError):
    code: str = "UPSTREAM_TIMEOUT"
    status: int = 504


class UpstreamRateLimitedError(AdapterError):
    code: str = "UPSTREAM_RATE_LIMITED"
    status: int = 429


class UpstreamError(AdapterError):
    code: str = "UPSTREAM_ERROR"
    status: int = 502


class QuoteNotReadyError(AdapterError):
    code: str = "QUOTE_NOT_READY"
    status: int = 408


class ConcurrencyLimitError(AdapterError):
    code: str = "CONCURRENCY_LIMIT"
    status: int = 429


def truncate_message(value: object, limit: int = 200) -> str:
    text = "" if value is None else str(value)
    if len(text) <= limit:
        return text
    return text[:limit] + "…[truncated]"
