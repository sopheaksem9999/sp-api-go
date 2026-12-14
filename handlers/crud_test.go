package handlers_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
)

// app is a client over the fixture tables, on SQLite or (with
// SP_API_TEST_PG_URL) PostgreSQL.
func app(t *testing.T, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	client := testapp.Auto(t, testapp.Tables(), with...)
	testapp.CreateTables(t, client)
	return client
}

func isPostgres(client *laraveltest.Client) bool {
	return db.From(client.Context()).Dialect() == db.Postgres
}

func actingAs(client *laraveltest.Client, id string) *laraveltest.Client {
	return client.WithContext(func(ctx context.Context) context.Context { return crud.WithActor(ctx, id) })
}

type envelopeBody struct {
	Data   map[string]any `json:"data"`
	Errors map[string]any `json:"errors"`
}

// create posts a record and returns its data.
func create(t *testing.T, client *laraveltest.Client, table string, body map[string]any) map[string]any {
	t.Helper()
	res := client.PostJSON("/api/v1/"+table, body).AssertOK()
	return res.JSON[envelopeBody]().Data
}

func path(table string, rec map[string]any, suffix ...string) string {
	p := fmt.Sprintf("/api/v1/%s/%v", table, rec["id"])
	if f, ok := rec["id"].(float64); ok {
		p = fmt.Sprintf("/api/v1/%s/%d", table, int64(f))
	}
	return p + strings.Join(suffix, "")
}

func TestCreateAndShowHidesHiddenColumnsAndDeletedAt(t *testing.T) {
	client := app(t)
	rec := create(t, client, "accounts", map[string]any{
		"name": "Acme", "email": "a@x.test", "balance": 10.5, "active": true,
		"meta": map[string]any{"tier": "gold"}, "secret": "s3cret",
	})
	for _, hidden := range []string{"secret", "deleted_at"} {
		if _, has := rec[hidden]; has {
			t.Fatalf("create response leaked %q: %v", hidden, rec)
		}
	}
	if rec["name"] != "Acme" || rec["version"] != float64(1) {
		t.Fatalf("unexpected record %v", rec)
	}
	if rec["created_at"] == nil || rec["updated_at"] == nil {
		t.Fatalf("timestamps not set: %v", rec)
	}
	if meta, _ := rec["meta"].(map[string]any); meta["tier"] != "gold" {
		t.Fatalf("json column not returned as JSON: %v", rec["meta"])
	}
	client.AssertDatabaseHas("accounts", db.Values{"name": "Acme", "secret": "s3cret"})

	client.Get(path("accounts", rec)).AssertOK().
		AssertJSONPath("data.email", "a@x.test").
		AssertJSONMissingPath("data.secret").
		AssertJSONMissingPath("data.deleted_at").
		AssertHeader("ETag", `"1"`)
	client.Get("/api/v1/accounts/999").AssertNotFound().AssertJSONPath("error_code", float64(10009))
	client.Get("/api/v1/accounts/abc").AssertNotFound()
}

func TestUnknownTableAndUnknownField(t *testing.T) {
	client := app(t)
	client.Get("/api/v1/nope").AssertNotFound().
		AssertJSONPath("error_code", float64(10009)).
		AssertJSONPath("message", "Dynamic Table [nope] not found.")
	client.PostJSON("/api/v1/accounts", map[string]any{"name": "x", "bogus": 1}).
		AssertUnprocessable().
		AssertJSONPath("error_code", float64(10004)).
		AssertJSONPathWhere("message", func(m string) bool { return strings.Contains(m, "Unknown field 'bogus'") })
}

func TestValidationErrorsAre422WithFieldMap(t *testing.T) {
	client := app(t)
	client.PostJSON("/api/v1/accounts", map[string]any{"email": "e"}).
		AssertUnprocessable().
		AssertJSONPath("error_code", float64(10004)).
		AssertJSONPath("errors.name.0", "The name field is required.")
	client.PostJSON("/api/v1/accounts", map[string]any{"name": "x", "balance": "lots", "active": "maybe"}).
		AssertUnprocessable().
		AssertJSONPath("errors.balance.0", "The balance field must be a number.").
		AssertJSONPath("errors.active.0", "The active field must be true or false.")
	client.PostJSON("/api/v1/accounts", map[string]any{"name": "   "}).
		AssertUnprocessable().
		AssertJSONPath("errors.name.0", "The name field is required.")
	client.PostBody("/api/v1/accounts", "application/json", []byte("{nope")).
		AssertUnprocessable().AssertJSONPath("error_code", float64(10004))
}

func TestStringInputIsTrimmed(t *testing.T) {
	client := app(t)
	rec := create(t, client, "accounts", map[string]any{"name": "  Padded  ", "email": ""})
	if rec["name"] != "Padded" || rec["email"] != nil {
		t.Fatalf("want trimmed name and null email, got %v", rec)
	}
}

func TestProtectedColumnsAreStrippedUnlessOverride(t *testing.T) {
	client := actingAs(app(t), "7")
	rec := create(t, client, "accounts", map[string]any{
		"name": "P", "created_at": "2000-01-01 00:00:00", "updated_at": "2000-01-01 00:00:00",
		"deleted_at": "2000-01-01 00:00:00", "created_by": 99, "updated_by": 99, "deleted_by": 99,
	})
	if rec["created_by"] != float64(7) || rec["updated_by"] != float64(7) {
		t.Fatalf("userstamps must come from the actor: %v", rec)
	}
	if strings.HasPrefix(fmt.Sprint(rec["created_at"]), "2000") {
		t.Fatalf("created_at was taken from the client: %v", rec["created_at"])
	}
	client.AssertDatabaseHas("accounts", db.Values{"name": "P", "deleted_by": nil})

	over := create(t, client, "overrides", map[string]any{"title": "o", "created_at": "2000-01-01 00:00:00"})
	if !strings.HasPrefix(fmt.Sprint(over["created_at"]), "2000-01-01") {
		t.Fatalf("override_timestamps must keep the client's created_at: %v", over["created_at"])
	}
}

func TestTimestampsFollowTheFrameworkClock(t *testing.T) {
	client := app(t).TravelTo(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	rec := create(t, client, "accounts", map[string]any{"name": "Clock"})
	if got := fmt.Sprint(rec["created_at"]); !strings.HasPrefix(got, "2030-01-02T03:04:05") {
		t.Fatalf("created_at = %q, want the travelled clock", got)
	}
}

func TestUniqueViolationIs422NotAServerError(t *testing.T) {
	client := app(t)
	create(t, client, "accounts", map[string]any{"name": "A", "email": "dup@x.test"})
	res := client.PostJSON("/api/v1/accounts", map[string]any{"name": "B", "email": "dup@x.test"}).
		AssertUnprocessable().AssertJSONPath("error_code", float64(10004))
	for _, leak := range []string{"SQL", "sqlite", "constraint failed", "accounts_email"} {
		if strings.Contains(res.Body, leak) {
			t.Fatalf("response leaks %q: %s", leak, res.Body)
		}
	}
}

func TestForeignKeyViolationIs422(t *testing.T) {
	client := app(t)
	if !isPostgres(client) {
		t.Skip("SQLite does not enforce foreign keys unless asked to")
	}
	client.PostJSON("/api/v1/order_lines", map[string]any{"order_id": 99999, "sku": "X"}).
		AssertUnprocessable().AssertJSONPath("error_code", float64(10004))
}

func TestServerErrorsNeverLeakSQL(t *testing.T) {
	client := app(t)
	// match_on has no unique index: the database rejects the statement.
	res := client.PostJSON("/api/v1/orders/upsert?match_on=status", map[string]any{"number": "N1", "status": "open"}).
		AssertInternalServerError().AssertJSONPath("error_code", float64(10010))
	for _, leak := range []string{"SQL", "orders", "conflict", "sqlite", "ON CONFLICT"} {
		if strings.Contains(res.Body, leak) {
			t.Fatalf("500 leaks %q: %s", leak, res.Body)
		}
	}
}

func TestUpdateBumpsVersionAndSharesPutAndPatch(t *testing.T) {
	client := app(t)
	rec := create(t, client, "accounts", map[string]any{"name": "V"})
	client.PatchJSON(path("accounts", rec), map[string]any{"name": "V2"}).AssertOK().
		AssertJSONPath("data.name", "V2").AssertJSONPath("data.version", float64(2))
	client.PutJSON(path("accounts", rec), map[string]any{"name": "V3"}).AssertOK().
		AssertJSONPath("data.version", float64(3))
	client.PatchJSON("/api/v1/accounts/404", map[string]any{"name": "x"}).AssertNotFound()
	// id and version are not writable
	client.PatchJSON(path("accounts", rec), map[string]any{"name": "V4", "id": 500, "version": 900}).AssertOK().
		AssertJSONPath("data.id", rec["id"]).AssertJSONPath("data.version", float64(4))
}

func TestIfMatchPrecedence(t *testing.T) {
	client := app(t)
	rec := create(t, client, "accounts", map[string]any{"name": "M", "secret": "hide"})
	url := path("accounts", rec)

	// Malformed If-Match is 412 even with a valid expected_version.
	for _, bad := range []string{"bad", `W/"1"`, "1", `"a"`, `"1", "2"`} {
		client.WithHeader("If-Match", bad).PatchJSON(url, map[string]any{"name": "n", "expected_version": 1}).
			AssertStatus(412).AssertJSONPath("error_code", float64(10000))
	}
	client.AssertDatabaseHas("accounts", db.Values{"name": "M"})

	// A valid body version wins over a valid but stale header.
	client.WithHeader("If-Match", `"99"`).PatchJSON(url, map[string]any{"name": "body-wins", "expected_version": 1}).
		AssertOK().AssertJSONPath("data.version", float64(2))

	// If-Match: * skips the check.
	client.WithHeader("If-Match", "*").PatchJSON(url, map[string]any{"name": "star"}).AssertOK().
		AssertJSONPath("data.version", float64(3))

	// A valid header is the expected version.
	client.WithHeader("If-Match", `"3"`).PatchJSON(url, map[string]any{"name": "header"}).AssertOK().
		AssertJSONPath("data.version", float64(4))

	// Stale: header and body both give 409 / 10016 with the sanitized record.
	for _, res := range []*webtest.Response{
		client.WithHeader("If-Match", `"3"`).PatchJSON(url, map[string]any{"name": "late"}),
		client.PatchJSON(url, map[string]any{"name": "late", "expected_version": 3}),
		client.PatchJSON(url, map[string]any{"expected_version": "3"}),
		client.PatchJSON(url, map[string]any{"name": "late", "_version": 3}),
	} {
		res.AssertConflict().
			AssertJSONPath("success", false).
			AssertJSONPath("error_code", float64(10016)).
			AssertJSONPath("errors.current_record.name", "header").
			AssertJSONPath("errors.current_record.version", float64(4)).
			AssertJSONMissingPath("errors.current_record.secret").
			AssertJSONMissingPath("errors.current_record.deleted_at")
	}
	client.AssertDatabaseHas("accounts", db.Values{"name": "header", "version": 4})

	client.PatchJSON(url, map[string]any{"name": "x", "expected_version": "abc"}).
		AssertUnprocessable().AssertJSONPath("error_code", float64(10004))
}

func TestSoftDeleteRestoreAndForceDelete(t *testing.T) {
	client := actingAs(app(t), "7")
	rec := create(t, client, "accounts", map[string]any{"name": "Gone"})
	url := path("accounts", rec)

	client.Delete(url).AssertOK().AssertJSONPath("data.deleted", float64(1))
	client.AssertDatabaseHas("accounts", db.Values{"name": "Gone", "deleted_by": 7})
	client.Get(url).AssertNotFound()
	client.Get("/api/v1/accounts").AssertOK().AssertJSONCount("data", 0)
	client.Get("/api/v1/accounts?only_trashed=true").AssertOK().AssertJSONCount("data", 1).
		AssertJSONMissingPath("data.0.deleted_at")
	client.Get("/api/v1/accounts?with_trashed=true").AssertOK().AssertJSONCount("data", 1)
	client.Get(url+"?with_trashed=1").AssertOK().AssertJSONPath("data.name", "Gone")
	client.PatchJSON(url, map[string]any{"name": "nope"}).AssertNotFound()

	client.PostJSON(url+"/restore", nil).AssertOK().AssertJSONPath("data.restored", float64(1))
	client.AssertDatabaseHas("accounts", db.Values{"name": "Gone", "deleted_at": nil, "deleted_by": nil})
	client.Get(url).AssertOK()
	client.PostJSON(url+"/restore", nil).AssertNotFound()

	client.Delete(url+"/force").AssertOK().AssertJSONPath("data.deleted", float64(1))
	client.AssertDatabaseMissing("accounts", db.Values{"name": "Gone"})
	client.Delete(url + "/force").AssertNotFound()

	other := create(t, client, "accounts", map[string]any{"name": "Forced"})
	client.Delete(path("accounts", other, "?force=true")).AssertOK()
	client.AssertDatabaseMissing("accounts", db.Values{"name": "Forced"})
}

func TestHardDeleteOnATableWithoutSoftDeletes(t *testing.T) {
	client := app(t)
	rec := create(t, client, "tags", map[string]any{"label": "x"})
	client.Delete(path("tags", rec)).AssertOK().AssertJSONPath("data.deleted", float64(1))
	client.AssertDatabaseMissing("tags", db.Values{"label": "x"})
	client.PostJSON("/api/v1/tags/1/restore", nil).AssertStatus(400)
}

func TestUpsertCreatesThenUpdates(t *testing.T) {
	client := actingAs(app(t), "5")
	first := client.PostJSON("/api/v1/accounts/upsert?match_on=email", map[string]any{"name": "U1", "email": "u@x.test"}).
		AssertOK().JSON[envelopeBody]().Data
	id := first["id"]
	client.PostJSON("/api/v1/accounts/upsert?match_on=email", map[string]any{"name": "U2", "email": "u@x.test", "created_by": 42}).
		AssertOK().AssertJSONPath("data.id", id).AssertJSONPath("data.payload.name", "U2")
	client.AssertDatabaseCount("accounts", 1)
	client.AssertDatabaseHas("accounts", db.Values{"name": "U2", "created_by": 5, "version": 2})

	client.PostJSON("/api/v1/accounts/upsert", map[string]any{"name": "x"}).AssertUnprocessable()
	client.PostJSON("/api/v1/accounts/upsert?match_on=email", map[string]any{"name": "x"}).
		AssertUnprocessable().AssertJSONPath("message", "Missing required matching column: email")
	client.PostJSON("/api/v1/accounts/upsert?match_on=nope", map[string]any{"nope": "x"}).AssertUnprocessable()

	res := client.PostJSON("/api/v1/accounts/upsert?match_on=email", []map[string]any{
		{"name": "L1", "email": "l1@x.test"}, {"name": "L2", "email": "l2@x.test"},
	}).AssertOK().AssertJSONCount("data", 2)
	_ = res
	client.AssertDatabaseCount("accounts", 3)
}

func TestNestedCreateIsAtomic(t *testing.T) {
	client := app(t)
	tag := create(t, client, "tags", map[string]any{"label": "t1"})

	order := create(t, client, "orders", map[string]any{
		"number": "O-1",
		"lines":  []map[string]any{{"sku": "A", "qty": 1}, {"sku": "B", "qty": 2}},
		"tags":   []any{tag["id"]},
	})
	client.AssertDatabaseCount("order_lines", 2)
	client.AssertDatabaseHas("order_lines", db.Values{"sku": "A", "order_id": order["id"]})
	client.AssertDatabaseCount("order_tags", 1)

	// A failing child rolls the parent back.
	client.PostJSON("/api/v1/orders", map[string]any{
		"number": "O-2", "lines": []map[string]any{{"sku": "ok"}, {"qty": 3}},
	}).AssertUnprocessable().AssertJSONPath("errors.sku.0", "The sku field is required.")
	client.AssertDatabaseMissing("orders", db.Values{"number": "O-2"})
	client.AssertDatabaseCount("order_lines", 2)

	// Unknown tag id is refused and nothing is written.
	client.PostJSON("/api/v1/orders", map[string]any{"number": "O-3", "tags": []any{999}}).AssertUnprocessable()
	client.AssertDatabaseMissing("orders", db.Values{"number": "O-3"})
}

func TestNestedUpdateCreatesUpdatesAndDeletes(t *testing.T) {
	client := app(t)
	order := create(t, client, "orders", map[string]any{
		"number": "O-9", "lines": []map[string]any{{"sku": "A", "qty": 1}, {"sku": "B", "qty": 1}},
	})
	rows := client.Get("/api/v1/order_lines?sortby=id&order=asc").AssertOK().JSON[struct {
		Data []map[string]any `json:"data"`
	}]().Data
	a, b := rows[0], rows[1]

	client.PatchJSON(path("orders", order), map[string]any{
		"lines": []map[string]any{
			{"id": a["id"], "qty": 5},
			{"id": b["id"], "_delete": true},
			{"sku": "C", "qty": 9},
		},
	}).AssertOK()
	client.AssertDatabaseHas("order_lines", db.Values{"sku": "A", "qty": 5})
	client.AssertDatabaseMissing("order_lines", db.Values{"sku": "B"})
	client.AssertDatabaseHas("order_lines", db.Values{"sku": "C", "order_id": order["id"]})

	// A line of another order cannot be reached through this one.
	other := create(t, client, "orders", map[string]any{"number": "O-10", "lines": []map[string]any{{"sku": "Z"}}})
	foreign := client.Get("/api/v1/order_lines?filter[sku]=eq.Z").AssertOK().JSON[struct {
		Data []map[string]any `json:"data"`
	}]().Data
	_ = other
	client.PatchJSON(path("orders", order), map[string]any{"lines": []map[string]any{{"id": foreign[0]["id"], "qty": 77}}}).
		AssertUnprocessable()
	client.AssertDatabaseMissing("order_lines", db.Values{"qty": 77})
}

func TestListHeadersAndModes(t *testing.T) {
	client := app(t)
	for _, n := range []string{"a", "b", "c"} {
		create(t, client, "tags", map[string]any{"label": n})
	}
	res := client.Get("/api/v1/tags?per_page=2&sortby=id&order=asc").AssertOK().
		AssertJSONCount("data", 2).
		AssertHeader("X-Total-Count", "3").
		AssertJSONPath("meta.total", float64(3)).
		AssertHeaderPresent("X-Cursor")
	if got := res.Header.Get("X-Cursor"); got != "2" {
		t.Fatalf("X-Cursor = %q, want 2", got)
	}
	client.Get("/api/v1/tags?per_page=2&sortby=id&order=asc&cursor=2").AssertOK().AssertJSONCount("data", 1)
	client.Get("/api/v1/tags?limit=2&total=true").AssertOK().AssertJSONCount("data", 2).AssertHeader("X-Total-Count", "2")
	client.Get("/api/v1/tags?page=2").AssertUnprocessable().AssertJSONPath("error_code", float64(10004))
}

func TestListNeverReturnsUndeclaredOrHiddenColumns(t *testing.T) {
	client := app(t)
	create(t, client, "accounts", map[string]any{"name": "L", "secret": "x"})
	res := client.Get("/api/v1/accounts").AssertOK()
	if strings.Contains(res.Body, "secret") || strings.Contains(res.Body, "deleted_at") {
		t.Fatalf("list leaks a hidden column: %s", res.Body)
	}
}

func TestUUIDKeyIsGeneratedAndMalformedIDIs404(t *testing.T) {
	client := app(t)
	rec := create(t, client, "labels", map[string]any{"name": "L"})
	id, _ := rec["id"].(string)
	if len(id) != 36 {
		t.Fatalf("want a generated UUID, got %v", rec["id"])
	}
	client.Get("/api/v1/labels/" + id).AssertOK()
	client.Get("/api/v1/labels/not-a-uuid").AssertNotFound()
	client.PostJSON("/api/v1/labels", map[string]any{"id": "11111111-1111-4111-8111-111111111111", "name": "Own"}).
		AssertOK().AssertJSONPath("data.id", "11111111-1111-4111-8111-111111111111")
}

func tenantApp(t *testing.T) *laraveltest.Client {
	return app(t, laraveltest.Env(map[string]string{"SP_ENABLE_TENANT_ID": "true"}))
}

func TestTenantScopesMainTableReadsAndWrites(t *testing.T) {
	client := tenantApp(t)
	one, two := client.WithHeader("X-Tenant-ID", "1"), client.WithHeader("X-Tenant-ID", "2")

	rec := create(t, one, "notes", map[string]any{"body": "mine", "tenant_id": 2})
	if rec["tenant_id"] != float64(1) {
		t.Fatalf("tenant_id must come from the header, got %v", rec["tenant_id"])
	}
	create(t, two, "notes", map[string]any{"body": "theirs"})
	url := path("notes", rec)

	one.Get("/api/v1/notes").AssertOK().AssertJSONCount("data", 1).AssertJSONPath("data.0.body", "mine")
	two.Get("/api/v1/notes").AssertOK().AssertJSONCount("data", 1).AssertJSONPath("data.0.body", "theirs")
	two.Get(url).AssertNotFound()
	two.PatchJSON(url, map[string]any{"body": "hijack"}).AssertNotFound()
	two.Delete(url).AssertNotFound()
	two.PostJSON(url+"/restore", nil).AssertNotFound()
	two.Delete(url + "/force").AssertNotFound()
	client.AssertDatabaseHas("notes", db.Values{"body": "mine", "tenant_id": 1})

	// tenant_id cannot be moved by an update either
	one.PatchJSON(url, map[string]any{"body": "still mine", "tenant_id": 2}).AssertOK().
		AssertJSONPath("data.tenant_id", float64(1))

	client.Get("/api/v1/notes").AssertBadRequest().AssertJSONPath("error_code", float64(10001))
}

func TestFullRouteSetHasNoAmbiguousPair(t *testing.T) {
	// The app boots (the router rejects overlapping patterns at boot) and the
	// fixed routes coexist with the wildcard ones.
	client := app(t)
	// A guest is turned away before the router-level 404 can reveal anything.
	client.PostJSON("/api/v1/rpc/upsert", nil).AssertStatus(401)
	client.PostJSON("/api/v1/rpc/anything", nil).AssertStatus(401)
	client.PostJSON("/api/v1/mcp/schema", nil).AssertNotFound()
	client.Get("/api/v1/docs/openapi.json").AssertOK()
	client.PostJSON("/api/v1/accounts/upsert?match_on=email", map[string]any{"name": "z", "email": "z@x.test"}).AssertOK()
	client.Get("/api/v1/accounts/upsert").AssertNotFound()
	client.PutJSON("/api/v1/mcp/schema", nil).AssertMethodNotAllowed().AssertHeader("Allow", "POST")
	client.Get("/api/v1/mcp").AssertMethodNotAllowed().AssertHeader("Allow", "POST")
	client.Delete("/api/v1/mcp/sse").AssertMethodNotAllowed()
	client.Get("/api/v1/tags/1/restore").AssertMethodNotAllowed().AssertHeader("Allow", "POST")
	client.PostJSON("/api/v1/tags/1/force", nil).AssertNotFound()
	client.Delete("/api/v1/tags").AssertMethodNotAllowed()
}

// PHP ignores a hidden column in filters, sort and select (it is not in the
// allow-list); the answer is 200 with the unfiltered rows and no hidden field.
func TestListIgnoresHiddenColumnInFilterSortAndSelect(t *testing.T) {
	client := app(t)
	create(t, client, "accounts", map[string]any{"name": "A", "secret": "x"})
	create(t, client, "accounts", map[string]any{"name": "B", "secret": "y"})
	for _, q := range []string{"secret=eq.x", "sortby=secret", "select=name,secret"} {
		res := client.Get("/api/v1/accounts?" + q).AssertOK()
		if strings.Contains(res.Body, `"secret"`) {
			t.Fatalf("%s leaks the hidden column: %s", q, res.Body)
		}
		res.AssertJSONCount("data", 2)
	}
}

// PHP errorWrapped always sends `errors` (an object, `{}` when empty); the
// success envelope has no `errors` key at all.
func TestEnvelopeErrorsKeyFollowsPHP(t *testing.T) {
	client := app(t)
	ok := client.Get("/api/v1/accounts").AssertOK()
	if strings.Contains(ok.Body, `"errors"`) {
		t.Fatalf("success envelope carries errors: %s", ok.Body)
	}
	for name, res := range map[string]string{
		"404":        client.Get("/api/v1/accounts/999999").AssertNotFound().Body,
		"unknown":    client.Get("/api/v1/nope_table").AssertNotFound().Body,
		"validation": client.PostJSON("/api/v1/accounts", map[string]any{}).AssertUnprocessable().Body,
	} {
		if name != "validation" && !strings.Contains(res, `"errors":{}`) {
			t.Errorf("%s: error envelope lacks `errors: {}`: %s", name, res)
		}
		if name == "validation" && !strings.Contains(res, `"errors":{"`) {
			t.Errorf("%s: want field errors: %s", name, res)
		}
	}
}
