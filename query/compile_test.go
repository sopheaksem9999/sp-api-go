package query_test

import (
	"testing"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/query"
)

func TestOperatorsOnSQLite(t *testing.T) {
	ctx, table := seed(t)
	for _, tc := range []struct {
		name  string
		query string
		want  []int64
	}{
		{"eq", "status=eq.open", []int64{1, 3}},
		{"eq on a number", "total=eq.100", []int64{1}},
		{"eq on a boolean", "paid=eq.true", []int64{2, 6}},
		{"neq", "status=neq.open", []int64{2, 4, 5, 6}},
		{"eq list means IN", "status=eq.(open,void)", []int64{1, 3, 4}},
		{"neq list means NOT IN", "status=neq.(open,void)", []int64{2, 5, 6}},
		{"eq keeps commas in a bare value", "notes=eq.Acme, Inc.", []int64{4}},
		{"eq quoted value", `notes=eq."Acme, Inc."`, []int64{4}},
		{"gt", "total=gt.100", []int64{2, 5}},
		{"gte", "total=gte.100", []int64{1, 2, 5}},
		{"lt", "total=lt.50.5", []int64{4, 6}},
		{"lte", "total=lte.50.5", []int64{3, 4, 6}},
		{"like is a substring match", "number=like.INV-00", []int64{1, 2, 3, 4, 5, 6}},
		{"like narrows", "notes=like.late", []int64{3}},
		{"not.like", "notes=not.like.late", []int64{2, 4, 5, 6}},
		{"ilike ignores case", "notes=ilike.LATE", []int64{3}},
		{"not.ilike", "notes=not.ilike.LATE", []int64{2, 4, 5, 6}},
		{"in", "status=in.(open,void)", []int64{1, 3, 4}},
		{"in without parentheses", "status=in.open,void", []int64{1, 3, 4}},
		{"in with a quoted item", `notes=in.("Acme, Inc.",x)`, []int64{4, 5, 6}},
		{"not.in", "status=not.in.(open,void)", []int64{2, 5, 6}},
		{"not_in", "status=not_in.(open,void)", []int64{2, 5, 6}},
		{"is.null", "notes=is.null", []int64{1}},
		{"is.not_null", "notes=is.not_null", []int64{2, 3, 4, 5, 6}},
		{"not.is.null", "notes=not.is.null", []int64{2, 3, 4, 5, 6}},
		{"is.true", "paid=is.true", []int64{2, 6}},
		{"is.false", "paid=is.false", []int64{1, 3, 4, 5}},
		{"between", "total=between.50,250", []int64{1, 2, 3}},
		{"not_between", "total=not_between.50,250", []int64{4, 5, 6}},
		{"starts_with", "number=starts_with.INV-00", []int64{1, 2, 3, 4, 5, 6}},
		{"ends_with", "number=ends_with.3", []int64{3}},
		{"date_eq", "created_at=date_eq.2026-01-05", []int64{5, 6}},
		{"date_gte", "created_at=date_gte.2026-01-04", []int64{4, 5, 6}},
		{"empty: null or empty string on text", "notes=empty.null", []int64{1, 2}},
		{"not_empty", "notes=not_empty.null", []int64{3, 4, 5, 6}},
		{"value-less empty", "notes=empty", []int64{1, 2}},
		{"two filters are ANDed", "status=eq.open&total=gt.60", []int64{1}},
		{"multi-column key ORs the columns", "status,notes=eq.x", []int64{5, 6}},
		{"a filter on an unknown column is ignored", "nope=eq.1", []int64{1, 2, 3, 4, 5, 6}},
		{"a non-operator value is ignored", "status=open", []int64{1, 2, 3, 4, 5, 6}},
		{"eq.null is ignored like PHP", "status=eq.null", []int64{1, 2, 3, 4, 5, 6}},
		{"(any) modifier ORs the values", "status=eq(any).{open,void}", []int64{1, 3, 4}},
		{"(all) modifier ANDs the values", "number=like(all).{INV,00}", []int64{1, 2, 3, 4, 5, 6}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantIDs(t, ids(t, ctx, table, tc.query), tc.want...)
		})
	}
}

func TestBooleanGroups(t *testing.T) {
	ctx, table := seed(t)
	for _, tc := range []struct {
		name  string
		query string
		want  []int64
	}{
		{"or", "or=(status.eq.void,total.gt.500)", []int64{4, 5}},
		{"and", "and=(status.eq.open,total.gt.60)", []int64{1}},
		{"nested and inside or", "or=(status.eq.void,and(status.eq.open,total.gt.60))", []int64{1, 4}},
		{"nested or inside and", "and=(total.gt.40,or(status.eq.paid,status.eq.void))", []int64{2}},
		{"quoted value keeps its comma", `or=(notes.eq."Acme, Inc.",status.eq.draft)`, []int64{4, 5}},
		{"not. inside a group", "or=(status.not.eq.open,total.gt.60)", []int64{1, 2, 4, 5, 6}},
		{"malformed parts are skipped", "or=(status.eq.void,garbage,nope.eq.1)", []int64{4}},
		{"group and plain filter", "or=(status.eq.void,status.eq.open)&total=lt.60", []int64{3, 4}},
		{"empty group is ignored", "or=()", []int64{1, 2, 3, 4, 5, 6}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantIDs(t, ids(t, ctx, table, tc.query), tc.want...)
		})
	}
}

func TestRelationFilters(t *testing.T) {
	ctx, table := seed(t)
	for _, tc := range []struct {
		name  string
		query string
		want  []int64
	}{
		{"belongsTo EXISTS", "customer.name=eq.Acme", []int64{1, 2}},
		{"belongsTo with like", "customer.tier=like.silver", []int64{3, 4}},
		{"soft-deleted related rows never match", "customer.name=eq.Gone", nil},
		{"hasMany EXISTS", "lines.sku=eq.A", []int64{1, 6}},
		{"relation in a group", "or=(customer.name.eq.Globex,lines.sku.eq.A)", []int64{1, 3, 4, 6}},
		{"unknown relation is ignored", "ghost.name=eq.x", []int64{1, 2, 3, 4, 5, 6}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantIDs(t, ids(t, ctx, table, tc.query), tc.want...)
		})
	}
}

func TestRelationFilterIsTenantScoped(t *testing.T) {
	ctx, _ := seed(t)
	if _, err := db.From(ctx).Exec(ctx, `alter table customers add column tenant_id text`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.From(ctx).Exec(ctx, `update customers set tenant_id = 'a' where id in (1, 3)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.From(ctx).Exec(ctx, `update customers set tenant_id = 'b' where id = 2`); err != nil {
		t.Fatal(err)
	}
	table := testSchema(t)
	customers, _, _ := table.Related("customer")
	customers.TenantColumn("tenant_id")

	spec, perr := query.ParseRequest(mustValues(t, "customer.tier=like.gold"), table)
	if perr != nil {
		t.Fatal(perr)
	}
	q, perr := query.Apply(ctx, db.Table("invoices"), spec, table, query.WithTenant("b"))
	if perr != nil {
		t.Fatal(perr)
	}
	rows, err := query.FetchRows(ctx, q)
	if err != nil || len(rows) != 0 {
		t.Fatalf("tenant b sees gold customers of tenant a: %v %v", rows, err)
	}
}

func TestPostgresOnlyOperatorsAreRejectedOnSQLite(t *testing.T) {
	ctx, table := seed(t)
	if db.From(ctx).Dialect() == db.Postgres {
		t.Skip("PostgreSQL supports these operators")
	}
	for _, raw := range []string{
		"notes=fts.late", "notes=plfts.late", "notes=phfts.late", "notes=wfts.late",
		"notes=cs.{a}", "notes=cd.{a}", "notes=ov.{a}", "notes=not.cs.{a}",
		"notes=regex.^a", "notes=imatch.^a",
	} {
		t.Run(raw, func(t *testing.T) {
			spec, perr := query.ParseRequest(mustValues(t, raw), table)
			if perr != nil {
				t.Fatalf("parsing is dialect-free, got %v", perr)
			}
			_, perr = query.Apply(ctx, db.Table("invoices"), spec, table)
			assertInvalid(t, perr)
		})
	}
}

func TestPostgresOnlyOperatorsCompileOnPostgres(t *testing.T) {
	// Needs SP_API_TEST_PG_URL; runs the same SQL shapes against a real server.
	client := newPG(t)
	ctx := client.Context()
	conn := db.From(ctx)
	if _, err := conn.Exec(ctx, `create temp table invoices (id bigint primary key, notes text, tags text[], meta jsonb)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `insert into invoices values (1, 'late payment', '{a,b}', '{"k":1}'), (2, 'on time', '{c}', '{}')`); err != nil {
		t.Fatal(err)
	}
	table := testSchema(t)
	table.Column("tags", "array").Column("meta", "json")
	for raw, want := range map[string][]int64{
		"notes=plfts.late":       {1},
		"notes=not.plfts.late":   {2},
		"notes=wfts.late":        {1},
		"notes=phfts.on time":    {2},
		"tags=cs.{a}":            {1},
		"tags=ov.{a,c}":          {1, 2},
		"meta=cs.{\"k\":1}":      {1},
		"notes=regex.^late":      {1},
		"notes=not.imatch.^LATE": {2},
	} {
		spec, perr := query.ParseRequest(mustValues(t, raw+"&sortby=id&order=asc"), table)
		if perr != nil {
			t.Fatalf("%s: %v", raw, perr)
		}
		q, perr := query.Apply(ctx, db.Table("invoices"), spec, table)
		if perr != nil {
			t.Fatalf("%s: %v", raw, perr)
		}
		rows, err := query.FetchRows(ctx, q)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		var got []int64
		for _, r := range rows {
			got = append(got, r["id"].(int64))
		}
		wantIDs(t, got, want...)
	}
}

func TestSearchAndS(t *testing.T) {
	ctx, table := seed(t)
	// `search` matches the Searchable columns (number, notes).
	wantIDs(t, ids(t, ctx, table, "search=late"), 3)
	wantIDs(t, ids(t, ctx, table, "search=INV-00"), 1, 2, 3, 4, 5, 6)
	wantIDs(t, ids(t, ctx, table, "search=nothing"))
	// `s` matches every text column, plus number columns for a numeric keyword.
	wantIDs(t, ids(t, ctx, table, "s=Acme"), 4)
	wantIDs(t, ids(t, ctx, table, "s=999"), 5)
	wantIDs(t, ids(t, ctx, table, "s=late"), 3)
}

func TestSelectAndSortAreAppliedToTheQuery(t *testing.T) {
	ctx, table := seed(t)
	spec, perr := query.ParseRequest(mustValues(t, "select=id,number,customer(name)&sortby=total&order=asc"), table)
	if perr != nil {
		t.Fatal(perr)
	}
	q, perr := query.Apply(ctx, db.Table("invoices"), spec, table)
	if perr != nil {
		t.Fatal(perr)
	}
	rows, err := query.FetchRows(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 6 || rows[0]["id"] != int64(4) || rows[5]["id"] != int64(5) {
		t.Fatalf("not sorted by total asc: %v", rows)
	}
	if len(rows[0]) != 2 {
		t.Fatalf("select=id,number should give two columns, got %v", rows[0])
	}
}
