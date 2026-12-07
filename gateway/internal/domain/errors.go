package domain

import "fmt"

const (
	CodeInvalidRequest            = "INVALID_REQUEST"
	CodeUnauthorized              = "UNAUTHORIZED"
	CodeProviderNotFound          = "PROVIDER_NOT_FOUND"
	CodeProviderDisabled          = "PROVIDER_DISABLED"
	CodeProviderNotImplemented    = "PROVIDER_NOT_IMPLEMENTED"
	CodeUnsupportedCapability     = "UNSUPPORTED_CAPABILITY"
	CodeNoProviderAvailable       = "NO_PROVIDER_AVAILABLE"
	CodeConcurrencyLimit          = "CONCURRENCY_LIMIT"
	CodeUpstreamTimeout           = "UPSTREAM_TIMEOUT"
	CodeUpstreamRateLimited       = "UPSTREAM_RATE_LIMITED"
	CodeUpstreamError             = "UPSTREAM_ERROR"
	CodeQuoteNotReady             = "QUOTE_NOT_READY"
	CodeStreamLimitReached        = "STREAM_LIMIT_REACHED"
	CodeClientRateLimited         = "CLIENT_RATE_LIMITED"
	CodeUpstreamSubscriptionLimit = "UPSTREAM_SUBSCRIPTION_LIMIT"
	// 框架层错误码：未知路径与方法不匹配。
	CodeNotFound         = "NOT_FOUND"
	CodeMethodNotAllowed = "METHOD_NOT_ALLOWED"
	// 内部 adapter 注册协议错误。
	CodeAdapterRegistrationDisabled = "ADAPTER_REGISTRATION_DISABLED"
	CodeAdapterNotRegistered        = "ADAPTER_NOT_REGISTERED"
	CodeAdapterInstanceConflict     = "ADAPTER_INSTANCE_CONFLICT"
	CodeAdapterManifestRequired     = "ADAPTER_MANIFEST_DIGEST_REQUIRED"
	CodeAdapterManifestMismatch     = "ADAPTER_MANIFEST_MISMATCH"
)

type Error struct {
	Code       string         `json:"code"`
	Message    string         `json:"message"`
	HTTPStatus int            `json:"-"`
	Details    map[string]any `json:"details,omitempty"`
	Cause      error          `json:"-"`
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error { return e.Cause }

// errorHTTPStatus 是错误码到 HTTP 状态的唯一映射。
var errorHTTPStatus = map[string]int{
	CodeInvalidRequest:              422,
	CodeUnauthorized:                401,
	CodeProviderNotFound:            404,
	CodeProviderDisabled:            409,
	CodeProviderNotImplemented:      501,
	CodeUnsupportedCapability:       422,
	CodeNoProviderAvailable:         409,
	CodeConcurrencyLimit:            429,
	CodeUpstreamTimeout:             504,
	CodeUpstreamRateLimited:         429,
	CodeUpstreamError:               502,
	CodeQuoteNotReady:               408,
	CodeStreamLimitReached:          429,
	CodeClientRateLimited:           429,
	CodeUpstreamSubscriptionLimit:   429,
	CodeNotFound:                    404,
	CodeMethodNotAllowed:            405,
	CodeAdapterRegistrationDisabled: 503,
	CodeAdapterNotRegistered:        404,
	CodeAdapterInstanceConflict:     409,
	CodeAdapterManifestRequired:     409,
	CodeAdapterManifestMismatch:     409,
}

// ErrorHTTPStatus 返回错误码对应的 HTTP 状态；未登记的错误码返回 false。
func ErrorHTTPStatus(code string) (int, bool) {
	status, ok := errorHTTPStatus[code]
	return status, ok
}

// NewError 的 HTTP 状态由错误码决定；错误码属于程序内固定引用，未登记即 panic。
func NewError(code, message string, details map[string]any) *Error {
	status, ok := errorHTTPStatus[code]
	if !ok {
		panic("unregistered error code " + code)
	}
	if details == nil {
		details = map[string]any{}
	}
	return &Error{Code: code, Message: message, HTTPStatus: status, Details: details}
}

func WrapError(err error, code, message string, details map[string]any) *Error {
	e := NewError(code, message, details)
	e.Cause = err
	return e
}

func InvalidRequest(param, reason string) *Error {
	return NewError(CodeInvalidRequest, "Invalid request parameters.", map[string]any{
		"param": param, "reason": reason,
	})
}

func Unsupported(provider, message string) *Error {
	return NewError(CodeUnsupportedCapability, message, map[string]any{"provider": provider})
}

func Upstream(provider, message string, details map[string]any) *Error {
	if details == nil {
		details = map[string]any{}
	}
	details["provider"] = provider
	return NewError(CodeUpstreamError, message, details)
}

func NotFound() *Error {
	return NewError(CodeNotFound, "Resource not found.", nil)
}

func MethodNotAllowed() *Error {
	return NewError(CodeMethodNotAllowed, "Method not allowed.", nil)
}

func ConcurrencyLimit(provider string, limit int) *Error {
	return NewError(CodeConcurrencyLimit, "Provider concurrency limit reached, retry later.", map[string]any{"provider": provider, "limit": limit})
}
