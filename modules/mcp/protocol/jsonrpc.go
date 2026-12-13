// Package protocol is JSON-RPC 2.0 as MCP speaks it, with no framework
// dependency: it parses a body (one message or a batch), runs each message
// through a handler and builds the answer. Everything MCP-specific (methods,
// tools, authentication) lives in the caller.
package protocol

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// Error codes. The first five are JSON-RPC's; the rest are this server's
// (PHP McpServerService).
const (
	ParseError      = -32700
	InvalidRequest  = -32600
	MethodNotFound  = -32601
	InvalidParams   = -32602
	InternalError   = -32603
	ServerError     = -32000 // rate limit, deadline, origin
	Unauthenticated = -32001
	Forbidden       = -32002
)

const (
	maxIDLen     = 256
	maxMethodLen = 128
)

// Error is a JSON-RPC error object. It implements error so a handler can
// return it.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return fmt.Sprintf("jsonrpc %d: %s", e.Code, e.Message) }

// Errorf builds an Error.
func Errorf(code int, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Message is one parsed request or notification.
type Message struct {
	// ID is the raw id as the client sent it, echoed back verbatim. Nil for a
	// notification.
	ID     json.RawMessage
	Method string
	// Params is the params object; an absent or null params is an empty map.
	// Numbers are json.Number so integers stay exact.
	Params map[string]any
}

// Notification reports whether the message wants no answer.
func (m Message) Notification() bool { return m.ID == nil }

// Handler runs one message and returns its result, or a *Error. Any other
// error is answered as a bare -32603 "Internal error": its text is never sent.
type Handler func(ctx context.Context, m Message) (any, error)

// Outcome is the transport-level answer to one body.
type Outcome struct {
	// Status is the HTTP status a transport should use (stdio ignores it).
	Status int
	// Body is the answer: one response object, a slice for a batch, nil for
	// notifications only (no content).
	Body any
	// RetryAfter, in seconds, accompanies a 429.
	RetryAfter int
}

type resultResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type errorResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   *Error          `json:"error"`
}

var null = json.RawMessage("null")

func idOrNull(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return null
	}
	return id
}

// ErrorResponse is an error answer with the given id (nil: null).
func ErrorResponse(id json.RawMessage, code int, message string) any {
	return errorResponse{JSONRPC: "2.0", ID: idOrNull(id), Error: &Error{Code: code, Message: message}}
}

// ResultResponse is a success answer.
func ResultResponse(id json.RawMessage, result any) any {
	return resultResponse{JSONRPC: "2.0", ID: idOrNull(id), Result: result}
}

// Quick builds an Outcome holding one error answer.
func Quick(status, code int, message string) Outcome {
	return Outcome{Status: status, Body: ErrorResponse(nil, code, message)}
}

// Dispatcher parses bodies and runs messages.
type Dispatcher struct {
	Handle Handler
	// MaxBody refuses a larger body (413). 0 is no limit.
	MaxBody int
	// MaxBatch refuses a larger batch; 0 means 1.
	MaxBatch int
	// Before runs once per body with the number of messages it carries; a
	// non-nil Outcome answers the body without running any (the rate limit).
	Before func(ctx context.Context, messages int) *Outcome
	// Deadline is how long a body may keep starting messages: once it has run
	// that long, the remaining messages answer -32000 (a message already
	// running is never cancelled). 0 is no deadline.
	Deadline time.Duration
}

// Serve answers one body.
func (d Dispatcher) Serve(ctx context.Context, body []byte) Outcome {
	if d.MaxBody > 0 && len(body) > d.MaxBody {
		return Quick(http.StatusRequestEntityTooLarge, InvalidRequest, "Request body too large")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var payload any
	if err := dec.Decode(&payload); err != nil || dec.More() {
		return Quick(http.StatusBadRequest, ParseError, "Parse error")
	}
	var items []any
	batch := false
	if arr, ok := payload.([]any); ok {
		if len(arr) == 0 {
			return Quick(http.StatusOK, InvalidRequest, "Invalid Request")
		}
		if limit := max(d.MaxBatch, 1); len(arr) > limit {
			return Quick(http.StatusOK, InvalidRequest, fmt.Sprintf("Batch too large (at most %d messages)", limit))
		}
		items, batch = arr, true
	} else {
		items = []any{payload}
	}
	if d.Before != nil {
		if out := d.Before(ctx, len(items)); out != nil {
			return *out
		}
	}
	started := time.Now()
	var answers []any
	for n, item := range items {
		if n > 0 && d.Deadline > 0 && time.Since(started) >= d.Deadline {
			if id := answeredID(item); id != nil {
				answers = append(answers, ErrorResponse(id, ServerError, "Request deadline exceeded. Send fewer messages per request."))
			}
			continue
		}
		if a := d.one(ctx, item); a != nil {
			answers = append(answers, a)
		}
	}
	switch {
	case len(answers) == 0:
		return Outcome{Status: http.StatusNoContent}
	case batch:
		return Outcome{Status: http.StatusOK, Body: answers}
	}
	return Outcome{Status: http.StatusOK, Body: answers[0]}
}

// answeredID is the id of a message that would be answered, nil otherwise.
func answeredID(item any) json.RawMessage {
	obj, ok := item.(map[string]any)
	if !ok {
		return nil
	}
	id, ok := parseID(obj["id"])
	if !ok {
		return nil
	}
	return id
}

// parseID validates an id: a string of bounded length, a number, or null/absent
// (a notification, returned as nil with ok).
func parseID(v any) (json.RawMessage, bool) {
	switch x := v.(type) {
	case nil:
		return nil, true
	case json.Number:
		return json.RawMessage(x.String()), true
	case string:
		if len(x) > maxIDLen {
			return nil, false
		}
		raw, _ := json.Marshal(x)
		return raw, true
	}
	return nil, false
}

// one answers one message; nil for a notification.
func (d Dispatcher) one(ctx context.Context, item any) (answer any) {
	obj, ok := item.(map[string]any)
	if !ok || obj["jsonrpc"] != "2.0" {
		return ErrorResponse(nil, InvalidRequest, "Invalid Request")
	}
	id, ok := parseID(obj["id"])
	if !ok {
		return ErrorResponse(nil, InvalidRequest, "Invalid Request")
	}
	method, ok := obj["method"].(string)
	if !ok || method == "" || len(method) > maxMethodLen {
		return ErrorResponse(id, InvalidRequest, "Invalid Request")
	}
	params := map[string]any{}
	switch p := obj["params"].(type) {
	case nil:
	case map[string]any:
		params = p
	default:
		if id == nil {
			return nil
		}
		return ErrorResponse(id, InvalidParams, "Invalid params")
	}
	// A notification gets no answer, so a tools/call sent as one would run a
	// tool (a write, perhaps) whose result nobody can see: it is ignored.
	if id == nil && method == "tools/call" {
		return nil
	}
	result, err := d.run(ctx, Message{ID: id, Method: method, Params: params})
	if id == nil {
		return nil
	}
	if err != nil {
		if e, ok := err.(*Error); ok {
			return ErrorResponse(id, e.Code, e.Message)
		}
		return ErrorResponse(id, InternalError, "Internal error")
	}
	return ResultResponse(id, result)
}

// run calls the handler; a panic is a contained -32603, not a dropped
// connection.
func (d Dispatcher) run(ctx context.Context, m Message) (result any, err error) {
	defer func() {
		if recover() != nil {
			result, err = nil, &Error{Code: InternalError, Message: "Internal error"}
		}
	}()
	return d.Handle(ctx, m)
}
