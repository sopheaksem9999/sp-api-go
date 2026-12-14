package crud_test

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/query"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// These tests need a PostgreSQL server in SP_API_TEST_PG_URL and skip without
// one. The table is created the way the PHP migrations create it: uuid
// primary key and tenant column, json and jsonb, timestamptz, date, numeric
// and bigint columns, `timestamp(0)` bookkeeping columns.

const (
	tenantA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	tenantB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

func pgDocs() *schema.TableSchema {
	return schema.NewTable("pg_docs").Public().IDType(schema.IDUUID).
		Column("tenant_id", schema.TypeUUID).Column("title", schema.TypeText).
		Column("doc", schema.TypeJSON).Column("data", schema.TypeJSON).
		Column("happened_at", schema.TypeTemporal).Column("day", schema.TypeTemporal).
		Column("amount", schema.TypeNumber).Column("n", schema.TypeNumber).
		Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).Column("deleted_at", schema.TypeTemporal).
		TenantColumn("tenant_id").SoftDeletes(true).Required("title")
}

func pgApp(t *testing.T) *laraveltest.Client {
	t.Helper()
	if os.Getenv(testapp.PGURLEnv) == "" {
		t.Skipf("%s is not set", testapp.PGURLEnv)
	}
	client := testapp.Auto(t, []*schema.TableSchema{pgDocs()}, laraveltest.Env(map[string]string{"SP_ENABLE_TENANT_ID": "true"}))
	ctx := client.Context()
	// seen_tenant records app.tenant_id as the INSERT runs: it proves the
	// tenant statement came first in the write transaction.
	statement := `create table pg_docs (
		id uuid primary key, tenant_id uuid not null, title varchar(255) not null,
		doc json, data jsonb, happened_at timestamptz, day date,
		amount numeric(14,2), n bigint,
		created_at timestamp(0) without time zone, updated_at timestamp(0) without time zone, deleted_at timestamp(0) without time zone,
		seen_tenant text default current_setting('app.tenant_id', true))`
	if _, err := db.From(ctx).Exec(ctx, statement); err != nil {
		t.Fatal(err)
	}
	return client
}

func create(t *testing.T, client *laraveltest.Client, tenant string, body map[string]any) map[string]any {
	t.Helper()
	res := client.WithHeader("X-Tenant-ID", tenant).PostJSON("/api/v1/pg_docs", body).AssertOK()
	return res.JSON[struct {
		Data map[string]any `json:"data"`
	}]().Data
}

func listIDs(t *testing.T, client *laraveltest.Client, tenant, query string) []string {
	t.Helper()
	res := client.WithHeader("X-Tenant-ID", tenant).Get("/api/v1/pg_docs?" + query)
	res.AssertOK()
	out := res.JSON[struct {
		Data []map[string]any `json:"data"`
	}]()
	titles := make([]string, len(out.Data))
	for i, row := range out.Data {
		titles[i], _ = row["title"].(string)
	}
	return titles
}

func same(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func seedDocs(t *testing.T, client *laraveltest.Client) []map[string]any {
	t.Helper()
	rows := []map[string]any{
		{"title": "one", "doc": map[string]any{"tier": "gold"}, "data": map[string]any{"k": 1}, "happened_at": "2026-12-01T08:00:00Z", "day": "2026-12-01", "amount": "10.50", "n": 1},
		{"title": "two", "doc": map[string]any{"tier": "silver"}, "data": map[string]any{"k": 2}, "happened_at": "2026-12-03T10:00:00Z", "day": "2026-12-03", "amount": "120.00", "n": 5},
		{"title": "three", "doc": map[string]any{"tier": "gold"}, "data": map[string]any{"k": 3}, "happened_at": "2026-12-05T12:30:00Z", "day": "2026-12-05", "amount": "99.99", "n": 9007199254740993},
	}
	var out []map[string]any
	for _, row := range rows {
		out = append(out, create(t, client, tenantA, row))
	}
	create(t, client, tenantB, map[string]any{"title": "other", "n": 5, "amount": "1.00", "day": "2026-12-03"})
	return out
}

func TestPGInsertWritesTypedColumnsAndReadsThemBack(t *testing.T) {
	client := pgApp(t)
	rows := seedDocs(t, client)
	second := rows[1]
	if second["amount"] != "120.00" && second["amount"] != float64(120) {
		t.Fatalf("amount = %#v", second["amount"])
	}
	if second["day"] != "2026-12-03" {
		t.Fatalf("day = %#v", second["day"])
	}
	// A timestamptz keeps the offset PHP's PDO prints (UTC session): `+00`.
	if second["happened_at"] != "2026-12-03T10:00:00.000000Z" {
		t.Fatalf("happened_at = %#v", second["happened_at"])
	}
	if doc, _ := second["doc"].(map[string]any); doc["tier"] != "silver" {
		t.Fatalf("json doc = %#v", second["doc"])
	}
	if data, _ := second["data"].(map[string]any); data["k"] != float64(2) {
		t.Fatalf("jsonb data = %#v", second["data"])
	}
	// bigint beyond 2^53 survives the write.
	ctx := client.Context()
	var n int64
	if err := db.From(ctx).QueryRowContext(ctx, "select n from pg_docs where title = 'three'").Scan(&n); err != nil || n != 9007199254740993 {
		t.Fatalf("bigint = %d, %v", n, err)
	}
}

func TestPGWriteRunsUnderTheTenantSettingFromItsFirstStatement(t *testing.T) {
	client := pgApp(t)
	seedDocs(t, client)
	ctx := client.Context()
	rows, err := db.From(ctx).QueryContext(ctx, "select tenant_id::text, seen_tenant from pg_docs")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var tenant, seen string
		if err := rows.Scan(&tenant, &seen); err != nil {
			t.Fatal(err)
		}
		if tenant != seen {
			t.Fatalf("row of tenant %s was written under app.tenant_id=%q", tenant, seen)
		}
		n++
	}
	if n != 4 {
		t.Fatalf("rows = %d", n)
	}
}

func TestPGFiltersOnEveryTypedColumn(t *testing.T) {
	client := pgApp(t)
	rows := seedDocs(t, client)
	id := rows[1]["id"].(string)
	q := func(raw string) []string {
		return listIDs(t, client, tenantA, raw+"&sortby=n&order=asc")
	}
	same(t, "uuid eq", q("id=eq."+id), "two")
	same(t, "uuid in", q("id=in.("+id+","+rows[0]["id"].(string)+")"), "one", "two")
	same(t, "uuid neq", q("id=neq."+id), "one", "three")
	same(t, "bigint eq", q("n=eq.5"), "two")
	same(t, "bigint gte", q("n=gte.5"), "two", "three")
	same(t, "bigint beyond 2^53", q("n=eq.9007199254740993"), "three")
	same(t, "bigint in", q("n=in.(1,5)"), "one", "two")
	same(t, "numeric gt", q("amount=gt.99.99"), "two")
	same(t, "numeric eq", q("amount=eq.10.50"), "one")
	same(t, "numeric between", q("amount=between.10,100"), "one", "three")
	same(t, "date eq", q("day=eq.2026-12-03"), "two")
	same(t, "date between", q("day=between.2026-12-02,2026-12-31"), "two", "three")
	same(t, "date gt", q("day=gt.2026-12-03"), "three")
	same(t, "timestamptz gte", q("happened_at=gte."+url.QueryEscape("2026-12-03T10:00:00Z")), "two", "three")
	same(t, "timestamptz lt", q("happened_at=lt."+url.QueryEscape("2026-12-03T10:00:00Z")), "one")
	same(t, "timestamptz between", q("happened_at=between."+url.QueryEscape("2026-12-02T00:00:00Z,2026-12-04T00:00:00Z")), "two")
	same(t, "jsonb eq", q("data=eq."+url.QueryEscape(`{"k": 2}`)), "two")
	same(t, "json (no equality operator) eq", q("doc=eq."+url.QueryEscape(`{"tier":"silver"}`)), "two")
	same(t, "json ilike", q("doc=ilike.*gold*"), "one", "three")
	same(t, "or over typed columns", q("or=(n.eq.1,day.eq.2026-12-05)"), "one", "three")
	// The tenant predicate on a uuid column holds: tenant B's row is invisible.
	same(t, "tenant B", listIDs(t, client, tenantB, "n=eq.5"), "other")
}

func TestPGFilterValuesThePostgresCastWouldRejectMatchNothing(t *testing.T) {
	client := pgApp(t)
	seedDocs(t, client)
	for _, raw := range []string{
		"id=eq.not-a-uuid", "n=eq.abc", "n=in.(1,abc)", "amount=gt.abc", "day=eq.yesterday", "happened_at=gte.tomorrow",
	} {
		got := listIDs(t, client, tenantA, raw)
		if raw == "n=in.(1,abc)" {
			same(t, raw, got, "one") // the castable member still matches
			continue
		}
		same(t, raw, got)
	}
	client.WithHeader("X-Tenant-ID", tenantA).Get("/api/v1/pg_docs/not-a-uuid").AssertNotFound()
}

func TestPGCursorPaginationOnTimestamptzAndNumeric(t *testing.T) {
	client := pgApp(t)
	seedDocs(t, client)
	for _, column := range []string{"happened_at", "amount", "n", "day", "id"} {
		var seen []string
		cursor := ""
		for page := 0; page < 5; page++ {
			target := "/api/v1/pg_docs?per_page=2&cursor_column=" + column
			if cursor != "" {
				target += "&cursor=" + url.QueryEscape(cursor)
			}
			res := client.WithHeader("X-Tenant-ID", tenantA).Get(target).AssertOK()
			body := res.JSON[struct {
				Data []map[string]any `json:"data"`
			}]()
			for _, row := range body.Data {
				seen = append(seen, row["title"].(string))
			}
			cursor = res.Header.Get("X-Cursor")
			if len(body.Data) < 2 || cursor == "" {
				break
			}
		}
		if len(seen) != 3 {
			t.Fatalf("cursor_column=%s walked %v, want three distinct rows", column, seen)
		}
		uniq := map[string]bool{}
		for _, s := range seen {
			uniq[s] = true
		}
		if len(uniq) != 3 {
			t.Fatalf("cursor_column=%s repeated a row: %v", column, seen)
		}
	}
}

func TestPGUpdateAndSoftDeleteAndRestoreWithTypedBinds(t *testing.T) {
	client := pgApp(t)
	rows := seedDocs(t, client)
	id := rows[0]["id"].(string)
	a := client.WithHeader("X-Tenant-ID", tenantA)
	a.PatchJSON("/api/v1/pg_docs/"+id, map[string]any{
		"n": 77, "amount": "5.25", "day": "2026-12-24", "happened_at": "2026-12-24T01:02:03Z",
		"data": map[string]any{"k": 100}, "doc": map[string]any{"tier": "bronze"},
	}).AssertOK().AssertJSONPath("data.n", float64(77)).AssertJSONPath("data.day", "2026-12-24").
		AssertJSONPath("data.happened_at", "2026-12-24T01:02:03.000000Z")
	same(t, "after update", listIDs(t, client, tenantA, "n=eq.77"), "one")
	// Another tenant cannot touch it, and cannot see that it exists.
	client.WithHeader("X-Tenant-ID", tenantB).PatchJSON("/api/v1/pg_docs/"+id, map[string]any{"n": 1}).AssertNotFound()
	a.Delete("/api/v1/pg_docs/" + id).AssertOK()
	same(t, "after delete", listIDs(t, client, tenantA, "n=eq.77"))
	a.PostJSON("/api/v1/pg_docs/"+id+"/restore", nil).AssertOK()
	same(t, "after restore", listIDs(t, client, tenantA, "n=eq.77"), "one")
}

func TestPGUpsertOnTypedMatchColumn(t *testing.T) {
	client := pgApp(t)
	ctx := client.Context()
	if _, err := db.From(ctx).Exec(ctx, "create unique index pg_docs_tn on pg_docs (tenant_id, n)"); err != nil {
		t.Fatal(err)
	}
	a := client.WithHeader("X-Tenant-ID", tenantA)
	for _, title := range []string{"first", "second"} {
		a.PostJSON("/api/v1/pg_docs/upsert?match_on=n", map[string]any{"title": title, "n": 3, "amount": "2.50", "happened_at": "2026-12-09T09:09:09Z"}).AssertOK()
	}
	same(t, "upserted", listIDs(t, client, tenantA, "n=eq.3"), "second")
}

func TestPGColumnTypesAreReadFromInformationSchemaOnceAndCached(t *testing.T) {
	client := pgApp(t)
	ctx := client.Context()
	tables := schema.NewRegistry()
	_ = tables.RegisterTable(pgDocs())
	svc := crud.NewService(tables, query.DefaultOptions(), true)

	got, err := svc.ColumnTypes(ctx, "pg_docs")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"id": "uuid", "tenant_id": "uuid", "title": "varchar", "doc": "json", "data": "jsonb",
		"happened_at": "timestamptz", "day": "date", "amount": "numeric", "n": "bigint",
		"created_at": "timestamp", "updated_at": "timestamp", "deleted_at": "timestamp", "seen_tenant": "text",
	}
	for col, typ := range want {
		if got[col] != typ {
			t.Errorf("column %s = %q, want %q", col, got[col], typ)
		}
	}
	// Cached: dropping the table does not change the answer.
	if _, err := db.From(ctx).Exec(ctx, "alter table pg_docs rename column n to n2"); err != nil {
		t.Fatal(err)
	}
	again, err := svc.ColumnTypes(ctx, "pg_docs")
	if err != nil || again["n"] != "bigint" {
		t.Fatalf("second lookup = %v, %v (want the cached map)", again["n"], err)
	}
	// A table that does not exist has no columns and is not an error; it is not cached.
	none, err := svc.ColumnTypes(ctx, "no_such_table")
	if err != nil || len(none) != 0 {
		t.Fatalf("missing table = %v, %v", none, err)
	}
}
