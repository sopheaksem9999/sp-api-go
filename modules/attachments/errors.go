package attachments

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
)

// Kind says what went wrong, independent of the transport: the HTTP functions
// render it as an envelope, the MCP tools as a fixed text.
type Kind string

const (
	KindNotFound     Kind = "not_found"      // no such attachment, or one the caller must not tell apart
	KindFileNotFound Kind = "file_not_found" // the object is not in storage (yet), or the token was already used
	KindRange        Kind = "range"          // offset beyond the end
	KindTooLarge     Kind = "too_large"
	KindTypeBlocked  Kind = "type_blocked"
	KindDisabled     Kind = "disabled"    // direct upload is off
	KindUnavailable  Kind = "unavailable" // the disk cannot presign
	KindPresign      Kind = "presign"     // presigning failed
	KindFolder       Kind = "folder"
	KindRecord       Kind = "record"
	KindForbidden    Kind = "forbidden"
	KindKey          Kind = "key"
	KindToken        Kind = "token"
	KindInvalid      Kind = "invalid"
	KindGone         Kind = "gone"
	KindStorage      Kind = "storage" // storage or database failure: "Upload failed."
)

// Error is a failure of a core operation. Message is fixed text safe to show;
// Cause (a storage or database error) is for the log and never rendered.
type Error struct {
	Kind    Kind
	Status  int
	Message string
	// Bare says PHP answers this one as `{"message": ...}` rather than an envelope.
	Bare bool
	// Fields are validation problems (Status 422 with a field map).
	Fields map[string][]string
	Cause  error
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.Cause }

func newError(kind Kind, status int, message string) *Error {
	return &Error{Kind: kind, Status: status, Message: message}
}

func bare(kind Kind, status int, message string) *Error {
	e := newError(kind, status, message)
	e.Bare = true
	return e
}

func errNotFound() *Error { return bare(KindNotFound, http.StatusNotFound, "Attachment not found") }

func errFileMissing() *Error {
	return bare(KindFileNotFound, http.StatusNotFound, "File not found on disk")
}

func errInvalid(message string) *Error {
	return newError(KindInvalid, http.StatusUnprocessableEntity, message)
}

func errStorage(cause error) *Error {
	e := newError(KindStorage, http.StatusInternalServerError, "The server could not complete the request.")
	e.Cause = cause
	return e
}

func errTypeBlocked() *Error {
	return newError(KindTypeBlocked, http.StatusUnprocessableEntity, "File type not allowed for upload")
}

func errToken() *Error {
	return newError(KindToken, http.StatusUnprocessableEntity, "Invalid or expired upload token")
}

func errDisabled() *Error {
	return newError(KindDisabled, http.StatusNotFound, "Direct upload is disabled")
}

func errTooLargeFile() *Error {
	return newError(KindTooLarge, http.StatusUnprocessableEntity, "File exceeds the maximum allowed size")
}

func errField(field, message string) *Error {
	e := errInvalid("Validation failed")
	e.Fields = map[string][]string{field: {message}}
	return e
}

// KindOf is the Kind of err, "" when err is not an *Error.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

func className(err error) string { return fmt.Sprintf("%T", err) }

var fs_notExist = fs.ErrNotExist
