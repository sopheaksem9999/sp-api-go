package query_test

import (
	"context"
	"net/url"
	"os"
	"slices"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/query"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// testSchema is the table set the query tests run on.
func testSchema(t testing.TB) *schema.TableSchema {
	t.Helper()
	reg := schema.NewRegistry()
	for _, tbl := range []*schema.TableSchema{
		schema.NewTable("customers").
			Column("name", schema.TypeText).Column("tier", schema.TypeText).
			Column("secret", schema.TypeText).Hidden("secret").
			Column("deleted_at", schema.TypeTemporal).SoftDeletes(true),
		schema.NewTable("invoice_lines").Column("invoice_id", schema.TypeNumber).Column("sku", schema.TypeText),
		schema.NewTable("invoices").
			Column("number", schema.TypeText).Column("status", schema.TypeText).
			Column("total", schema.TypeNumber).Column("paid", schema.TypeBoolean).
			Column("notes", schema.TypeText).Column("customer_id", schema.TypeNumber).
			Column("created_at", schema.TypeTemporal).
			Column("password_hash", schema.TypeText).Hidden("password_hash").
			Searchable("number", "notes").
			Relation(schema.BelongsTo("customer", "customers", "customer_id")).
			Relation(schema.HasMany("lines", "invoice_lines", "invoice_id")),
	} {
		if err := reg.RegisterTable(tbl); err != nil {
			t.Fatal(err)
		}
	}
	invoices, _ := reg.Get("invoices")
	return invoices
}

// seed creates and fills the tables on the test client's SQLite database.
func seed(t testing.TB) (context.Context, *schema.TableSchema) {
	t.Helper()
	client := newSQLiteClient(t)
	ctx := client.Context()
	conn := db.From(ctx)
	for _, ddl := range []string{
		`create table customers (id bigint primary key, name text, tier text, secret text, deleted_at timestamp)`,
		`create table invoice_lines (id bigint primary key, invoice_id bigint, sku text)`,
		`create table invoices (id bigint primary key, number text, status text, total double precision, paid boolean,
			notes text, customer_id bigint, created_at timestamp, password_hash text)`,
	} {
		if _, err := conn.Exec(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	rows := map[string][]db.Values{
		"customers": {
			{"id": 1, "name": "Acme", "tier": "gold", "secret": "s1"},
			{"id": 2, "name": "Globex", "tier": "silver", "secret": "s2"},
			{"id": 3, "name": "Gone", "tier": "gold", "secret": "s3", "deleted_at": "2026-02-01 00:00:00"},
		},
		"invoice_lines": {
			{"id": 1, "invoice_id": 1, "sku": "A"},
			{"id": 2, "invoice_id": 3, "sku": "B"},
			{"id": 3, "invoice_id": 6, "sku": "A"},
		},
		"invoices": {
			{"id": 1, "number": "INV-001", "status": "open", "total": 100, "paid": false, "customer_id": 1, "created_at": "2026-01-01 10:00:00", "password_hash": "h"},
			{"id": 2, "number": "INV-002", "status": "paid", "total": 250, "paid": true, "customer_id": 1, "notes": "", "created_at": "2026-01-02 10:00:00", "password_hash": "h"},
			{"id": 3, "number": "INV-003", "status": "open", "total": 50.5, "paid": false, "customer_id": 2, "notes": "late payment", "created_at": "2026-01-03 10:00:00", "password_hash": "h"},
			{"id": 4, "number": "INV-004", "status": "void", "total": 0, "paid": false, "customer_id": 2, "notes": "Acme, Inc.", "created_at": "2026-01-04 10:00:00", "password_hash": "h"},
			{"id": 5, "number": "INV-005", "status": "draft", "total": 999, "paid": false, "notes": "x", "created_at": "2026-01-05 10:00:00", "password_hash": "h"},
			{"id": 6, "number": "INV-006", "status": "paid", "total": 10, "paid": true, "customer_id": 3, "notes": "x", "created_at": "2026-01-05 10:00:00", "password_hash": "h"},
		},
	}
	for table, list := range rows {
		for _, v := range list {
			if err := db.Table(table).Insert(ctx, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	return ctx, testSchema(t)
}

func mustValues(t testing.TB, raw string) url.Values {
	t.Helper()
	v, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// ids runs a filter query string against `invoices` and returns the ids, in id order.
func ids(t testing.TB, ctx context.Context, table *schema.TableSchema, raw string) []int64 {
	t.Helper()
	spec, perr := query.ParseRequest(mustValues(t, raw+"&sortby=id&order=asc"), table)
	if perr != nil {
		t.Fatalf("%s: parse: %v", raw, perr)
	}
	q, perr := query.Apply(ctx, db.Table("invoices"), spec, table)
	if perr != nil {
		t.Fatalf("%s: apply: %v", raw, perr)
	}
	rows, err := query.FetchRows(ctx, q)
	if err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	out := make([]int64, 0, len(rows))
	for _, r := range rows {
		out = append(out, r["id"].(int64))
	}
	return out
}

func wantIDs(t testing.TB, got []int64, want ...int64) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
}

func assertInvalid(t testing.TB, err *envelope.Error) {
	t.Helper()
	if err == nil {
		t.Fatal("want a 422 / 10004 error, got none")
	}
	if err.Status != 422 || err.Code != envelope.InvalidRequest {
		t.Fatalf("got %d / %d (%s), want 422 / 10004", err.Status, err.Code, err.Message)
	}
}

func newPG(t testing.TB) *laraveltest.Client {
	t.Helper()
	return testapp.NewPostgres(t)
}

func asEnvelope(t testing.TB, err error) *envelope.Error {
	t.Helper()
	if err == nil {
		return nil
	}
	e, ok := err.(*envelope.Error)
	if !ok {
		t.Fatalf("error %T is not an *envelope.Error", err)
	}
	return e
}

// newSQLiteClient returns an in-memory SQLite app, or a PostgreSQL one when
// SP_API_TEST_PG_URL is set, so the whole suite runs on either database.
func newSQLiteClient(t testing.TB) *laraveltest.Client {
	t.Helper()
	if os.Getenv(testapp.PGURLEnv) != "" {
		return testapp.NewPostgres(t)
	}
	return testapp.New(t)
}
