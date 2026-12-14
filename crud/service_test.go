package crud_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/query"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

func TestResolveExpectedVersion(t *testing.T) {
	cases := []struct {
		name   string
		header string
		body   any
		want   crud.ExpectedVersion
		status int
	}{
		{"nothing", "", nil, crud.ExpectedVersion{}, 0},
		{"star skips", "*", nil, crud.ExpectedVersion{}, 0},
		{"star with body", "*", json.Number("4"), crud.ExpectedVersion{Set: true, Value: 4}, 0},
		{"header", `"3"`, nil, crud.ExpectedVersion{Set: true, Value: 3}, 0},
		{"header padded", `  "3"  `, nil, crud.ExpectedVersion{Set: true, Value: 3}, 0},
		{"body wins over valid header", `"3"`, json.Number("7"), crud.ExpectedVersion{Set: true, Value: 7}, 0},
		{"body digit string", "", "12", crud.ExpectedVersion{Set: true, Value: 12}, 0},
		{"weak etag", `W/"3"`, nil, crud.ExpectedVersion{}, 412},
		{"unquoted", `3`, nil, crud.ExpectedVersion{}, 412},
		{"list", `"1", "2"`, nil, crud.ExpectedVersion{}, 412},
		{"non numeric", `"abc"`, nil, crud.ExpectedVersion{}, 412},
		{"malformed beats valid body", "bad", json.Number("3"), crud.ExpectedVersion{}, 412},
		{"overflow", `"99999999999999999999"`, nil, crud.ExpectedVersion{}, 412},
		{"body not whole", "", json.Number("1.5"), crud.ExpectedVersion{}, 422},
		{"body text", "", "abc", crud.ExpectedVersion{}, 422},
		{"body bool", "", true, crud.ExpectedVersion{}, 422},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := crud.ResolveExpectedVersion(c.header, c.body)
			if c.status != 0 {
				if err == nil || err.Status != c.status {
					t.Fatalf("want status %d, got %v", c.status, err)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, c.want)
			}
		})
	}
}

func TestSanitizeRecordStripsHiddenAndDeletedAtAtEveryDepth(t *testing.T) {
	reg := schema.NewRegistry()
	parent := schema.NewTable("orders").Column("secret", schema.TypeText).Hidden("secret").
		Relation(schema.HasMany("lines", "lines", "order_id"))
	lines := schema.NewTable("lines").Column("cost", schema.TypeNumber).Hidden("cost")
	_ = reg.RegisterTable(parent)
	_ = reg.RegisterTable(lines)

	got := crud.SanitizeRecord(parent, map[string]any{
		"id": 1, "secret": "x", "deleted_at": "t", "cost": "kept: not the parent's hidden column",
		"lines": []map[string]any{{"id": 2, "cost": 9, "deleted_at": "t", "sku": "A"}},
		"meta":  map[string]any{"deleted_at": "t", "k": 1},
	})
	raw, _ := json.Marshal(got)
	want := `{"cost":"kept: not the parent's hidden column","id":1,"lines":[{"id":2,"sku":"A"}],"meta":{"k":1}}`
	if string(raw) != want {
		t.Fatalf("got %s\nwant %s", raw, want)
	}
	if crud.SanitizeRecord(parent, nil) != nil {
		t.Fatal("nil row must stay nil")
	}
}

func TestNormalizeInputTrimsAndNullsEmptyStrings(t *testing.T) {
	got := crud.NormalizeInput(map[string]any{
		"a": "  x ", "b": "   ", "c": []any{" y", ""}, "d": map[string]any{"e": " "}, "n": json.Number("1"),
	})
	raw, _ := json.Marshal(got)
	if string(raw) != `{"a":"x","b":null,"c":["y",null],"d":{"e":null},"n":1}` {
		t.Fatalf("got %s", raw)
	}
}

// A failing nested write leaves nothing behind: the service's transaction rolls
// the parent back with it.
func TestServiceRollsBackTheParentWhenANestedWriteFails(t *testing.T) {
	client := testapp.Auto(t, testapp.Tables())
	testapp.CreateTables(t, client)
	ctx := client.Context()
	tables := schema.NewRegistry()
	for _, tbl := range testapp.Tables() {
		if err := tables.RegisterTable(tbl); err != nil {
			t.Fatal(err)
		}
	}
	svc := crud.NewService(tables, query.DefaultOptions(), false)
	orders, _ := tables.Get("orders")

	_, err := svc.Create(ctx, orders, crud.Caller{}, map[string]any{
		"number": "R-1", "lines": []any{map[string]any{"sku": "ok"}, map[string]any{"qty": json.Number("1")}},
	})
	var env *envelope.Error
	if !errors.As(err, &env) || env.Status != 422 {
		t.Fatalf("want a 422 envelope error, got %v", err)
	}
	if n, _ := db.Table("orders").Count(ctx); n != 0 {
		t.Fatalf("parent row survived a failed nested write (%d rows)", n)
	}
	if n, _ := db.Table("order_lines").Count(ctx); n != 0 {
		t.Fatalf("child row survived a failed nested write (%d rows)", n)
	}

	rec, err := svc.Create(ctx, orders, crud.Caller{}, map[string]any{"number": "R-2", "lines": []any{map[string]any{"sku": "A"}}})
	if err != nil {
		t.Fatal(err)
	}
	if rec["number"] != "R-2" {
		t.Fatalf("read-back = %v", rec)
	}
}

func TestServiceWritesInsideACallerTransactionRollBackWithIt(t *testing.T) {
	client := testapp.Auto(t, testapp.Tables())
	testapp.CreateTables(t, client)
	ctx := client.Context()
	tables := schema.NewRegistry()
	for _, tbl := range testapp.Tables() {
		_ = tables.RegisterTable(tbl)
	}
	svc := crud.NewService(tables, query.DefaultOptions(), false)
	tags, _ := tables.Get("tags")

	boom := errors.New("host aborts")
	err := db.Transaction(ctx, func(ctx context.Context) error {
		if _, err := svc.Create(ctx, tags, crud.Caller{}, map[string]any{"label": "inside"}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if n, _ := db.Table("tags").Count(ctx); n != 0 {
		t.Fatalf("the savepoint write outlived the outer rollback (%d rows)", n)
	}
}
