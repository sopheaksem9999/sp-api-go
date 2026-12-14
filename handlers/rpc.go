package handlers

import (
	"strings"

	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/modules/rpc"
)

// rpcCall resolves the path and the tenant and hands the call to the RPC
// server, which checks authentication first.
func (h CRUD) rpcCall(scope rpc.Scope) web.Handler {
	return func(r *web.Request) *web.Response {
		return h.serveRPC(r, scope, r.PathValue("table"), r.PathValue("id"), r.PathValue("function"), extraSegments(r))
	}
}

// rpcFour is the one pattern of four segments, `/{table}/{a}/{b}/{function}`.
// Two patterns, `/{table}/{id}/{rpc}/{function}` (record scope) and
// `/{table}/{rpc}/{function}/{s1}` (table scope, one extra segment), both match
// `/t/rpc/rpc/x` with neither more specific, and the router rejects the pair.
// So one wildcard takes both and tells them apart by where the RPC prefix is.
// Record scope wins when both positions hold it.
func (h CRUD) rpcFour(r *web.Request) *web.Response {
	a, b, fn := r.PathValue("a"), r.PathValue("b"), r.PathValue("function")
	switch {
	case b == h.RPCPrefix:
		return h.serveRPC(r, rpc.Record, r.PathValue("table"), a, fn, nil)
	case a == h.RPCPrefix:
		return h.serveRPC(r, rpc.Table, r.PathValue("table"), "", b, []string{fn})
	}
	return envelope.Failure(r, envelope.NewError(404, envelope.ResourceNotFound, "Resource not found"))
}

func (h CRUD) serveRPC(r *web.Request, scope rpc.Scope, table, id, function string, extra []string) *web.Response {
	if hook := h.TableRPC[table]; hook != nil && scope == rpc.Table {
		if res := hook(r, h, function, extra); res != nil {
			return res
		}
	}
	tenant, _ := TenantID(r.Context())
	actor := crud.ActorFrom(r.Context())
	var own *crud.OwnerScope
	if h.Access != nil {
		actor = ""
		if p, ok := h.Access.Principal(r.Context()); ok {
			actor = p.ID()
		}
		if t, ok := h.Service.Tables().Get(table); ok && scope == rpc.Record && actor != "" {
			var err error
			if own, err = h.ownerScope(r.Context(), t); err != nil {
				return fail(r, err)
			}
		}
	}
	call := rpc.Call{
		Request:  r,
		Scope:    scope,
		Table:    table,
		ID:       id,
		Function: function,
		Extra:    extra,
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
	tableRoute := route.Match(rpc.DefaultMethods, "/{table}/"+p+"/{function}", h.rpcCall(rpc.Table))
	if h.UploadLimit > 0 {
		// A module that takes file uploads on its table functions (attachments)
		// needs a body limit above the framework's default.
		tableRoute.Limits(web.Limits{Body: h.UploadLimit, Uploads: h.UploadLimit})
	}
	route.Match(rpc.DefaultMethods, "/{table}/{a}/{b}/{function}", h.rpcFour)
	// Table functions with path parameters (audit `field-timeline/{type}/{id}/{field}`);
	// one extra segment is rpcFour's.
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
