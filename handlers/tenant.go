package handlers

import (
	"context"
	"net/http"

	"go.laravel.com/log"
	"go.laravel.com/web"

	"github.com/sopheak/sp-api-go/envelope"
)

type tenantKey struct{}

// TenantID returns the tenant resolved from the request header.
func TenantID(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(tenantKey{}).(string)
	return id, ok && id != ""
}

// Tenant resolves the tenant header into the request context and the log
// context. When required is true a missing header is 10001.
func Tenant(header string, required bool) web.Middleware {
	return web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		id := r.Header.Get(header)
		if id == "" {
			if required {
				return envelope.Failure(r, envelope.NewError(http.StatusBadRequest, envelope.InvalidTenantID, "Tenant ID is required"))
			}
			return next(r)
		}
		ctx := context.WithValue(r.Context(), tenantKey{}, id)
		ctx = log.With(ctx, "tenant_id", id)
		return next(r.WithContext(ctx))
	})
}
