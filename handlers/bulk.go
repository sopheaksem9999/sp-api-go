package handlers

import (
	"net/http"
	"strings"

	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/modules/bulk"
)

func (h CRUD) bulkEnabled() bool { return h.Bulk != nil && h.BulkEnabled }

// bulkMixed is POST /{table}/bulk.
func (h CRUD) bulkMixed(r *web.Request) *web.Response {
	if !h.bulkEnabled() {
		return notFoundResponse(r)
	}
	t, caller, res := h.resolve(r, access.Create, access.Update, access.Delete)
	if res != nil {
		return res
	}
	if !bulk.Allowed(t) {
		return notFoundResponse(r)
	}
	payload, verr, err := body(r)
	if err != nil {
		return fail(r, err)
	}
	if verr != nil {
		return envelope.Failure(r, verr)
	}
	result, err := h.Bulk.Mixed(r.Context(), t, caller, payload, r.URL.Query())
	if err != nil {
		return fail(r, err)
	}
	return envelope.OK(r, http.StatusOK, result.Data, result.Meta)
}

// bulkTyped is POST /{table}/bulk/{op}.
func (h CRUD) bulkTyped(r *web.Request) *web.Response {
	op := bulk.Op(r.PathValue("op"))
	if !h.bulkEnabled() || (op != bulk.Create && op != bulk.Update && op != bulk.Delete && op != bulk.Upsert) {
		return notFoundResponse(r)
	}
	t, caller, res := h.resolve(r, bulkActions(op)...)
	if res != nil {
		return res
	}
	if !bulk.Allowed(t) {
		return notFoundResponse(r)
	}
	payload, verr, err := body(r)
	if err != nil {
		return fail(r, err)
	}
	if verr != nil {
		return envelope.Failure(r, verr)
	}
	if h.BulkAsync != nil && op != bulk.Upsert && asyncRequested(r) {
		items, verr := h.Bulk.Prepare(t, op, payload)
		if verr != nil {
			return envelope.Failure(r, verr)
		}
		if err := h.BulkAsync(r.Context(), t, caller, op, items); err != nil {
			return fail(r, err)
		}
		return envelope.OK(r, http.StatusAccepted, map[string]any{
			"status": "queued", "message": "Bulk operation queued for processing"}, nil)
	}
	result, err := h.Bulk.Typed(r.Context(), t, caller, op, payload, r.URL.Query())
	if err != nil {
		return fail(r, err)
	}
	return envelope.OK(r, http.StatusOK, result.Data, result.Meta)
}

// asyncRequested is PHP `$request->boolean('async') || $request->header(
// 'X-Async-Process')`: the query flag is a boolean string, the header is truthy
// when it is neither empty nor "0".
func asyncRequested(r *web.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("async"))) {
	case "1", "true", "on", "yes":
		return true
	}
	h := r.Header.Get("X-Async-Process")
	return h != "" && h != "0"
}

func notFoundResponse(r *web.Request) *web.Response {
	return envelope.Failure(r, envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, "Resource not found"))
}

// bulkActions are the actions a typed bulk route needs (PHP: upsert needs create
// and update).
func bulkActions(op bulk.Op) []access.Action {
	switch op {
	case bulk.Create:
		return []access.Action{access.Create}
	case bulk.Update:
		return []access.Action{access.Update}
	case bulk.Delete:
		return []access.Action{access.Delete}
	}
	return []access.Action{access.Create, access.Update}
}
