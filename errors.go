package spapi

import (
	"context"
	"log/slog"

	"go.laravel.com/web"
)

func webErrors(r interface {
	Render(*web.Request, error) *web.Response
}) web.Errors {
	return web.Errors{Render: r.Render}
}

// logAuthorizeError records an Authorizer failure used where only a bool can be
// returned (RPC permissions); the caller is denied (fail closed).
func logAuthorizeError(ctx context.Context, err error) {
	slog.ErrorContext(ctx, "sp-api: authorizer failed", "error", err)
}
