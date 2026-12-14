package rpc_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/modules/rpc"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

func describe(c *rpc.Context) (any, error) {
	return map[string]any{
		"function": c.Function, "table": c.Table, "id": c.ID, "method": c.Method,
		"tenant": c.TenantID(), "actor": c.ActorID(), "params": c.Params(), "record": c.Record != nil,
		"body": c.Body, "q": c.Query.Get("q"),
	}, nil
}

func configure(r *spapi.Registry) {
	r.RegisterGlobalRPC("ping", func(*rpc.Context) (any, error) { return "pong", nil }, rpc.Public())
	r.RegisterGlobalRPC("whoami", describe)
	r.RegisterTableRPC("orders", "{code}", describe, rpc.Methods("GET"))
	r.RegisterGlobalRPC("post_only", describe, rpc.Methods("POST"), rpc.Public())
	r.RegisterGlobalRPC("secret", describe, rpc.Public(), rpc.Permissions("admin"))
	r.RegisterGlobalRPC("refuse", func(*rpc.Context) (any, error) {
		return nil, envelope.NewError(http.StatusUnprocessableEntity, envelope.InvalidRequest, "nope")
	})
	r.RegisterGlobalRPC("explode", func(*rpc.Context) (any, error) {
		return nil, errors.New(`pq: relation "secrets" does not exist at /srv/app/db.go:12`)
	})
	r.RegisterGlobalRPC("raw", func(*rpc.Context) (any, error) { return web.Text("plain").WithStatus(202), nil })
	r.RegisterTableRPC("accounts", "stats", func(c *rpc.Context) (any, error) {
		_, err := c.Records().Create(c.Context(), mustTable(c, "accounts"), c.Caller(), map[string]any{"name": "from rpc", "email": "r@x.test"})
		return map[string]any{"created": err == nil}, err
	})
	r.RegisterTableRPC("accounts", "describe", describe)
	r.RegisterTableRPC("accounts", "public_info", describe, rpc.Public())
	r.RegisterTableRPC("notes", "describe", describe)
	r.RegisterRecordRPC("notes", "describe", describe)
	r.RegisterRecordRPC("accounts", "describe", describe)
	r.AuthorizeRPC(func(_ context.Context, actor string, perms []string) bool {
		return actor == "admin" && len(perms) == 1 && perms[0] == "admin"
	})
}

func mustTable(c *rpc.Context, name string) *schema.TableSchema {
	t, _ := c.Records().Tables().Get(name)
	return t
}

func app(t *testing.T, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	client := testapp.AutoConfigured(t, testapp.Tables(), configure, with...)
	testapp.CreateTables(t, client)
	return client
}

func as(client *laraveltest.Client, actor string) *laraveltest.Client {
	return client.WithContext(func(ctx context.Context) context.Context { return crud.WithActor(ctx, actor) })
}

func TestGuestsGetTheSame401ForEverythingNotPublic(t *testing.T) {
	client := app(t)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v1/rpc/whoami"},         // protected
		{"GET", "/api/v1/rpc/missing"},        // unknown function
		{"GET", "/api/v1/rpc/secret"},         // public but needs a permission
		{"GET", "/api/v1/accounts/rpc/stats"}, // protected table function
		{"GET", "/api/v1/ghosts/rpc/stats"},   // unknown table
		{"GET", "/api/v1/accounts/1/rpc/describe"},
		{"GET", "/api/v1/accounts/rpc/missing"},
	} {
		res := client.Do(mustRequest(t, c.method, c.path)).AssertStatus(401)
		res.AssertJSONPath("error_code", float64(10002)).AssertJSONPath("message", "Authentication required")
	}
	client.Get("/api/v1/rpc/ping").AssertOK().AssertJSONPath("data", "pong")
	client.Get("/api/v1/accounts/rpc/public_info").AssertOK()
	client.Get("/api/v1/ghosts/rpc/public_info").AssertStatus(401)
}

func TestAuthenticatedCallsGetTheRealAnswers(t *testing.T) {
	client := as(app(t), "7")
	client.PostJSON("/api/v1/rpc/missing", nil).AssertNotFound().AssertJSONPath("error_code", float64(10009)).
		AssertJSONPath("message", "Function 'missing' not found")
	client.Get("/api/v1/accounts/rpc/missing").AssertNotFound().AssertJSONPath("message", "Function 'missing' not found for table 'accounts'")
	client.Get("/api/v1/ghosts/rpc/stats").AssertNotFound()
	client.Get("/api/v1/accounts/99/rpc/describe").AssertNotFound()
}

func TestGlobalFunctionContext(t *testing.T) {
	client := as(app(t), "7")
	client.WithHeader("X-Tenant-ID", "5").PostJSON("/api/v1/rpc/whoami?q=1", map[string]any{"a": 1, "tenant_id": 99}).AssertOK().
		AssertJSONPath("data.function", "whoami").AssertJSONPath("data.actor", "7").AssertJSONPath("data.tenant", "5").
		AssertJSONPath("data.method", "POST").AssertJSONPath("data.q", "1").AssertJSONPath("data.body.a", float64(1))
}

func TestPatternFunctionBindsParams(t *testing.T) {
	client := as(app(t), "7")
	client.Get("/api/v1/orders/rpc/abc").AssertOK().AssertJSONPath("data.params.code", "abc")
}

func TestMethodsAreChecked(t *testing.T) {
	client := app(t)
	client.Get("/api/v1/rpc/post_only").AssertMethodNotAllowed().AssertHeader("Allow", "POST").AssertJSONPath("success", false)
	client.PostJSON("/api/v1/rpc/post_only", nil).AssertOK()
	as(client, "7").PostJSON("/api/v1/orders/rpc/abc", nil).AssertMethodNotAllowed().AssertHeader("Allow", "GET")
	for _, m := range []string{"PUT", "PATCH", "DELETE"} {
		as(client, "7").Do(mustRequest(t, m, "/api/v1/rpc/whoami")).AssertOK()
	}
}

func TestPermissionsNeedAPrincipalAndAGrant(t *testing.T) {
	client := app(t)
	client.Get("/api/v1/rpc/secret").AssertStatus(401)
	as(client, "7").Get("/api/v1/rpc/secret").AssertForbidden().AssertJSONPath("error_code", float64(10008))
	as(client, "admin").Get("/api/v1/rpc/secret").AssertOK()
}

func TestHandlerErrorsAndRawReplies(t *testing.T) {
	client := as(app(t), "7")
	client.Get("/api/v1/rpc/refuse").AssertStatus(422).AssertJSONPath("message", "nope")
	res := client.Get("/api/v1/rpc/explode").AssertStatus(500)
	res.AssertJSONPath("error_code", float64(10010))
	for _, leak := range []string{"pq:", "secrets", "/srv/app", "db.go"} {
		if contains(res.Body, leak) {
			t.Fatalf("500 body leaks %q: %s", leak, res.Body)
		}
	}
	client.Get("/api/v1/rpc/raw").AssertStatus(202)
}

func TestTableAndRecordScopes(t *testing.T) {
	client := as(app(t, laraveltest.Env(map[string]string{"SP_ENABLE_TENANT_ID": "true"})), "7")
	one, two := client.WithHeader("X-Tenant-ID", "1"), client.WithHeader("X-Tenant-ID", "2")
	rec := one.PostJSON("/api/v1/notes", map[string]any{"body": "mine"}).AssertOK()
	_ = rec

	one.Get("/api/v1/notes/rpc/describe").AssertOK().AssertJSONPath("data.table", "notes").AssertJSONPath("data.tenant", "1").
		AssertJSONPath("data.record", false)
	one.Get("/api/v1/notes/1/rpc/describe").AssertOK().AssertJSONPath("data.id", "1").AssertJSONPath("data.record", true)
	// another tenant's row is not there to run a record function on
	two.Get("/api/v1/notes/1/rpc/describe").AssertNotFound()
	client.Get("/api/v1/notes/rpc/describe").AssertBadRequest().AssertJSONPath("error_code", float64(10001))
}

func TestTableFunctionWritesThroughTheRecordService(t *testing.T) {
	client := as(app(t), "7")
	client.PostJSON("/api/v1/accounts/rpc/stats", nil).AssertOK().AssertJSONPath("data.created", true)
	client.AssertDatabaseHas("accounts", db.Values{"name": "from rpc", "created_by": 7})
}

func TestRPCRoutesCoexistWithUpsertBulkRestoreAndForce(t *testing.T) {
	client := as(app(t), "7")
	// fixed sub-routes still win over the function routes and the wildcards
	client.PostJSON("/api/v1/accounts/upsert?match_on=email", map[string]any{"name": "u", "email": "u@x.test"}).AssertOK()
	client.PostJSON("/api/v1/accounts/bulk", []map[string]any{{"name": "b", "email": "b@x.test"}}).AssertOK()
	client.PostJSON("/api/v1/accounts/bulk/create", []map[string]any{{"name": "c", "email": "c@x.test"}}).AssertOK()
	client.Delete("/api/v1/accounts/1").AssertOK()
	client.PostJSON("/api/v1/accounts/1/restore", nil).AssertOK()
	client.Delete("/api/v1/accounts/1/force").AssertOK()
	// the RPC prefix is not a table
	client.Get("/api/v1/rpc").AssertNotFound()
	client.Get("/api/v1/rpc/whoami").AssertOK()
	// a table or id that is literally "rpc" or "bulk" does not swallow the real routes
	client.Get("/api/v1/accounts/bulk/create").AssertMethodNotAllowed().AssertHeader("Allow", "POST")
}

func TestRegistrationErrorsStopStartup(t *testing.T) {
	d := rpc.NewDispatcher()
	h := func(*rpc.Context) (any, error) { return nil, nil }
	if err := d.RegisterGlobal("x", h); err != nil {
		t.Fatal(err)
	}
	if d.RegisterGlobal("x", h) == nil {
		t.Fatal("a duplicate name must be refused")
	}
	if d.RegisterGlobal("a/b", h) == nil || d.RegisterGlobal("", h) == nil || d.RegisterGlobal("y", nil) == nil {
		t.Fatal("a nameless, multi-segment or handler-less function must be refused")
	}
	if d.RegisterTable("", "x", h) == nil {
		t.Fatal("a table function needs a table")
	}
	if d.RegisterTable("t", "x", h) != nil || d.RegisterRecord("t", "x", h) != nil {
		t.Fatal("the same name may exist per scope")
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func mustRequest(t *testing.T, method, path string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}
