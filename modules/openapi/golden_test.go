package openapi_test

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/sopheaksem9999/sp-api-go/modules/openapi"
	"github.com/sopheaksem9999/sp-api-go/modules/rpc"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// The golden files are what PHP sp-laravel-api (OpenApiService) generates for
// the fixture in testdata/php_golden_generator.php.txt, built-in tables removed.

func goldenSource(t testing.TB) openapi.Source {
	t.Helper()
	tables := []*schema.TableSchema{
		schema.NewTable("categories").PmsName("categories").
			Column("id", schema.TypeNumber).Detail("id", schema.ColumnInfo{DBType: "bigint", NotNull: true}).
			Column("name", schema.TypeText).Detail("name", schema.ColumnInfo{DBType: "string", NotNull: true}).
			Column("slug", schema.TypeText).Detail("slug", schema.ColumnInfo{DBType: "string"}).
			Relation(schema.HasMany("products", "products", "category_id")),
		schema.NewTable("products").PmsName("products").SoftDeletes(true).TenantColumn("tenant_id").VersionColumn("version").
			Permissions("create", "products.create", "products.manage").
			Column("id", schema.TypeNumber).Detail("id", schema.ColumnInfo{DBType: "bigint", NotNull: true}).
			Column("category_id", schema.TypeNumber).Detail("category_id", schema.ColumnInfo{DBType: "bigint"}).
			Column("name", schema.TypeText).Detail("name", schema.ColumnInfo{DBType: "string", NotNull: true}).
			Column("price", schema.TypeNumber).Detail("price", schema.ColumnInfo{DBType: "decimal", NotNull: true}).
			Column("qty", schema.TypeNumber).Detail("qty", schema.ColumnInfo{DBType: "integer"}).
			Column("status", schema.TypeText).
			Column("active", schema.TypeBoolean).Detail("active", schema.ColumnInfo{DBType: "boolean"}).
			Column("meta", schema.TypeJSON).Detail("meta", schema.ColumnInfo{DBType: "json"}).
			Column("launched_on", schema.TypeTemporal).Detail("launched_on", schema.ColumnInfo{DBType: "date"}).
			Column("secret", schema.TypeText).Hidden("secret").
			Column("version", schema.TypeNumber).Detail("version", schema.ColumnInfo{DBType: "integer"}).
			Column("tenant_id", schema.TypeNumber).Detail("tenant_id", schema.ColumnInfo{DBType: "bigint"}).
			Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).Column("deleted_at", schema.TypeTemporal).
			Searchable("name").
			Relation(schema.BelongsTo("category", "categories", "category_id")),
		schema.NewTable("notes").PmsName("notes").AuthRead(false).Disable("delete").
			Column("id", schema.TypeUUID).Detail("id", schema.ColumnInfo{DBType: "uuid", NotNull: true}).
			Column("body", schema.TypeText).Detail("body", schema.ColumnInfo{DBType: "text", NotNull: true}),
	}
	// PHP's notes id is a uuid column on an integer-keyed config: model it as a
	// string key so the primary key is not typed bigint.
	tables[2].IDType(schema.IDUUID)

	d := rpc.NewDispatcher()
	noop := func(*rpc.Context) (any, error) { return nil, nil }
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(d.RegisterGlobal("ping", noop, rpc.Methods("GET"), rpc.Public(), rpc.Describe("Health check")))
	must(d.RegisterGlobal("status", noop, rpc.Methods("GET", "POST"), rpc.Title("Run report"),
		rpc.PayloadSchema(map[string]any{"type": "object", "properties": map[string]any{"verbose": map[string]any{"type": "boolean"}}})))
	must(d.RegisterTable("products", "{sku}", noop, rpc.Methods("GET"), rpc.Describe("Lookup by SKU")))
	must(d.RegisterTable("products", "restock", noop, rpc.Methods("POST"), rpc.Describe("Restock a product"),
		rpc.PayloadSchema(map[string]any{
			"type": "object", "required": []any{"sku", "qty"},
			"properties": map[string]any{
				"sku": map[string]any{"type": "string", "description": "Stock unit"},
				"qty": map[string]any{"type": "integer", "minimum": 1},
			},
		}),
		rpc.QuerySchema(map[string]any{"type": "object", "properties": map[string]any{"dry_run": map[string]any{"type": "boolean", "description": "Preview only"}}}),
		rpc.ResponseSchema(map[string]any{"type": "object", "required": []any{"ok"}, "properties": map[string]any{"ok": map[string]any{"type": "boolean"}}})))
	return openapi.Source{Tables: tables, Dispatcher: d, Settings: openapi.Settings{
		AppName: "Golden", ServerURL: "http://localhost", APIPrefix: "api/v1", RPCPrefix: "rpc",
		TenantEnabled: true, TenantHeader: "X-Tenant-ID", TenantColumn: "tenant_id",
		PerPageMax: 10000, DefaultPerPage: 25, MaxDepth: 10, IDType: "integer", BulkOperations: true,
		PaginationMode: "cursor", CursorColumn: "id", CursorComposite: true,
	}}
}

// phpGolden loads the PHP document with the known deviations applied to it:
// PHP names hidden columns in the write schema, the filter parameters and the
// sortby enum, and cites its config file paths as the source of an operation.
func phpGolden(t testing.TB) map[string]any {
	t.Helper()
	raw, err := os.ReadFile("testdata/php_openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, table := range []string{"categories", "products", "notes"} {
		text = strings.ReplaceAll(text, "config/records/tables/"+table+".php", "sp-api table `"+table+"`")
	}
	for _, fn := range []string{"ping", "status"} {
		text = strings.ReplaceAll(text, "config/records/global-functions/"+fn+".php", "sp-api global function `"+fn+"`")
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc["components"].(map[string]any)["schemas"].(map[string]any)["ProductsWrite"].(map[string]any)["properties"].(map[string]any), "secret")
	get := doc["paths"].(map[string]any)["/api/v1/products"].(map[string]any)["get"].(map[string]any)
	var params []any
	for _, p := range get["parameters"].([]any) {
		pm := p.(map[string]any)
		if pm["name"] == "secret" {
			continue
		}
		if pm["name"] == "sortby" {
			var enum []any
			for _, v := range pm["schema"].(map[string]any)["enum"].([]any) {
				if v != "secret" {
					enum = append(enum, v)
				}
			}
			pm["schema"].(map[string]any)["enum"] = enum
		}
		params = append(params, p)
	}
	get["parameters"] = params
	// PHP lists tables in config order and the Go registry sorts by name.
	return doc
}

func diff(path string, want, got any, out *[]string) { diffN(path, want, got, out, 12) }

func diffN(path string, want, got any, out *[]string, limit int) {
	if len(*out) >= limit {
		return
	}
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			*out = append(*out, fmt.Sprintf("%s: PHP object, Go %T", path, got))
			return
		}
		keys := map[string]bool{}
		for k := range w {
			keys[k] = true
		}
		for k := range g {
			keys[k] = true
		}
		sorted := make([]string, 0, len(keys))
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			wv, wok := w[k]
			gv, gok := g[k]
			switch {
			case !gok:
				*out = append(*out, fmt.Sprintf("%s/%s: missing in Go", path, k))
			case !wok:
				*out = append(*out, fmt.Sprintf("%s/%s: extra in Go (%.80v)", path, k, gv))
			default:
				diffN(path+"/"+k, wv, gv, out, limit)
			}
		}
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			*out = append(*out, fmt.Sprintf("%s: PHP array of %d, Go %s", path, len(w), shape(got)))
			return
		}
		for i := range w {
			diffN(fmt.Sprintf("%s[%d]", path, i), w[i], g[i], out, limit)
		}
	default:
		if !reflect.DeepEqual(want, got) {
			*out = append(*out, fmt.Sprintf("%s: PHP %.140q, Go %.140q", path, fmt.Sprint(want), fmt.Sprint(got)))
		}
	}
}

func roundTrip(t testing.TB, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDocumentMatchesPHP(t *testing.T) {
	want := phpGolden(t)
	got := roundTrip(t, openapi.Generate(goldenSource(t)))
	var out []string
	diff("", want, got, &out)
	if len(out) > 0 {
		t.Fatalf("the document differs from PHP:\n%s", strings.Join(out, "\n"))
	}
}

func TestLLMSMatchesPHP(t *testing.T) {
	raw, err := os.ReadFile("testdata/php_llms.txt")
	if err != nil {
		t.Fatal(err)
	}
	// PHP counts the two built-in tables of its fixture; Go has none registered.
	want := strings.Replace(string(raw), "Configured tables: 5", "Configured tables: 3", 1)
	want = strings.Replace(want, "Configured global functions: 2", "Configured global functions: 2", 1)
	if got := openapi.LLMS(goldenSource(t)); got != want {
		t.Fatalf("llms.txt differs from PHP:\n--- Go\n%s\n--- PHP\n%s", got, want)
	}
}

// shape names a value without printing it: a list prints its length, anything
// else its type.
func shape(v any) string {
	if l, ok := v.([]any); ok {
		return fmt.Sprintf("array of %d", len(l))
	}
	return fmt.Sprintf("%T", v)
}
