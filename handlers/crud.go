package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/modules/bulk"
	"github.com/sopheaksem9999/sp-api-go/modules/rpc"
	"github.com/sopheaksem9999/sp-api-go/querycache"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// TableHook serves the table-scope call fn (with its extra path segments) of one
// table, or returns nil to leave the call to the function registry.
type TableHook func(r *web.Request, h CRUD, fn string, extra []string) *web.Response

// CRUD serves the generic table endpoints.
type CRUD struct {
	Service   *crud.Service
	RPCPrefix string

	Bulk          *bulk.Service // nil: no bulk routes
	BulkEnabled   bool          // SP_BULK_OPERATIONS
	BulkBodyBytes int64         // body limit of the bulk and upsert routes
	// BulkAsync queues a validated typed bulk create, update or delete for
	// `?async=1` / `X-Async-Process` (PHP ProcessBulkOperationJob). Nil runs
	// every batch inline.
	BulkAsync func(ctx context.Context, t *schema.TableSchema, c crud.Caller, op bulk.Op, items []any) error
	RPC       *rpc.Server // nil: no RPC routes

	// Access authorizes every table route. Nil serves the routes unauthenticated:
	// the package always sets it.
	Access *access.Gate
	// OwnerColumns are the owner column candidates after a table's own.
	OwnerColumns []string

	// Cache serves and stores the list and show reads of the tables that opted
	// in (nil: no caching). Debug turns on the X-Debug diagnostics.
	Cache *querycache.Service
	Debug bool

	// TableRPC lets a module answer the table-scope calls of its own table
	// (`/{table}/{rpc}/...`) before the function registry: the hook returns nil
	// for a call it does not serve. It exists for routes the registry cannot
	// describe (`{id}/view`, one extra segment after a `{param}` name).
	TableRPC map[string]TableHook
	// UploadLimit, when above zero, is the request body limit of the table
	// function route (`/{table}/{rpc}/{function}`), for a TableRPC module that
	// takes uploads.
	UploadLimit int64

	// DocsEnabled says the `docs` prefix is the documentation (a table named
	// `docs` is then unreachable); without it `docs` is an ordinary table name.
	DocsEnabled bool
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
		if h.DocsEnabled {
			return methodNotAllowed(r, "GET")
		}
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
	return h.authorize(r, name, false, actions...)
}

// Authorize is resolve for a function a module serves itself on table name: the
// same 404, 401, 403 order and the same own-records caller. The `disable`
// switches of the table do not apply (a module that turns off the generic
// create still serves its own upload).
func (h CRUD) Authorize(r *web.Request, name string, actions ...access.Action) (*schema.TableSchema, crud.Caller, *web.Response) {
	return h.authorize(r, name, true, actions...)
}

func (h CRUD) authorize(r *web.Request, name string, ownRoute bool, actions ...access.Action) (*schema.TableSchema, crud.Caller, *web.Response) {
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
		if !ownRoute && disabled(t, a) {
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
	ctx, stats, key, cacheable := h.cacheStart(r, t, caller, "list", "")
	var rows any
	var meta map[string]any
	var headers map[string]string
	if hit, ok := h.cacheLoad(ctx, key, cacheable); ok {
		rows, meta, headers = hit.Data, hit.Meta, hit.Headers
	} else {
		page, err := h.Service.List(ctx, t, caller, r.URL.Query())
		if err != nil {
			return fail(r, err)
		}
		rows, meta, headers = page.Rows, page.Meta, page.Headers
		h.cacheStore(ctx, t, key, cacheable, &querycache.Entry{Data: page.Rows, Meta: page.Meta, Headers: page.Headers})
	}
	out := envelope.OK(r, http.StatusOK, rows, debugMeta(meta, stats))
	for k, v := range headers {
		out = out.WithHeader(k, v)
	}
	return out
}

func (h CRUD) show(r *web.Request) *web.Response {
	t, caller, res := h.resolve(r, access.View)
	if res != nil {
		return res
	}
	ctx, stats, key, cacheable := h.cacheStart(r, t, caller, "show", r.PathValue("id"))
	var row map[string]any
	if hit, ok := h.cacheLoad(ctx, key, cacheable); ok {
		row, _ = hit.Data.(map[string]any)
	}
	if row == nil {
		var err error
		row, err = h.Service.Show(ctx, t, caller, r.PathValue("id"), r.URL.Query())
		if err != nil {
			return fail(r, err)
		}
		h.cacheStore(ctx, t, key, cacheable, &querycache.Entry{Data: row})
	}
	out := envelope.OK(r, http.StatusOK, row, debugMeta(nil, stats))
	if col := t.Version(); col != "" {
		if v, ok := row[col]; ok && v != nil {
			out = out.WithHeader("ETag", fmt.Sprintf(`"%v"`, v))
		}
	}
	return out
}

// cacheStart prepares a cached read: the context that collects the X-Debug
// stats and, for a table that caches, the key. Authorization has already run.
func (h CRUD) cacheStart(r *web.Request, t *schema.TableSchema, c crud.Caller, kind, id string) (context.Context, *querycache.Stats, string, bool) {
	ctx := r.Context()
	var stats *querycache.Stats
	if h.Debug && isTruthy(r.Header.Get("X-Debug")) {
		ctx, stats = querycache.WithStats(ctx)
	}
	if h.Cache == nil {
		return ctx, stats, "", false
	}
	req := querycache.Request{
		Kind: kind, Table: t, ID: id, Query: r.URL.Query(), Authed: c.ActorID != "",
		TenantScoped: h.Service.TenantScoped(t), TenantID: c.TenantID,
	}
	if c.Own != nil && c.Own.Table == t.Name() {
		req.OwnerToken = c.Own.Column + "=" + c.Own.Owner
	}
	if !h.Cache.Cacheable(req) {
		return ctx, stats, "", false
	}
	key, err := h.Cache.Key(ctx, req)
	if err != nil {
		slog.ErrorContext(ctx, "sp-api: query cache key failed", "error", err)
		return ctx, stats, "", false
	}
	return ctx, stats, key, true
}

func (h CRUD) cacheLoad(ctx context.Context, key string, cacheable bool) (*querycache.Entry, bool) {
	if !cacheable {
		return nil, false
	}
	return h.Cache.Load(ctx, key)
}

func (h CRUD) cacheStore(ctx context.Context, t *schema.TableSchema, key string, cacheable bool, e *querycache.Entry) {
	if !cacheable {
		return
	}
	if err := h.Cache.Store(ctx, key, e, h.Cache.TTLFor(t)); err != nil {
		slog.ErrorContext(ctx, "sp-api: query cache store failed", "error", err)
	}
}

// debugMeta adds the X-Debug diagnostics (`meta.debug.cache_stats`) to meta.
func debugMeta(meta map[string]any, stats *querycache.Stats) map[string]any {
	if stats == nil {
		return meta
	}
	out := make(map[string]any, len(meta)+1)
	for k, v := range meta {
		out[k] = v
	}
	out["debug"] = map[string]any{"cache_stats": stats.Map()}
	return out
}

func isTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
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
