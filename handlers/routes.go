package handlers

import (
	"net/http"

	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/sopheak/sp-api-go/envelope"
)

// notImplemented answers reserved routes until their task lands.
func notImplemented(r *web.Request) *web.Response {
	return envelope.Failure(r, envelope.NewError(http.StatusNotImplemented, envelope.GeneralError, "Not implemented"))
}

// Reserved registers the fixed routes that later tasks fill in (the docs routes
// are real: see modules/openapi). They exist now
// so a wrong method on them is a 405 envelope with Allow, and so the router
// resolves them before the generic `{table}` patterns.
func Reserved(route *routing.Router) {
	route.Post("/mcp/schema", notImplemented)
	route.Post("/mcp", notImplemented)
}
