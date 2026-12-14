package handlers_test

import (
	"testing"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// PHP casts the main record by the declared column type
// (RecordApiResponseService::inferBuiltinCastFromColumnMeta): bool/tinyint(1)
// -> boolean, int types -> integer, float/double/real -> float, decimal and
// numeric -> float. A NULL stays null and a column the select left out is not
// added. The numeric text PostgreSQL returns for numeric becomes a number.
func TestRecordBooleansIntegersAndDecimalsAreCastLikePHP(t *testing.T) {
	tables := append(testapp.Tables(), schema.NewTable("ledger_rows").Public().
		Column("flag", schema.TypeBoolean).Detail("flag", schema.ColumnInfo{DBType: "boolean"}).
		Column("qty", schema.TypeNumber).Detail("qty", schema.ColumnInfo{DBType: "integer"}).
		Column("price", schema.TypeNumber).Detail("price", schema.ColumnInfo{DBType: "numeric(10,2)"}).
		Column("ratio", schema.TypeNumber).Detail("ratio", schema.ColumnInfo{DBType: "double precision"}).
		Column("note", schema.TypeText).
		Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal))
	client := testapp.Auto(t, tables)
	testapp.CreateTables(t, client)
	ctx := client.Context()
	pg := db.From(ctx).Dialect() == db.Postgres
	id, flag, ratio := "integer primary key autoincrement", "integer", "real"
	if pg {
		id, flag, ratio = "bigserial primary key", "boolean", "double precision"
	}
	if _, err := db.From(ctx).Exec(ctx, `create table ledger_rows (id `+id+`, flag `+flag+`, qty integer, price numeric(10,2), ratio `+ratio+`, note text, created_at timestamp, updated_at timestamp)`); err != nil {
		t.Fatal(err)
	}
	flagTrue := "1"
	if pg {
		flagTrue = "true"
	}
	if _, err := db.From(ctx).Exec(ctx, `insert into ledger_rows (flag, qty, price, ratio, note) values (`+flagTrue+`, 7, 12.5, 0.25, 'a')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.From(ctx).Exec(ctx, `insert into ledger_rows (note) values ('empty')`); err != nil {
		t.Fatal(err)
	}
	type many struct {
		Data []map[string]any `json:"data"`
	}
	rows := client.Get("/api/v1/ledger_rows?sortby=id&order=asc").AssertOK().JSON[many]().Data
	full, empty := rows[0], rows[1]
	if full["flag"] != true || full["qty"] != float64(7) || full["price"] != 12.5 || full["ratio"] != 0.25 || full["id"] != float64(1) {
		t.Errorf("cast row = %#v", full)
	}
	for _, k := range []string{"flag", "qty", "price", "ratio"} {
		if v, has := empty[k]; !has || v != nil {
			t.Errorf("null %s = %#v, want null", k, v)
		}
	}
	sel := client.Get("/api/v1/ledger_rows/1?select=flag,price").AssertOK().JSON[struct {
		Data map[string]any `json:"data"`
	}]().Data
	if len(sel) != 2 || sel["flag"] != true || sel["price"] != 12.5 {
		t.Errorf("select row = %#v", sel)
	}
	created := client.PostJSON("/api/v1/ledger_rows", map[string]any{"flag": false, "qty": 3, "price": 9.99}).AssertOK().JSON[struct {
		Data map[string]any `json:"data"`
	}]().Data
	if created["flag"] != false || created["qty"] != float64(3) || created["price"] != 9.99 {
		t.Errorf("create row = %#v", created)
	}
}

// A column declared only by family (no database type) still follows PHP's
// boolean cast: SQLite hands 1/0, the API hands true/false.
func TestBooleanColumnReadsAsBooleanOnEveryDatabase(t *testing.T) {
	client := app(t)
	rec := create(t, client, "accounts", map[string]any{"name": "Acme", "active": true})
	if rec["active"] != true {
		t.Errorf("create active = %#v", rec["active"])
	}
	client.Get(path("accounts", rec)).AssertOK().AssertJSONPath("data.active", true)
}
