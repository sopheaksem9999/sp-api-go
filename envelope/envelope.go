package envelope

import (
	"strconv"
	"time"

	"go.laravel.com/web"
)

// Body is the wire shape. Field order is part of the contract.
type Body struct {
	Success   bool           `json:"success"`
	ErrorCode ErrorCode      `json:"error_code"`
	Message   string         `json:"message"`
	Data      any            `json:"data,omitzero"`
	Errors    map[string]any `json:"errors,omitempty"`
	Meta      map[string]any `json:"meta"`
}

// failureBody is the error envelope: PHP errorWrapped always sends `errors`,
// an object (`{}` when empty), and never a `data` key.
type failureBody struct {
	Success   bool           `json:"success"`
	ErrorCode ErrorCode      `json:"error_code"`
	Message   string         `json:"message"`
	Errors    map[string]any `json:"errors"`
	Meta      map[string]any `json:"meta"`
}

func baseMeta(r *web.Request, meta map[string]any) map[string]any {
	out := make(map[string]any, len(meta)+2)
	for k, v := range meta {
		out[k] = v
	}
	out["request_id"] = r.ID()
	out["timestamp"] = time.Now().UTC().Format("2006-01-02T15:04:05Z")
	return out
}

// OK renders a success envelope with the given status.
func OK(r *web.Request, status int, data any, meta map[string]any) *web.Response {
	if data == nil {
		data = map[string]any{}
	}
	return web.JSON(Body{Success: true, ErrorCode: Success, Message: "Success", Data: data, Meta: baseMeta(r, meta)}).
		WithStatus(status)
}

// Failure renders err as an error envelope.
func Failure(r *web.Request, err *Error) *web.Response {
	errs := err.Errors
	if errs == nil {
		errs = map[string]any{}
	}
	res := web.JSON(failureBody{ErrorCode: err.Code, Message: err.Message, Errors: errs, Meta: baseMeta(r, nil)}).
		WithStatus(err.Status)
	if err.RetryAfter > 0 {
		res = res.WithHeader("Retry-After", strconv.FormatInt(err.RetryAfter, 10))
	}
	if err.Allow != "" {
		res = res.WithHeader("Allow", err.Allow)
	}
	return res
}
