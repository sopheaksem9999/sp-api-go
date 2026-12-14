package handlers

import (
	"net/http"

	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/envelope"
)

// NotFound answers a route whose module is switched off: the same 404 envelope
// as a route that does not exist.
func NotFound(r *web.Request) *web.Response {
	return envelope.Failure(r, envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, "Resource not found"))
}

// Disabled registers the POST routes of a switched-off module as 404 envelopes
// (the generic `{table}` routes would answer them as a reserved name: 405).
func Disabled(route *routing.Router, paths ...string) {
	for _, p := range paths {
		route.Post(p, NotFound)
	}
}
