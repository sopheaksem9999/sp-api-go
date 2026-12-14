package handlers

import (
	"context"
	"net/http"
	"strings"

	"go.laravel.com/log"
	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/events"
)

type tenantKey struct{}

// TenantID returns the tenant resolved from the request header.
func TenantID(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(tenantKey{}).(string)
	return id, ok && id != ""
}

// WithTenant records the tenant on ctx as the Tenant middleware does, for a
// caller that has no request (the MCP stdio command).
func WithTenant(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, tenantKey{}, id)
}

// signedPreview is a request for a signed attachment preview URL: it carries its
// tenant (`?tenant=`) and signature in the query, and PHP's route needs no
// X-Tenant-ID header. The tenant is still required by the record service for
// any tenant-scoped lookup, and the signature is verified before any lookup.
func signedPreview(r *web.Request) bool {
	return r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/preview") && r.URL.Query().Has("signature")
}

// Tenant resolves the tenant header into the request context and the log
// context. When required is true a missing header is 10001.
func Tenant(header string, required bool) web.Middleware {
	return web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		r = r.WithContext(events.WithRequestInfo(r.Context(), events.RequestInfo{
			IP: r.IP(), UserAgent: r.Header.Get("User-Agent"), RequestID: r.ID(),
		}))
		id := r.Header.Get(header)
		if id == "" {
			if required && !signedPreview(r) {
				return envelope.Failure(r, envelope.NewError(http.StatusBadRequest, envelope.InvalidTenantID, "Tenant ID is required"))
			}
			return next(r)
		}
		ctx := context.WithValue(r.Context(), tenantKey{}, id)
		ctx = log.With(ctx, "tenant_id", id)
		return next(r.WithContext(ctx))
	})
}
