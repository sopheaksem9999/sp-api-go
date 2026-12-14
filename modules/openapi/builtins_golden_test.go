package openapi_test

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
	"github.com/sopheaksem9999/sp-api-go/modules/audit"
	"github.com/sopheaksem9999/sp-api-go/modules/openapi"
	"github.com/sopheaksem9999/sp-api-go/modules/rpc"
	"github.com/sopheaksem9999/sp-api-go/modules/webhooks"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// The built-in tables (sp_roles, sp_permissions, sp_webhook_*, sp_audit_logs,
// sp_attachments*) are pinned to the fragments PHP OpenApiService generates for
// them: testdata/php_builtins_openapi.json (defaults) and
// testdata/php_builtins_gated_openapi.json (the attachment functions behind
// direct_upload and preview_url_enabled). testdata/php_builtins_generator.php.txt
// is the PHPUnit harness that produced both, with tenancy on, id_type integer.
//
// The generated clients (JS and Dart typegen) read this document, so the
// schemas, parameters and operations of every built-in table must match.

var sourceTextPHP = regexp.MustCompile("config/records/tables/(sp_[a-z_]+)\\.php")

// builtinSource registers the built-in tables the way the package does.
func builtinSource(t testing.TB, gated bool) openapi.Source {
	t.Helper()
	const tenant = "tenant_id"
	var tables []*schema.TableSchema
	tables = append(tables, access.PermissionTables(tenant)...)
	tables = append(tables, audit.AuditTable("integer", tenant))
	tables = append(tables, webhooks.Tables("integer", tenant)...)
	tables = append(tables, attachments.Tables(tenant, false)...)

	d := rpc.NewDispatcher()
	noop := func(*rpc.Context) (any, error) { return nil, nil }
	for _, fn := range []struct {
		name     string
		segments []string
		desc     string
	}{
		{"stats", nil, "Get audit statistics"},
		{"field-timeline", audit.Segments, "Get field timeline"},
		{"field-stats", audit.Segments, "Get field statistics"},
	} {
		if err := d.RegisterTable(audit.Table, fn.name, noop, rpc.Methods("GET"),
			rpc.Permissions("manage-audit-logs"), rpc.Segments(fn.segments...), rpc.Describe(fn.desc)); err != nil {
			t.Fatal(err)
		}
	}
	return (openapi.Source{TableFunctions: map[string][]*rpc.Function{attachments.Table: attachments.DocFunctions(gated, gated)}, Tables: tables, Dispatcher: d, Settings: openapi.Settings{
		AppName: "Builtins", ServerURL: "http://localhost", APIPrefix: "api", RPCPrefix: "rpc",
		TenantEnabled: true, TenantHeader: "X-Tenant-ID", TenantColumn: tenant,
		PerPageMax: 10000, DefaultPerPage: 25, MaxDepth: 10, IDType: "integer", BulkOperations: true,
		PaginationMode: "cursor", CursorColumn: "id", CursorComposite: true,
	}})
}

func loadJSON(t testing.TB, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := sourceTextPHP.ReplaceAllString(string(raw), "sp-api table `$1`")
	var doc map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// hiddenColumns are never named in a Go response: sp_attachments.disk/path
// (where a file is stored) and sp_webhook_endpoints.secret. PHP lists them in the
// read schema of sp_attachments and in the filter parameters and sortby values;
// the document leaves them out of every schema, parameter and enum (a documented
// deviation: the public document never names a hidden column).
var hiddenColumns = map[string][]string{
	"Sp_attachments":       {"disk", "path"},
	"Sp_webhook_endpoints": {"secret"},
}

// dropHidden removes the hidden columns from the PHP fragment: the schemas (and
// their required lists), and the filter parameters and sortby values.
func dropHidden(doc map[string]any) {
	schemas, _ := doc["schemas"].(map[string]any)
	paths, _ := doc["paths"].(map[string]any)
	for name, cols := range hiddenColumns {
		for _, suffix := range []string{"", "Read", "Write"} {
			s, _ := schemas[name+suffix].(map[string]any)
			if s == nil {
				continue
			}
			props, _ := s["properties"].(map[string]any)
			required, _ := s["required"].([]any)
			kept := []any{}
			for _, r := range required {
				if !contains(cols, r.(string)) {
					kept = append(kept, r)
				}
			}
			s["required"] = kept
			for _, c := range cols {
				delete(props, c)
			}
		}
		item, _ := paths["/api/"+strings.ToLower(name)].(map[string]any)
		get, _ := item["get"].(map[string]any)
		if get == nil {
			continue
		}
		var keep []any
		for _, p := range get["parameters"].([]any) {
			pm := p.(map[string]any)
			if contains(cols, pm["name"].(string)) {
				continue
			}
			if pm["name"] == "sortby" {
				var enum []any
				for _, v := range pm["schema"].(map[string]any)["enum"].([]any) {
					if !contains(cols, v.(string)) {
						enum = append(enum, v)
					}
				}
				pm["schema"].(map[string]any)["enum"] = enum
			}
			keep = append(keep, p)
		}
		get["parameters"] = keep
	}
	// the read and base descriptions of a table with hidden columns say so
	for _, suffix := range []string{"", "Read"} {
		if s, ok := schemas["Sp_attachments"+suffix].(map[string]any); ok {
			sep := " and"
			if suffix == "Read" {
				sep = ", and"
			}
			s["description"] = strings.TrimSuffix(s["description"].(string), ")") + sep + " columns hidden via `columnHiddens`)"
		}
	}
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// The operations below differ at runtime, not in the document, so the test
// leaves them out rather than pin a lie in either direction. They are reported
// in the ticket (SPAPI-144) as runtime deviations:
//
//   - PHP leaves canUpsert/canCreate on for sp_attachments and the webhook
//     deliveries (whose isAuthWrite=false only drops the bearer requirement);
//     sp-api turns create/upsert/update/delete off there.
//   - sp_roles: PHP sets canUpsert=false; sp-api serves the upsert routes.
var phpOnly = []string{
	"/api/sp_attachments/upsert", "/api/sp_attachments/bulk/upsert",
	"/api/sp_webhook_deliveries/bulk/create", "/api/sp_webhook_deliveries/bulk/delete",
	"/api/sp_webhook_deliveries/bulk/update", "/api/sp_webhook_deliveries/bulk/upsert",
	"/api/sp_webhook_deliveries/upsert", "/api/sp_webhook_deliveries/{id}/force",
}

// phpOnlyOps are single operations (path, method) PHP documents and sp-api does not serve.
var phpOnlyOps = [][2]string{
	{"/api/sp_webhook_deliveries", "post"},
	{"/api/sp_webhook_deliveries/{id}", "put"},
	{"/api/sp_webhook_deliveries/{id}", "patch"},
	{"/api/sp_webhook_deliveries/{id}", "delete"},
}

var goOnly = []string{"/api/sp_roles/upsert", "/api/sp_roles/bulk/upsert"}

func applyDeviations(want, got map[string]any) {
	wp, gp := want["paths"].(map[string]any), got["paths"].(map[string]any)
	for _, p := range phpOnly {
		delete(wp, p)
	}
	for _, o := range phpOnlyOps {
		if item, ok := wp[o[0]].(map[string]any); ok {
			delete(item, o[1])
		}
	}
	for _, p := range goOnly {
		delete(gp, p)
	}
}

// searchTextPHP is PHP's list-operation text for a table without `searchable`;
// the package serves `search` over the columns it declares (a runtime
// difference), and the audit table has no `user` relation to embed.
func normalizeDocText(want map[string]any) {
	paths, _ := want["paths"].(map[string]any)
	for path, item := range paths {
		if !strings.HasPrefix(path, "/api/sp_") || strings.Count(path, "/") != 2 {
			continue
		}
		get, _ := item.(map[string]any)["get"].(map[string]any)
		for _, p := range get["parameters"].([]any) {
			pm := p.(map[string]any)
			switch {
			case pm["name"] == "search":
				pm["description"] = "SEARCH"
			case pm["name"] == "select" && path == "/api/sp_audit_logs":
				pm["example"] = "*"
			}
		}
		if path == "/api/sp_audit_logs" {
			// PHP's config relates `user_id` to the host's users table
			get["description"] = "AUDIT"
		}
	}
}

func subset(doc map[string]any) map[string]any {
	out := map[string]any{"schemas": map[string]any{}, "paths": map[string]any{}, "tags": []any{}}
	comps, _ := doc["components"].(map[string]any)
	for k, v := range comps["schemas"].(map[string]any) {
		if strings.HasPrefix(k, "Sp_") {
			out["schemas"].(map[string]any)[k] = v
		}
	}
	for k, v := range doc["paths"].(map[string]any) {
		if strings.Contains(k, "/api/sp_") {
			out["paths"].(map[string]any)[k] = v
		}
	}
	var tags []any
	for _, tg := range doc["tags"].([]any) {
		if strings.HasPrefix(tg.(map[string]any)["name"].(string), "Sp ") {
			tags = append(tags, tg)
		}
	}
	out["tags"] = tags
	return out
}

func TestBuiltinTablesMatchPHP(t *testing.T) {
	want := loadJSON(t, "testdata/php_builtins_openapi.json")
	dropHidden(want)
	got := subset(roundTrip(t, openapi.Generate(builtinSource(t, false))).(map[string]any))
	applyDeviations(want, got)
	normalizeDocText(want)
	normalizeDocText(got)
	byName(want)
	byName(got)
	var out []string
	diffN("", want, got, &out, 40)
	if len(out) > 0 {
		t.Fatalf("the built-in tables differ from PHP (%d shown):\n%s", len(out), strings.Join(out, "\n"))
	}
}

// TestBuiltinGatedAttachmentFunctionsMatchPHP: with direct uploads and preview
// URLs on, the extra attachment functions appear as in PHP.
func TestBuiltinGatedAttachmentFunctionsMatchPHP(t *testing.T) {
	want := loadJSON(t, "testdata/php_builtins_gated_openapi.json")
	full := subset(roundTrip(t, openapi.Generate(builtinSource(t, true))).(map[string]any))
	got := map[string]any{"paths": map[string]any{}}
	for p := range want["paths"].(map[string]any) {
		if v, ok := full["paths"].(map[string]any)[p]; ok {
			got["paths"].(map[string]any)[p] = v
		}
	}
	var out []string
	diffN("", want, got, &out, 40)
	if len(out) > 0 {
		t.Fatalf("the gated attachment functions differ from PHP (%d shown):\n%s", len(out), strings.Join(out, "\n"))
	}
}

// TestBuiltinGatedFunctionsAbsentByDefault: without the settings the gated
// functions are not documented (PHP removes them from the registry).
func TestBuiltinGatedFunctionsAbsentByDefault(t *testing.T) {
	got := subset(roundTrip(t, openapi.Generate(builtinSource(t, false))).(map[string]any))
	for _, p := range []string{"create-upload-url", "complete-upload", "{id}/preview", "sign-multipart-part"} {
		if _, ok := got["paths"].(map[string]any)["/api/sp_attachments/rpc/"+p]; ok {
			t.Errorf("%s is documented without its setting", p)
		}
	}
}

// byName orders the tags by name: PHP lists the tables in config order and the
// registry sorts them.
func byName(doc map[string]any) {
	tags, _ := doc["tags"].([]any)
	sort.Slice(tags, func(i, j int) bool {
		return tags[i].(map[string]any)["name"].(string) < tags[j].(map[string]any)["name"].(string)
	})
}

// keyOrder is a JSON object's keys in document order.
type keyOrder []string

func (k *keyOrder) UnmarshalJSON(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil { // {
		return err
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		*k = append(*k, tok.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return err
		}
	}
	return nil
}

type schemaOrders struct {
	Schemas    map[string]struct{ Properties keyOrder } `json:"schemas"`
	Components struct {
		Schemas map[string]struct{ Properties keyOrder } `json:"schemas"`
	} `json:"components"`
}

// TestBuiltinPropertyOrderMatchesPHP: the generated clients emit fields in
// document order, so a schema lists its properties in column order as PHP does.
func TestBuiltinPropertyOrderMatchesPHP(t *testing.T) {
	phpRaw, err := os.ReadFile("testdata/php_builtins_openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var php, goDoc schemaOrders
	if err := json.Unmarshal(phpRaw, &php); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(openapi.Generate(builtinSource(t, false)))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &goDoc); err != nil {
		t.Fatal(err)
	}
	hidden := func(schemaName, col string) bool {
		base := strings.TrimSuffix(strings.TrimSuffix(schemaName, "Read"), "Write")
		return contains(hiddenColumns[base], col)
	}
	for name, want := range php.Schemas {
		var wantKeys []string
		for _, k := range want.Properties {
			if !hidden(name, k) {
				wantKeys = append(wantKeys, k)
			}
		}
		// the Write schema leaves out the key and the timestamps, as in PHP
		if got := []string(goDoc.Components.Schemas[name].Properties); strings.Join(got, ",") != strings.Join(wantKeys, ",") {
			t.Errorf("%s properties: PHP %v, Go %v", name, wantKeys, got)
		}
	}
}
