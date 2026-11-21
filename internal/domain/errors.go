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

func NewError(code, message string, status int, details map[string]any) *Error {
	if details == nil {
		details = map[string]any{}
	}
	return &Error{Code: code, Message: message, HTTPStatus: status, Details: details}
}

func WrapError(err error, code, message string, status int, details map[string]any) *Error {
	e := NewError(code, message, status, details)
	e.Cause = err
	return e
}

func InvalidRequest(param, reason string) *Error {
	return NewError(CodeInvalidRequest, "Invalid request parameters.", 422, map[string]any{
		"param": param, "reason": reason,
	})
}

func Unsupported(provider, message string) *Error {
	return NewError(CodeUnsupportedCapability, message, 422, map[string]any{"provider": provider})
}

func Upstream(provider, message string, details map[string]any) *Error {
	if details == nil {
		details = map[string]any{}
	}
	details["provider"] = provider
	return NewError(CodeUpstreamError, message, 502, details)
}
