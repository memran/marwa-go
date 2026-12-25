// Package apperr marks errors that tell the user what to do differently.
// Every other error is a failure whose details are logged, never shown.
package apperr

import (
	"fmt"
	"net/http"
)

// Error is meant for the user.
type Error struct {
	Status  int               // HTTP status
	Code    string            // stable, for programs
	Message string            // for people
	Fields  map[string]string // what is wrong with which input
}

func (e *Error) Error() string { return e.Message }

// New creates an Error with a code of its own.
func New(status int, code, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

// Invalid means that the request makes no sense as it is.
func Invalid(format string, args ...any) error {
	return New(http.StatusBadRequest, "invalid_request", format, args...)
}

// InvalidFields reports a problem for each named input.
func InvalidFields(fields map[string]string) error {
	return &Error{Status: http.StatusUnprocessableEntity, Code: "validation_failed", Message: "some fields are not valid", Fields: fields}
}

// Unauthorized means that credentials are missing or wrong.
func Unauthorized(format string, args ...any) error {
	return New(http.StatusUnauthorized, "unauthorized", format, args...)
}

// PaymentRequired means that the plan does not include it.
func PaymentRequired(format string, args ...any) error {
	return New(http.StatusPaymentRequired, "plan_limit", format, args...)
}

// Forbidden means that the user may not do it.
func Forbidden(format string, args ...any) error {
	return New(http.StatusForbidden, "forbidden", format, args...)
}

// NotFound means that there is no such thing, or that the user may not know of it.
func NotFound(format string, args ...any) error {
	return New(http.StatusNotFound, "not_found", format, args...)
}

// Conflict means that it does not fit with what exists.
func Conflict(format string, args ...any) error {
	return New(http.StatusConflict, "conflict", format, args...)
}

// TooMany means that the caller has to slow down.
func TooMany(format string, args ...any) error {
	return New(http.StatusTooManyRequests, "rate_limited", format, args...)
}
