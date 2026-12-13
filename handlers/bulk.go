package handlers

import (
	"net/http"

	"go.laravel.com/web"

	"github.com/sopheak/sp-api-go/envelope"
	"github.com/sopheak/sp-api-go/modules/bulk"
)

func (h CRUD) bulkEnabled() bool { return h.Bulk != nil && h.BulkEnabled }

// bulkMixed is POST /{table}/bulk.
func (h CRUD) bulkMixed(r *web.Request) *web.Response {
	if !h.bulkEnabled() {
		return notFoundResponse(r)
	}
	t, caller, res := h.resolve(r)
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
	t, caller, res := h.resolve(r)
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
	result, err := h.Bulk.Typed(r.Context(), t, caller, op, payload, r.URL.Query())
	if err != nil {
		return fail(r, err)
	}
	return envelope.OK(r, http.StatusOK, result.Data, result.Meta)
}

func notFoundResponse(r *web.Request) *web.Response {
	return envelope.Failure(r, envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, "Resource not found"))
}
