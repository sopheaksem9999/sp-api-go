// Package handlers holds the HTTP layer: error rendering, middleware, routes.
package handlers

import (
	"errors"
	"net/http"
	"strings"

	"go.laravel.com/rate"
	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/envelope"
)

// Renderer turns errors on package routes into envelopes. Everything outside
// Prefix (host routes, MCP) falls through to the framework's default.
type Renderer struct {
	Prefix string // "/api/v1"
	// Skip lists exact paths under Prefix that render their own errors (the MCP
	// JSON-RPC endpoint). `/mcp/schema` is a normal package route, not skipped.
	Skip []string
}

func (rd Renderer) owns(path string) bool {
	if path != rd.Prefix && !strings.HasPrefix(path, rd.Prefix+"/") {
		return false
	}
	for _, s := range rd.Skip {
		if path == rd.Prefix+s {
			return false
		}
	}
	return true
}

// Render is the web.Errors.Render hook.
func (rd Renderer) Render(r *web.Request, err error) *web.Response {
	if !rd.owns(r.URL.Path) {
		return nil
	}
	var env *envelope.Error
	var input *web.InputError
	var limited *rate.TooManyAttemptsError
	switch {
	case errors.As(err, &env):
		return envelope.Failure(r, env)
	case errors.As(err, &input):
		fields := map[string][]string{}
		for name, msgs := range input.Fields.All() {
			fields[name] = msgs
		}
		return envelope.Failure(r, envelope.ValidationError("Validation failed", fields))
	case errors.As(err, &limited):
		return envelope.Failure(r, envelope.RateLimited(int64(limited.RetryAfter.Seconds())+1))
	}
	switch web.StatusOf(err) {
	case http.StatusNotFound:
		return envelope.Failure(r, envelope.NewError(404, envelope.ResourceNotFound, "Resource not found"))
	case http.StatusMethodNotAllowed:
		e := envelope.NewError(405, envelope.GeneralError, "Method not allowed")
		e.Allow = allowFrom(err)
		return envelope.Failure(r, e)
	}
	if status := web.StatusOf(err); status >= 400 && status < 500 {
		// The framework's own client errors (oversized body, ...): their
		// message is written for the client.
		message := http.StatusText(status)
		var we *web.Error
		if errors.As(err, &we) && we.Message != "" {
			message = we.Message
		}
		if status == http.StatusBadRequest {
			// A body the framework could not parse.
			return envelope.Failure(r, envelope.NewError(http.StatusUnprocessableEntity, envelope.InvalidRequest, message))
		}
		return envelope.Failure(r, envelope.NewError(status, envelope.GeneralError, message))
	}
	// Anything else is a failure whose details must not reach the client.
	return envelope.Failure(r, envelope.NewError(500, envelope.InternalError, "Internal server error"))
}

// allowFrom reads the Allow header the router put on its 405 error.
func allowFrom(err error) string {
	var we *web.Error
	if errors.As(err, &we) && we.Header != nil {
		return we.Header.Get("Allow")
	}
	return ""
}
