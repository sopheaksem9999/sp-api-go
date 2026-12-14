package handlers_test

import (
	"testing"

	"go.laravel.com/laraveltest"

	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
)

func TestReservedPrefixWrongMethodReturns405Envelope(t *testing.T) {
	app := testapp.New(t)
	app.Get("/api/v1/mcp/schema").
		AssertMethodNotAllowed().
		AssertHeader("Allow", "POST").
		AssertJSONPath("success", false).
		AssertJSONPath("error_code", float64(10000)).
		AssertJSONStructure(map[string]any{"meta": []string{"request_id", "timestamp"}})
}

func TestUnknownPathUnderPrefixIs404Envelope(t *testing.T) {
	app := testapp.New(t)
	app.Get("/api/v1/nonexistent/anything/else").
		AssertNotFound().
		AssertJSONPath("success", false).
		AssertJSONPath("error_code", float64(10009))
}

func TestRequestIDEchoedInMetaAndHeader(t *testing.T) {
	app := testapp.New(t)
	app.WithHeader("X-Request-ID", "req-abc.123").Get("/api/v1/mcp/schema").
		AssertHeader("X-Request-Id", "req-abc.123").
		AssertJSONPath("meta.request_id", "req-abc.123")
}

func TestHostRoutesKeepLaravelErrors(t *testing.T) {
	app := testapp.New(t)
	res := app.WithHeader("Accept", "application/json").Get("/api/host/missing").AssertNotFound()
	res.AssertJSONMissingPath("error_code")
}

func TestTenantRequiredWhenEnabled(t *testing.T) {
	app := testapp.New(t, laraveltest.Env(map[string]string{"SP_ENABLE_TENANT_ID": "true"}))
	app.Post("/api/v1/mcp/schema", nil).
		AssertBadRequest().
		AssertJSONPath("error_code", float64(10001))
}
