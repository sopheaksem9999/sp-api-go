package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/sopheak/sp-api-go/access"
	"github.com/sopheak/sp-api-go/crud"
	"github.com/sopheak/sp-api-go/envelope"
	"github.com/sopheak/sp-api-go/modules/bulk"
	"github.com/sopheak/sp-api-go/modules/rpc"
	"github.com/sopheak/sp-api-go/schema"
)

// CRUD serves the generic table endpoints.
type CRUD struct {
	Service   *crud.Service
	RPCPrefix string

	Bulk          *bulk.Service // nil: no bulk routes
	BulkEnabled   bool          // SP_BULK_OPERATIONS
	BulkBodyBytes int64         // body limit of the bulk and upsert routes
	RPC           *rpc.Server   // nil: no RPC routes

	// Access authorizes every table route. Nil serves the routes unauthenticated:
	// the package always sets it.
	Access *access.Gate
	// OwnerColumns are the owner column candidates after a table's own.
	OwnerColumns []string
}

// Routes mounts the table endpoints. Reserved prefixes (mcp, docs, the RPC
// prefix) are registered first by Reserved; the router picks the most specific
// pattern whatever the order, and a request for a reserved name that reaches
// `{table}` is answered by reservedGuard rather than 404 "Dynamic Table".
//
// The router (http.ServeMux) rejects two patterns that overlap without one being
// more specific, and checks every pair on its own: `POST /{table}/upsert` and
// `POST /rpc/{function}` both match `/rpc/upsert`. So the fixed sub-routes of a
// table (`upsert`, later `bulk`; `restore`, `force`) are not registered as
// literal patterns. One wildcard pattern per method and depth takes them
// (`/{table}/{action}`, `/{table}/{id}/{action}`) and dispatches by name.
func (h CRUD) Routes(route *routing.Router) {
	route.Get("/{table}", h.list)
	route.Post("/{table}", h.create)
	// The framework parses the body before the handler runs, so the larger body
	// of a batch has to be a route limit. `upsert` and the mixed `bulk` share this
	// route, so both get it.
	route.Post("/{table}/{action}", h.tableAction).Limits(web.Limits{Body: h.BulkBodyBytes})
	route.Get("/{table}/{id}", h.show)
	route.Put("/{table}/{id}", h.update)
	route.Patch("/{table}/{id}", h.update)
	route.Delete("/{table}/{id}", h.destroy)
	route.Post("/{table}/{id}/{action}", h.recordPost)
	route.Delete("/{table}/{id}/{action}", h.recordDelete)
	route.Get("/{table}/{id}/{action}", h.recordOther)
	route.Put("/{table}/{id}/{action}", h.recordOther)
	route.Patch("/{table}/{id}/{action}", h.recordOther)
	if h.bulkEnabled() {
		// Three segments with a literal middle: more specific than
		// `/{table}/{id}/{action}` and disjoint from `/rpc/{function}`. The mixed
		// `/{table}/bulk` has two segments and would overlap `/rpc/{function}`, so it
		// goes through tableAction.
		route.Post("/{table}/bulk/{op}", h.bulkTyped).Limits(web.Limits{Body: h.BulkBodyBytes})
	}
	h.rpcRoutes(route)
}

// recordOther answers a method no `/{table}/{id}/{action}` route serves: 405 with
// Allow for the known actions, 404 for a path that is nothing.
func (h CRUD) recordOther(r *web.Request) *web.Response {
	if res := h.reservedGuard(r, r.PathValue("table")); res != nil {
		return res
	}
	if r.PathValue("id") == "bulk" && h.bulkEnabled() {
		return methodNotAllowed(r, "POST")
	}
	switch r.PathValue("action") {
	case "restore":
		return methodNotAllowed(r, "POST")
	case "force":
		return methodNotAllowed(r, "DELETE")
	}
	return envelope.Failure(r, envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, "Resource not found"))
}

// tableAction is POST /{table}/{action}: `upsert` and the mixed `bulk`.
func (h CRUD) tableAction(r *web.Request) *web.Response {
	switch r.PathValue("action") {
	case "upsert":
		return h.upsert(r)
	case "bulk":
		return h.bulkMixed(r)
	}
	if res := h.reservedGuard(r, r.PathValue("table")); res != nil {
		return res
	}
	return envelope.Failure(r, envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, "Resource not found"))
}

// recordPost is POST /{table}/{id}/{action}: only `restore` today.
func (h CRUD) recordPost(r *web.Request) *web.Response {
	if r.PathValue("action") == "restore" {
		return h.restore(r)
	}
	if res := h.reservedGuard(r, r.PathValue("table")); res != nil {
		return res
	}
	return envelope.Failure(r, envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, "Resource not found"))
}

// recordDelete is DELETE /{table}/{id}/{action}: only `force` today.
func (h CRUD) recordDelete(r *web.Request) *web.Response {
	if r.PathValue("action") == "force" {
		return h.forceDestroy(r)
	}
	if res := h.reservedGuard(r, r.PathValue("table")); res != nil {
		return res
	}
	return envelope.Failure(r, envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, "Resource not found"))
}

// fail renders an envelope error, and hands anything else to the framework's
// error pipeline (which reports it and renders a generic 500).
func fail(r *web.Request, err error) *web.Response {
	var env *envelope.Error
	if errors.As(err, &env) {
		return envelope.Failure(r, env)
	}
	return web.Fail(err)
}

// reservedGuard answers a request that names a reserved path segment but a
// method (or sub-path) no reserved route serves: 405 with Allow, never a 404
// for a table called "mcp".
func (h CRUD) reservedGuard(r *web.Request, table string) *web.Response {
	switch table {
	case "mcp":
		return methodNotAllowed(r, "POST")
	case "docs":
		return methodNotAllowed(r, "GET")
	case h.RPCPrefix:
		return notFoundResponse(r)
	}
	return nil
}

func methodNotAllowed(r *web.Request, allow string) *web.Response {
	e := envelope.NewError(http.StatusMethodNotAllowed, envelope.GeneralError, "Method not allowed")
	e.Allow = allow
	return envelope.Failure(r, e)
}

// resolve finds the table of the request, authorizes every action the route
// performs, and builds the caller. The order is PHP's: the table must exist
// (404), then the principal (401), then the permission (403). A viewOwn holder
// gets a Caller restricted to their own rows.
func (h CRUD) resolve(r *web.Request, actions ...access.Action) (*schema.TableSchema, crud.Caller, *web.Response) {
	name := r.PathValue("table")
	if res := h.reservedGuard(r, name); res != nil {
		return nil, crud.Caller{}, res
	}
	t, ok := h.Service.Tables().Get(name)
	if !ok {
		return nil, crud.Caller{}, envelope.Failure(r, envelope.NewError(
			http.StatusNotFound, envelope.ResourceNotFound, fmt.Sprintf("Dynamic Table [%s] not found.", name)))
	}
	tenant, _ := TenantID(r.Context())
	caller := crud.Caller{TenantID: tenant, ActorID: crud.ActorFrom(r.Context())}
	if h.Access == nil {
		return t, caller, nil
	}
	rules := access.RulesFor(t)
	for _, a := range actions {
		if disabled(t, a) {
			return nil, crud.Caller{}, envelope.Failure(r, forbidden())
		}
		decision, err := h.Access.Decide(r.Context(), rules, a)
		if err != nil {
			return nil, crud.Caller{}, fail(r, err)
		}
		switch decision {
		case access.Unauthenticated:
			return nil, crud.Caller{}, envelope.Failure(r, unauthenticated())
		case access.Forbidden:
			return nil, crud.Caller{}, envelope.Failure(r, forbidden())
		}
	}
	if p, ok := h.Access.Principal(r.Context()); ok {
		caller.ActorID = p.ID()
	}
	own, err := h.ownerScope(r.Context(), t)
	if err != nil {
		return nil, crud.Caller{}, fail(r, err)
	}
	caller.Own = own
	caller.ReadGuard = h.readGuard
	return t, caller, nil
}

// readGuard authorizes the read of a related table an include touches: the same
// 401 / 403 as a direct read, and the view-own restriction of that table.
func (h CRUD) readGuard(ctx context.Context, t *schema.TableSchema) (*crud.OwnerScope, error) {
	if h.Access == nil {
		return nil, nil
	}
	decision, err := h.Access.Decide(ctx, access.RulesFor(t), access.View)
	if err != nil {
		return nil, err
	}
	switch decision {
	case access.Unauthenticated:
		return nil, unauthenticated()
	case access.Forbidden:
		return nil, forbidden()
	}
	return h.ownerScope(ctx, t)
}

// ownerScope is the own-records restriction of the signed-in caller on t, or
// nil. A table that declares no owner column is never restricted (PHP).
func (h CRUD) ownerScope(ctx context.Context, t *schema.TableSchema) (*crud.OwnerScope, error) {
	owner, restricted, err := h.Access.OwnScope(ctx, access.RulesFor(t))
	if err != nil || !restricted {
		return nil, err
	}
	column := crud.OwnerColumn(t, h.OwnerColumns)
	if column == "" {
		return nil, nil
	}
	return &crud.OwnerScope{Table: t.Name(), Column: column, Owner: owner}, nil
}

func unauthenticated() *envelope.Error {
	return envelope.NewError(http.StatusUnauthorized, envelope.InvalidAccess, "Unauthenticated")
}

func forbidden() *envelope.Error {
	return envelope.NewError(http.StatusForbidden, envelope.PermissionDenied, "Forbidden")
}

// body reads the JSON request body with numbers kept exact. An empty body is an
// empty object; malformed JSON is 422.
func body(r *web.Request) (any, *envelope.Error, error) {
	invalid := envelope.NewError(http.StatusUnprocessableEntity, envelope.InvalidRequest, "The request body must be valid JSON.")
	peek, err := r.PeekBody(1)
	if err == nil && len(peek) == 0 {
		return map[string]any{}, nil, nil
	}
	var raw json.RawMessage
	if err == nil {
		err = r.JSONInto(&raw)
	}
	if err != nil {
		// The framework reports a malformed or unreadable body as 400; oversize
		// (413) and the like pass through to the error pipeline.
		if we, ok := errors.AsType[*web.Error](err); ok && we.Status == http.StatusBadRequest {
			return nil, invalid, nil
		}
		return nil, nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, invalid, nil
	}
	return crud.NormalizeInput(v), nil, nil
}

func objectBody(r *web.Request) (map[string]any, *web.Response) {
	v, verr, err := body(r)
	if err != nil {
		return nil, fail(r, err)
	}
	if verr != nil {
		return nil, envelope.Failure(r, verr)
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, envelope.Failure(r, envelope.NewError(http.StatusUnprocessableEntity, envelope.InvalidRequest, "Payload must be a JSON object"))
	}
	return obj, nil
}

func (h CRUD) list(r *web.Request) *web.Response {
	t, caller, res := h.resolve(r, access.View)
	if res != nil {
		return res
	}
	page, err := h.Service.List(r.Context(), t, caller, r.URL.Query())
	if err != nil {
		return fail(r, err)
	}
	out := envelope.OK(r, http.StatusOK, page.Rows, page.Meta)
	for k, v := range page.Headers {
		out = out.WithHeader(k, v)
	}
	return out
}

func (h CRUD) show(r *web.Request) *web.Response {
	t, caller, res := h.resolve(r, access.View)
	if res != nil {
		return res
	}
	row, err := h.Service.Show(r.Context(), t, caller, r.PathValue("id"), r.URL.Query())
	if err != nil {
		return fail(r, err)
	}
	out := envelope.OK(r, http.StatusOK, row, nil)
	if col := t.Version(); col != "" {
		if v, ok := row[col]; ok && v != nil {
			out = out.WithHeader("ETag", fmt.Sprintf(`"%v"`, v))
		}
	}
	return out
}

func (h CRUD) create(r *web.Request) *web.Response {
	t, caller, res := h.resolve(r, access.Create)
	if res != nil {
		return res
	}
	payload, res := objectBody(r)
	if res != nil {
		return res
	}
	row, err := h.Service.Create(r.Context(), t, caller, payload)
	if err != nil {
		return fail(r, err)
	}
	return envelope.OK(r, http.StatusOK, row, nil)
}

func (h CRUD) update(r *web.Request) *web.Response {
	t, caller, res := h.resolve(r, access.Update)
	if res != nil {
		return res
	}
	payload, res := objectBody(r)
	if res != nil {
		return res
	}
	row, err := h.Service.Update(r.Context(), t, caller, r.PathValue("id"), payload, r.Header.Get("If-Match"))
	if err != nil {
		return fail(r, err)
	}
	return envelope.OK(r, http.StatusOK, row, nil)
}

func (h CRUD) destroy(r *web.Request) *web.Response {
	if v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("force"))); v == "1" || v == "true" || v == "on" || v == "yes" {
		return h.forceDestroy(r)
	}
	t, caller, res := h.resolve(r, access.Delete)
	if res != nil {
		return res
	}
	n, err := h.Service.Delete(r.Context(), t, caller, r.PathValue("id"))
	if err != nil {
		return fail(r, err)
	}
	return envelope.OK(r, http.StatusOK, map[string]any{"deleted": n}, nil)
}

func (h CRUD) forceDestroy(r *web.Request) *web.Response {
	t, caller, res := h.resolve(r, access.ForceDelete)
	if res != nil {
		return res
	}
	n, err := h.Service.ForceDelete(r.Context(), t, caller, r.PathValue("id"))
	if err != nil {
		return fail(r, err)
	}
	return envelope.OK(r, http.StatusOK, map[string]any{"deleted": n}, nil)
}

func (h CRUD) restore(r *web.Request) *web.Response {
	t, caller, res := h.resolve(r, access.Restore)
	if res != nil {
		return res
	}
	n, err := h.Service.Restore(r.Context(), t, caller, r.PathValue("id"))
	if err != nil {
		return fail(r, err)
	}
	return envelope.OK(r, http.StatusOK, map[string]any{"restored": n}, nil)
}

func (h CRUD) upsert(r *web.Request) *web.Response {
	t, caller, res := h.resolve(r, access.Create, access.Update)
	if res != nil {
		return res
	}
	matchOn := crud.SplitMatchOn(r.URL.Query().Get("match_on"))
	payload, verr, err := body(r)
	if err != nil {
		return fail(r, err)
	}
	if verr != nil {
		return envelope.Failure(r, verr)
	}
	data, err := h.Service.Upsert(r.Context(), t, caller, matchOn, payload)
	if err != nil {
		return fail(r, err)
	}
	return envelope.OK(r, http.StatusOK, data, nil)
}

// disabled reports whether the table switched the action off (schema.Disable).
func disabled(t *schema.TableSchema, a access.Action) bool {
	switch a {
	case access.ForceDelete:
		return t.IsDisabled(string(access.Delete))
	}
	return t.IsDisabled(string(a))
}
