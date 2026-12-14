package handlers_test

import (
	"regexp"
	"testing"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

var isoMicros = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{6}Z$`)

// PHP casts every date/datetime/timestamp/timestamptz column of a record with
// Carbon (RecordApiResponseService::applyCasts): date columns read `Y-m-d`, the
// rest `Y-m-d\TH:i:s.u\Z` in UTC, whatever the database prints. The expected
// strings below were produced by PHP 8.4 on the real package (SQLite).
func TestRecordTimestampsAreISOLikePHP(t *testing.T) {
	tables := append(testapp.Tables(), schema.NewTable("calendar_items").Public().
		Column("name", schema.TypeText).
		Column("d", schema.TypeTemporal).Detail("d", schema.ColumnInfo{DBType: "date"}).
		Column("dt", schema.TypeTemporal).Detail("dt", schema.ColumnInfo{DBType: "datetime"}).
		Column("tz", schema.TypeTemporal).Detail("tz", schema.ColumnInfo{DBType: "timestamptz"}).
		Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal))
	client := testapp.Auto(t, tables)
	testapp.CreateTables(t, client)
	ctx := client.Context()
	pg := db.From(ctx).Dialect() == db.Postgres
	tzType, tzValue := "timestamp", "2026-01-02 03:04:05.5"
	if pg {
		tzType, tzValue = "timestamptz", "2026-01-02 03:04:05.5+00"
	}
	id := "integer primary key autoincrement"
	if pg {
		id = "bigserial primary key"
	}
	if _, err := db.From(ctx).Exec(ctx, `create table calendar_items (id `+id+`, name text, d date, dt timestamp, tz `+tzType+`, created_at timestamp, updated_at timestamp)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.From(ctx).Exec(ctx, `insert into calendar_items (name, d, dt, tz, created_at, updated_at) values ('a', '2026-01-02', '2026-01-02 03:04:05', '`+tzValue+`', '2026-01-01 00:00:00', '2026-01-01 10:20:30.5')`); err != nil {
		t.Fatal(err)
	}

	check := func(label string, rec map[string]any) {
		t.Helper()
		want := map[string]any{
			"d": "2026-01-02", "dt": "2026-01-02T03:04:05.000000Z", "tz": "2026-01-02T03:04:05.500000Z",
			"created_at": "2026-01-01T00:00:00.000000Z", "updated_at": "2026-01-01T10:20:30.500000Z",
		}
		for k, v := range want {
			if rec[k] != v {
				t.Errorf("%s: %s = %v, want %v", label, k, rec[k], v)
			}
		}
	}
	type one struct {
		Data map[string]any `json:"data"`
	}
	type many struct {
		Data []map[string]any `json:"data"`
	}
	check("show", client.Get("/api/v1/calendar_items/1").AssertOK().JSON[one]().Data)
	check("list", client.Get("/api/v1/calendar_items").AssertOK().JSON[many]().Data[0])

	created := client.PostJSON("/api/v1/calendar_items", map[string]any{"name": "b", "dt": "2026-03-04 05:06:07", "d": "2026-03-04"}).AssertOK().JSON[one]().Data
	if created["dt"] != "2026-03-04T05:06:07.000000Z" || created["d"] != "2026-03-04" {
		t.Errorf("create: dt = %v, d = %v", created["dt"], created["d"])
	}
	for _, k := range []string{"created_at", "updated_at"} {
		if s, _ := created[k].(string); !isoMicros.MatchString(s) {
			t.Errorf("create: %s = %v, want ISO-8601 with microseconds", k, created[k])
		}
	}
	// the cursor keeps the stored value, as PHP builds it from the raw row
	client.Get("/api/v1/calendar_items?limit=1&sortby=created_at").AssertOK()
}

// PHP only casts the main record; the rows of an include keep the stored text
// (verified against the real package: `posts.created_at` stays
// `2026-01-02 03:04:05` under a `users` record that reads ISO).
func TestIncludedRowsKeepStoredTimestampsLikePHP(t *testing.T) {
	client := app(t)
	ctx := client.Context()
	for _, stmt := range []string{
		`insert into orders (number, created_at, updated_at) values ('A-1', '2026-01-01 00:00:00', '2026-01-01 00:00:00')`,
		`insert into order_lines (order_id, sku, qty, created_at, updated_at) values (1, 'S', 1, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
	} {
		if _, err := db.From(ctx).Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	client.Get("/api/v1/orders/1?with=lines").AssertOK().
		AssertJSONPath("data.created_at", "2026-01-01T00:00:00.000000Z").
		AssertJSONPath("data.lines.0.created_at", "2026-01-02 03:04:05")
}
