package schema_test

import (
	"slices"
	"testing"

	"github.com/sopheaksem9999/sp-api-go/schema"
)

func TestBuilderAndAccessors(t *testing.T) {
	tbl := schema.NewTable("invoices").
		IDType(schema.IDUUID).
		TenantColumn("tenant_id").VersionColumn("version").
		SoftDeletes(true).Userstamps(true).MCP(true).BulkOperations(true).
		Column("number", schema.TypeText).Column("secret", schema.TypeText).
		Hidden("secret").
		Searchable("number", "secret", "missing").
		Filterable("number", "secret").Sortable("number")

	if tbl.Name() != "invoices" || tbl.Key() != "id" || tbl.KeyType() != schema.IDUUID ||
		tbl.Tenant() != "tenant_id" || tbl.Version() != "version" ||
		!tbl.HasSoftDeletes() || !tbl.HasUserstamps() || !tbl.IsMCP() || !tbl.AllowsBulk() {
		t.Fatalf("accessors drifted: %+v", tbl)
	}
	// The primary key is a column even when it was never declared.
	if def, ok := tbl.ColumnDef("id"); !ok || def.Type != schema.TypeUUID {
		t.Fatalf("id = %+v, %v", def, ok)
	}
	if cols := tbl.Columns(); cols[0].Name != "id" || len(cols) != 3 {
		t.Fatalf("columns = %+v", cols)
	}
	// Hidden wins over Filterable and Searchable; unknown names are never exposed.
	if tbl.IsFilterable("secret") || !tbl.IsFilterable("number") || tbl.IsFilterable("missing") {
		t.Fatal("filterable set is wrong")
	}
	if tbl.IsFilterable("id") {
		t.Fatal("Filterable(...) is an allow-list: id was not listed")
	}
	if !tbl.IsSortable("number") || tbl.IsSortable("secret") || tbl.IsSortable("id") {
		t.Fatal("sortable set is wrong")
	}
	if got := tbl.SearchColumns(); !slices.Equal(got, []string{"number"}) {
		t.Fatalf("search columns = %v", got)
	}
	if !tbl.IsHidden("secret") || !slices.Equal(tbl.HiddenColumns(), []string{"secret"}) {
		t.Fatal("hidden columns lost")
	}
}

func TestEveryDeclaredColumnIsFilterableByDefault(t *testing.T) {
	tbl := schema.NewTable("t").Column("a", schema.TypeText).Column("b", schema.TypeNumber).Hidden("b")
	if !tbl.IsFilterable("a") || !tbl.IsFilterable("id") || tbl.IsFilterable("b") {
		t.Fatal("defaults drifted")
	}
	if got := tbl.FilterableColumns(); !slices.Equal(got, []string{"id", "a"}) {
		t.Fatalf("filterable = %v", got)
	}
}

func TestColumnRedeclarationReplaces(t *testing.T) {
	tbl := schema.NewTable("t").Column("a", schema.TypeText).Column("a", schema.TypeNumber)
	if def, _ := tbl.ColumnDef("a"); def.Type != schema.TypeNumber || len(tbl.Columns()) != 2 {
		t.Fatalf("columns = %+v", tbl.Columns())
	}
}

func TestRegistry(t *testing.T) {
	reg := schema.NewRegistry()
	b, a := schema.NewTable("b"), schema.NewTable("a")
	for _, tbl := range []*schema.TableSchema{b, a} {
		if err := reg.RegisterTable(tbl); err != nil {
			t.Fatal(err)
		}
	}
	if got, ok := reg.Get("a"); !ok || got != a {
		t.Fatal("Get lost the table")
	}
	if _, ok := reg.Get("zzz"); ok {
		t.Fatal("Get invented a table")
	}
	list := reg.List()
	if len(list) != 2 || list[0] != a || list[1] != b {
		t.Fatalf("List must be ordered by name: %v", list)
	}
	if reg.RegisterTable(schema.NewTable("a")) == nil {
		t.Fatal("a duplicate must be an error")
	}
	if reg.RegisterTable(nil) == nil || reg.RegisterTable(schema.NewTable("")) == nil {
		t.Fatal("nil and nameless tables must be errors")
	}
}

func TestRelationsResolveThroughTheRegistry(t *testing.T) {
	reg := schema.NewRegistry()
	customers := schema.NewTable("customers").Column("name", schema.TypeText)
	invoices := schema.NewTable("invoices").
		Relation(schema.BelongsTo("customer", "customers", "customer_id")).
		Relation(schema.HasMany("lines", "lines", "invoice_id"))
	_ = reg.RegisterTable(customers)
	_ = reg.RegisterTable(invoices)

	target, rel, ok := invoices.Related("customer")
	if !ok || target != customers || rel.Kind != schema.KindBelongsTo || rel.ForeignKey != "customer_id" || rel.OwnerKey != "id" {
		t.Fatalf("customer = %v %+v %v", target, rel, ok)
	}
	if _, _, ok := invoices.Related("lines"); ok {
		t.Fatal("a relation to an unregistered table must not resolve")
	}
	if _, _, ok := invoices.Related("ghost"); ok {
		t.Fatal("an unknown relation must not resolve")
	}
	if _, _, ok := schema.NewTable("loose").Related("x"); ok {
		t.Fatal("a table outside a registry resolves nothing")
	}
}
