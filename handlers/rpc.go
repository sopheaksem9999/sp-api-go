package handlers

import (
	"strings"

	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/sopheak/sp-api-go/crud"
	"github.com/sopheak/sp-api-go/envelope"
	"github.com/sopheak/sp-api-go/modules/rpc"
)

// rpcCall resolves the path and the tenant and hands the call to the RPC
// server, which checks authentication first.
func (h CRUD) rpcCall(scope rpc.Scope) web.Handler {
	return func(r *web.Request) *web.Response {
		tenant, _ := TenantID(r.Context())
		actor := crud.ActorFrom(r.Context())
		var own *crud.OwnerScope
		if h.Access != nil {
			actor = ""
			if p, ok := h.Access.Principal(r.Context()); ok {
				actor = p.ID()
			}
			if t, ok := h.Service.Tables().Get(r.PathValue("table")); ok && scope == rpc.Record && actor != "" {
				var err error
				if own, err = h.ownerScope(r.Context(), t); err != nil {
					return fail(r, err)
				}
			}
		}
		call := rpc.Call{
			Request:  r,
			Scope:    scope,
			Table:    r.PathValue("table"),
			ID:       r.PathValue("id"),
			Function: r.PathValue("function"),
			Extra:    extraSegments(r),
			Tenant:   tenant,
			Actor:    actor,
			Own:      own,
		}
		// A JSON body is decoded for the handler; other bodies stay on the request.
		if strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "json") {
			call.Body = func() (any, *envelope.Error, error) { return body(r) }
		}
		res, err := h.RPC.Serve(call)
		if err != nil {
			return fail(r, err)
		}
		return res
	}
}

// rpcRoutes mounts the three scopes for every method a function may take.
// `/{table}/{rpc}/{fn}` is strictly more specific than `/{table}/{id}/{action}`,
// and `/{rpc}/{fn}` than `/{table}/{id}`, so the router (which compares every
// pair of patterns) accepts them beside the CRUD routes.
func (h CRUD) rpcRoutes(route *routing.Router) {
	if h.RPC == nil || h.RPCPrefix == "" {
		return
	}
	p := h.RPCPrefix
	route.Match(rpc.DefaultMethods, "/"+p+"/{function}", h.rpcCall(rpc.Global))
	route.Match(rpc.DefaultMethods, "/{table}/"+p+"/{function}", h.rpcCall(rpc.Table))
	route.Match(rpc.DefaultMethods, "/{table}/{id}/"+p+"/{function}", h.rpcCall(rpc.Record))
	// Table functions with path parameters (audit `field-timeline/{type}/{id}/{field}`).
	// One and two extra segments would overlap `/{table}/{id}/{rpc}/{function}`
	// and are not offered; the router rejects patterns where neither is more
	// specific.
	route.Match(rpc.DefaultMethods, "/{table}/"+p+"/{function}/{s1}/{s2}", h.rpcCall(rpc.Table))
	route.Match(rpc.DefaultMethods, "/{table}/"+p+"/{function}/{s1}/{s2}/{s3}", h.rpcCall(rpc.Table))
}

func extraSegments(r *web.Request) []string {
	var out []string
	for _, k := range []string{"s1", "s2", "s3"} {
		v := r.PathValue(k)
		if v == "" {
			break
		}
		out = append(out, v)
	}
	return out
}
