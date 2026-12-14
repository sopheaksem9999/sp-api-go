package bulk_test

import (
	"context"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
)

func app(t *testing.T, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	client := testapp.Auto(t, testapp.Tables(), with...)
	testapp.CreateTables(t, client)
	return client.WithContext(func(ctx context.Context) context.Context { return crud.WithActor(ctx, "7") })
}

func env(kv map[string]string) laraveltest.Option { return laraveltest.Env(kv) }

type body struct {
	Data   any            `json:"data"`
	Errors map[string]any `json:"errors"`
	Meta   map[string]any `json:"meta"`
}

// fieldError asserts that errors holds key (a literal key such as "items.2.name",
// dots included) with the message.
func fieldError(t *testing.T, res *webtest.Response, key, message string) {
	t.Helper()
	got, _ := res.JSON[body]().Errors[key].([]any)
	if len(got) != 1 || got[0] != message {
		t.Fatalf("errors[%q] = %v, want [%q]", key, got, message)
	}
}

func accounts(names ...string) []map[string]any {
	out := make([]map[string]any, len(names))
	for i, n := range names {
		out[i] = map[string]any{"name": n, "email": strings.ToLower(n) + "@x.test"}
	}
	return out
}

func TestBulkCreateReturnsRowsAndAffected(t *testing.T) {
	client := app(t)
	res := client.PostJSON("/api/v1/accounts/bulk/create", accounts("A", "B", "C")).AssertOK()
	res.AssertJSONCount("data", 3).AssertJSONPath("meta.affected", float64(3)).
		AssertJSONPath("data.1.name", "B").AssertJSONPath("data.0.version", float64(1)).
		AssertJSONMissingPath("data.0.secret")
	client.AssertDatabaseCount("accounts", 3)

	// the documented `{"data": [...]}` envelope and a single object take the same path
	client.PostJSON("/api/v1/accounts/bulk/create", map[string]any{"data": accounts("D")}).AssertOK().AssertJSONCount("data", 1)
	client.PostJSON("/api/v1/accounts/bulk/create", accounts("E")[0]).AssertOK().AssertJSONCount("data", 1)
	client.AssertDatabaseCount("accounts", 5)
}

func TestBulkCreateFailureRollsBackEveryItem(t *testing.T) {
	client := app(t)
	items := accounts("A", "B")
	items = append(items, map[string]any{"email": "nameless@x.test"}) // name is required
	res := client.PostJSON("/api/v1/accounts/bulk/create", items).AssertStatus(422)
	res.AssertJSONPath("error_code", float64(10004))
	fieldError(t, res, "items.2.name", "The name field is required.")
	client.AssertDatabaseEmpty("accounts")

	// a unique violation on the last item undoes the first ones too
	client.PostJSON("/api/v1/accounts", accounts("Taken")[0]).AssertOK()
	dup := append(accounts("X", "Y"), accounts("Taken")[0])
	client.PostJSON("/api/v1/accounts/bulk/create", dup).AssertStatus(422)
	client.AssertDatabaseCount("accounts", 1)

	// a primary key is refused on create
	res = client.PostJSON("/api/v1/accounts/bulk/create", []map[string]any{{"id": 9, "name": "P"}}).AssertStatus(422)
	fieldError(t, res, "items.0.id", "Primary key should not be provided for create operation")
	client.AssertDatabaseCount("accounts", 1)
}

func TestBulkLimitsTypedAre422AndMixedIs413(t *testing.T) {
	client := app(t, env(map[string]string{"SP_API_BULK_MAX": "2"}))
	three := accounts("A", "B", "C")
	for _, p := range []string{"create", "update", "delete", "upsert?match_on=email"} {
		client.PostJSON("/api/v1/accounts/bulk/"+p, three).AssertStatus(422).
			AssertJSONPath("success", false).AssertJSONPath("error_code", float64(10004))
	}
	client.PostJSON("/api/v1/accounts/bulk", three).AssertStatus(413).AssertJSONPath("error_code", float64(10000)).
		AssertJSONPath("message", "Batch too large, max 2")
	client.AssertDatabaseEmpty("accounts")
	client.PostJSON("/api/v1/accounts/bulk/create", accounts("A", "B")).AssertOK()
}

func TestBulkBodyLimitIsRaisedForBatchRoutesOnly(t *testing.T) {
	client := app(t)
	big := strings.Repeat("x", 600<<10)
	items := []map[string]any{{"name": big}, {"name": big}, {"name": big}, {"name": big}} // about 2.4 MiB
	client.PostJSON("/api/v1/accounts/bulk/create", items).AssertOK()
	client.PostJSON("/api/v1/accounts/bulk", items).AssertOK()
	client.PostJSON("/api/v1/accounts/upsert?match_on=email", []map[string]any{{"name": big, "email": "big@x.test"}}).AssertOK()
	client.PostJSON("/api/v1/accounts", map[string]any{"name": strings.Repeat("y", 3<<20)}).AssertStatus(413)
}

func TestBulkUpdateChecksExpectedVersionPerItemAndRollsBack(t *testing.T) {
	client := app(t)
	client.PostJSON("/api/v1/accounts/bulk/create", accounts("A", "B")).AssertOK()

	res := client.PostJSON("/api/v1/accounts/bulk/update", []map[string]any{
		{"id": 1, "name": "A2", "expected_version": 1},
		{"id": 2, "name": "B2", "expected_version": 5},
	}).AssertStatus(409)
	res.AssertJSONPath("error_code", float64(10016)).AssertJSONPath("errors.current_record.name", "B").
		AssertJSONPath("errors.current_record.version", float64(1)).
		AssertJSONMissingPath("errors.current_record.secret").AssertJSONMissingPath("errors.current_record.deleted_at")
	client.AssertDatabaseHas("accounts", db.Values{"id": 1, "name": "A", "version": 1})

	client.PostJSON("/api/v1/accounts/bulk/update", []map[string]any{
		{"id": 1, "name": "A2", "expected_version": 1},
		{"id": 2, "name": "B2"},
	}).AssertOK().AssertJSONPath("meta.affected", float64(2)).AssertJSONPath("data.0.version", float64(2))
}

func TestBulkUpdateItemErrors(t *testing.T) {
	client := app(t)
	client.PostJSON("/api/v1/accounts/bulk/create", accounts("A")).AssertOK()
	res := client.PostJSON("/api/v1/accounts/bulk/update", []map[string]any{{"id": 1, "name": "A2"}, {"id": 99, "name": "nope"}}).AssertStatus(422)
	fieldError(t, res, "items.1.id", "Record with id '99' not found or no changes detected")
	client.AssertDatabaseHas("accounts", db.Values{"id": 1, "name": "A"})
	res = client.PostJSON("/api/v1/accounts/bulk/update", []map[string]any{{"name": "no pk"}}).AssertStatus(422)
	fieldError(t, res, "items.0.id", "Primary key (id) is required for update operation")
	res = client.PostJSON("/api/v1/accounts/bulk/update", []map[string]any{{"id": 1}}).AssertStatus(422)
	fieldError(t, res, "items.0", "At least one field besides the primary key must be provided for update")
	res = client.PostJSON("/api/v1/accounts/bulk/update", []map[string]any{{"id": 1, "name": nil}}).AssertStatus(422)
	fieldError(t, res, "items.0.name", "The name field is required.")
}

func TestBulkDelete(t *testing.T) {
	client := app(t)
	client.PostJSON("/api/v1/accounts/bulk/create", accounts("A", "B", "C", "D")).AssertOK()
	client.PostJSON("/api/v1/accounts/bulk/delete", map[string]any{"ids": []int{1, 2, 2, 99}}).AssertOK().
		AssertJSONPath("meta.affected", float64(2)).AssertJSONCount("data", 2).AssertJSONPath("data.0.id", float64(1))
	client.PostJSON("/api/v1/accounts/bulk/delete", []map[string]any{{"id": 3}}).AssertOK().AssertJSONPath("meta.affected", float64(1))
	client.PostJSON("/api/v1/accounts/bulk/delete", []int{4}).AssertOK()
	// soft deletes: the rows stay, marked
	client.AssertDatabaseCount("accounts", 4)
	client.Get("/api/v1/accounts").AssertOK().AssertJSONCount("data", 0)
	res := client.PostJSON("/api/v1/accounts/bulk/delete", []map[string]any{{"name": "x"}}).AssertStatus(422)
	fieldError(t, res, "items.0.id", "Primary key (id) is required for delete operation")
	res = client.PostJSON("/api/v1/accounts/bulk/delete", []any{}).AssertStatus(422)
	fieldError(t, res, "items", "Payload must be an array")
}

func TestBulkUpsert(t *testing.T) {
	client := app(t)
	client.PostJSON("/api/v1/accounts/bulk/upsert", accounts("A")).AssertStatus(422).
		AssertJSONPath("message", "match_on query parameter is required")
	client.PostJSON("/api/v1/accounts/bulk/upsert?match_on=email", []map[string]any{{"email": "a@x.test", "name": "A"}, {"name": "B"}}).
		AssertStatus(422).AssertJSONPath("message", "Item at index 1 missing required matching column: email")

	client.PostJSON("/api/v1/accounts/bulk/upsert?match_on=email", accounts("A", "B")).AssertOK().
		AssertJSONPath("data.count", float64(2))
	client.PostJSON("/api/v1/accounts/bulk/upsert?match_on=email", map[string]any{"data": []map[string]any{
		{"email": "a@x.test", "name": "A", "balance": 5}, {"email": "c@x.test", "name": "C"}}}).AssertOK().
		AssertJSONPath("data.count", float64(2))
	client.AssertDatabaseCount("accounts", 3)
	client.AssertDatabaseHas("accounts", db.Values{"email": "a@x.test", "balance": 5})
}

func TestBulkMixed(t *testing.T) {
	client := app(t)
	client.PostJSON("/api/v1/accounts/bulk/create", accounts("A", "B", "C")).AssertOK()
	res := client.PostJSON("/api/v1/accounts/bulk", []map[string]any{
		{"name": "N1", "operation": "create"},
		{"id": 1, "name": "A2", "operation": "update"},
		{"id": 2, "operation": "delete"},
		{"name": "N2"},                    // inferred create
		{"id": 99, "operation": "delete"}, // absent: skipped
		{"id": 3, "name": "C2"},           // inferred update
	}).AssertOK()
	res.AssertJSONPath("meta.affected", float64(4)).
		AssertJSONPath("data.0.name", "N1").AssertJSONPath("data.1.name", "N2").
		AssertJSONPath("data.2.name", "A2").AssertJSONPath("data.3.name", "C2").
		AssertJSONMissingPath("data.0.operation")
	client.Get("/api/v1/accounts/2").AssertNotFound()

	client.PostJSON("/api/v1/accounts/bulk", map[string]any{"items": []map[string]any{{"id": 1, "name": "A3"}, {"id": 3}}}).AssertOK().
		AssertJSONCount("data", 1).AssertJSONPath("data.0.name", "A3")
	client.PostJSON("/api/v1/accounts/bulk", []any{}).AssertStatus(422).AssertJSONPath("message", "Data array required")
	client.PostJSON("/api/v1/accounts/bulk", []map[string]any{{"name": "ok"}, {"name": "x", "operation": "explode"}}).AssertStatus(422)
}

func TestBulkMixedFailureRollsBackEarlierItems(t *testing.T) {
	client := app(t)
	client.PostJSON("/api/v1/accounts/bulk/create", accounts("A", "B")).AssertOK()
	client.PostJSON("/api/v1/accounts/bulk", []map[string]any{
		{"id": 1, "name": "changed"},
		{"id": 2, "operation": "delete"},
		{"name": "fresh", "email": "a@x.test"}, // unique violation
	}).AssertStatus(422)
	client.AssertDatabaseHas("accounts", db.Values{"id": 1, "name": "A"})
	client.Get("/api/v1/accounts/2").AssertOK()
	client.AssertDatabaseCount("accounts", 2)
}

func TestBulkIsTenantScopedAndStampsTheActor(t *testing.T) {
	client := app(t, env(map[string]string{"SP_ENABLE_TENANT_ID": "true"}))
	one, two := client.WithHeader("X-Tenant-ID", "1"), client.WithHeader("X-Tenant-ID", "2")
	one.PostJSON("/api/v1/notes/bulk/create", []map[string]any{{"body": "a", "tenant_id": 2}, {"body": "b"}}).AssertOK().
		AssertJSONPath("data.0.tenant_id", float64(1))
	two.PostJSON("/api/v1/notes/bulk/update", []map[string]any{{"id": 1, "body": "hijack"}}).AssertStatus(422)
	two.PostJSON("/api/v1/notes/bulk/delete", []int{1, 2}).AssertOK().AssertJSONPath("meta.affected", float64(0))
	two.PostJSON("/api/v1/notes/bulk", []map[string]any{{"id": 1, "body": "hijack"}, {"id": 2, "operation": "delete"}}).AssertOK().
		AssertJSONCount("data", 0)
	client.AssertDatabaseHas("notes", db.Values{"id": 1, "body": "a", "tenant_id": 1})
	client.AssertDatabaseHas("notes", db.Values{"id": 2, "deleted_at": nil})
	client.PostJSON("/api/v1/notes/bulk/create", accounts("x")).AssertBadRequest().AssertJSONPath("error_code", float64(10001))
}

func TestBulkStampsUserstamps(t *testing.T) {
	client := app(t)
	client.PostJSON("/api/v1/accounts/bulk/create", accounts("A")).AssertOK().AssertJSONPath("data.0.created_by", float64(7))
	client.PostJSON("/api/v1/accounts/bulk/update", []map[string]any{{"id": 1, "name": "A2"}}).AssertOK().AssertJSONPath("data.0.updated_by", float64(7))
}

func TestBulkCanBeSwitchedOff(t *testing.T) {
	off := app(t, env(map[string]string{"SP_BULK_OPERATIONS": "false"}))
	off.PostJSON("/api/v1/accounts/bulk", accounts("A")).AssertNotFound()
	off.PostJSON("/api/v1/accounts/bulk/create", accounts("A")).AssertNotFound().AssertJSONPath("error_code", float64(10009))
	off.AssertDatabaseEmpty("accounts")
	// the rest of the table surface is untouched
	off.PostJSON("/api/v1/accounts/upsert?match_on=email", accounts("A")[0]).AssertOK()
}

func TestBulkRoutesAnswerWrongMethodAndUnknownOperation(t *testing.T) {
	client := app(t)
	client.Get("/api/v1/accounts/bulk/create").AssertMethodNotAllowed().AssertHeader("Allow", "POST")
	client.PostJSON("/api/v1/accounts/bulk/explode", []int{1}).AssertNotFound()
	client.PostJSON("/api/v1/ghosts/bulk/create", accounts("A")).AssertNotFound()
	client.PostBody("/api/v1/accounts/bulk/create", "application/json", []byte("{nope")).AssertStatus(422)
}
