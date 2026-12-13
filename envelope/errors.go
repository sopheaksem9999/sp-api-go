// Package envelope defines the `{success, error_code, message, data, errors, meta}`
// response contract shared with the PHP package and its JS/Dart clients.
package envelope

import "net/http"

// ErrorCode is the numeric `error_code` of the envelope. Values match PHP.
type ErrorCode int

const (
	Success           ErrorCode = 0
	GeneralError      ErrorCode = 10000
	InvalidTenantID   ErrorCode = 10001
	InvalidAccess     ErrorCode = 10002
	InvalidToken      ErrorCode = 10003
	InvalidRequest    ErrorCode = 10004
	InvalidResource   ErrorCode = 10005
	InvalidPermission ErrorCode = 10006
	InvalidCredential ErrorCode = 10007
	PermissionDenied  ErrorCode = 10008
	ResourceNotFound  ErrorCode = 10009
	InternalError     ErrorCode = 10010
	UnknownError      ErrorCode = 10011
	TenantNotFound    ErrorCode = 10012
	TenantDisabled    ErrorCode = 10013
	NoTenantPMSAccess ErrorCode = 10014
	TokenExpired      ErrorCode = 10015
	VersionConflict   ErrorCode = 10016
)

// Error is a failure that renders as an envelope. It implements error and
// StatusCode() so the framework's web.StatusOf reads its HTTP status.
type Error struct {
	Status     int
	Code       ErrorCode
	Message    string
	Errors     map[string]any
	RetryAfter int64  // seconds; sets Retry-After when > 0
	Allow      string // sets the Allow header (405)
}

func (e *Error) Error() string   { return e.Message }
func (e *Error) StatusCode() int { return e.Status }

// NewError builds an envelope error.
func NewError(status int, code ErrorCode, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// ValidationError is a 422 / 10004 with per-field messages.
func ValidationError(message string, fields map[string][]string) *Error {
	errs := make(map[string]any, len(fields))
	for k, v := range fields {
		errs[k] = v
	}
	return &Error{Status: http.StatusUnprocessableEntity, Code: InvalidRequest, Message: message, Errors: errs}
}

// NewVersionConflict is a 409 / 10016 carrying the sanitized current record.
func NewVersionConflict(currentRecord map[string]any) *Error {
	return &Error{
		Status: http.StatusConflict, Code: VersionConflict, Message: "Version conflict",
		Errors: map[string]any{"current_record": currentRecord},
	}
}

// RateLimited is a 429 with Retry-After.
func RateLimited(retryAfterSeconds int64) *Error {
	return &Error{Status: http.StatusTooManyRequests, Code: GeneralError, Message: "Too many requests", RetryAfter: retryAfterSeconds}
}
