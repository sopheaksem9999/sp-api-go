package migrations_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/schema"

	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/migrations"
)

func run(t *testing.T, ctx context.Context, set migrations.Settings, names ...string) {
	t.Helper()
	for _, m := range migrations.For(set) {
		if len(names) > 0 && !slices.Contains(names, m.Name) {
			continue
		}
		if err := m.Run(ctx); err != nil {
			t.Fatalf("%s: %v", m.Name, err)
		}
	}
}

func drop(t *testing.T, ctx context.Context, tables ...string) {
	t.Helper()
	suffix := ""
	if db.From(ctx).Dialect() == db.Postgres {
		suffix = " cascade"
	}
	for _, name := range tables {
		if _, err := db.From(ctx).Exec(ctx, "drop table if exists "+name+suffix); err != nil {
			t.Fatal(err)
		}
	}
}

var allTables = []string{
	"sp_model_permissions", "sp_model_has_roles", "sp_role_permissions", "sp_roles", "sp_permissions",
	"sp_webhook_deliveries", "sp_webhook_subscriptions", "sp_webhook_endpoints",
	"sp_attachment_links", "sp_attachments", "sp_attachment_folders", "sp_document_folders",
	"sp_audit_logs", "audit_logs",
}

func has(t *testing.T, ctx context.Context, table string) bool {
	t.Helper()
	ok, err := schema.HasTable(ctx, table)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func columnType(t *testing.T, ctx context.Context, table, column string) string {
	t.Helper()
	cols, err := schema.Columns(ctx, table)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cols {
		if c.Name == column {
			return strings.ToLower(c.Type)
		}
	}
	t.Fatalf("%s.%s does not exist", table, column)
	return ""
}

func TestNamesAreThePHPNamesInOrder(t *testing.T) {
	want := []string{
		"2024_01_01_000000_create_sp_attachments_tables",
		"2024_01_01_000001_create_sp_webhooks_tables",
		"2025_01_27_000000_create_audit_logs_table",
		"2025_02_27_000000_rename_and_enhance_sp_audit_logs_table",
		"2026_05_13_000000_create_sp_permissions_tables",
		"2026_08_02_000000_rename_sp_document_folders_table",
		"2026_08_05_000000_convert_client_reference_columns_to_string",
	}
	var got []string
	for _, m := range migrations.All {
		got = append(got, m.Name)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("names = %v", got)
	}
}

func TestEveryMigrationIsSafeToRunAgain(t *testing.T) {
	client := testapp.Auto(t, nil)
	ctx := client.Context()
	// The test app already ran them; running them again must change nothing.
	run(t, ctx, migrations.Defaults())
	run(t, ctx, migrations.Defaults())
	for _, table := range []string{"sp_attachments", "sp_attachment_folders", "sp_attachment_links", "sp_webhook_endpoints", "sp_permissions", "sp_roles"} {
		if !has(t, ctx, table) {
			t.Errorf("%s is missing", table)
		}
	}
	if has(t, ctx, "sp_document_folders") {
		t.Error("the folders table must end up as sp_attachment_folders")
	}
	if has(t, ctx, "sp_audit_logs") {
		t.Error("audit is off by default: no sp_audit_logs")
	}
}

func TestAuditAndTenantAndUUIDVariants(t *testing.T) {
	client := testapp.Auto(t, nil)
	ctx := client.Context()
	drop(t, ctx, allTables...)
	run(t, ctx, migrations.Settings{IDType: "uuid", TenantColumn: "org_id", Audit: true, Attachments: true})

	for _, table := range []string{"sp_audit_logs", "sp_attachments", "sp_webhook_endpoints", "sp_permissions", "sp_roles", "sp_role_permissions", "sp_model_has_roles", "sp_model_permissions"} {
		if !has(t, ctx, table) {
			t.Fatalf("%s is missing", table)
		}
		if ok, _ := schema.HasColumn(ctx, table, "org_id"); !ok && table != "sp_permissions" {
			t.Errorf("%s has no tenant column", table)
		}
	}
	pg := db.From(ctx).Dialect() == db.Postgres
	if pg {
		if got := columnType(t, ctx, "sp_audit_logs", "id"); got != "uuid" {
			t.Errorf("audit id = %s", got)
		}
	}
	for _, col := range []string{"ip_address", "user_agent", "request_id"} {
		if ok, _ := schema.HasColumn(ctx, "sp_audit_logs", col); !ok {
			t.Errorf("sp_audit_logs.%s is missing", col)
		}
	}
	if ok, _ := schema.HasUnique(ctx, "sp_roles", "sp_roles_key_tenant_unique"); !ok {
		t.Error("the tenant unique index of sp_roles is missing")
	}

	// Attachments off and audit off: nothing of theirs is created.
	drop(t, ctx, allTables...)
	run(t, ctx, migrations.Settings{IDType: "integer"})
	for _, table := range []string{"sp_audit_logs", "sp_attachments", "sp_attachment_folders"} {
		if has(t, ctx, table) {
			t.Errorf("%s must not exist when its module is off", table)
		}
	}
}

// An install from before the audit rename, the folder rename and the string
// conversion: the last three migrations bring it to the current layout.
func TestALegacyInstallIsUpgraded(t *testing.T) {
	client := testapp.Auto(t, nil)
	ctx := client.Context()
	drop(t, ctx, allTables...)
	pg := db.From(ctx).Dialect() == db.Postgres
	id, ts := "integer primary key autoincrement", "timestamp"
	if pg {
		id = "bigserial primary key"
	}
	for _, ddl := range []string{
		`create table audit_logs (id ` + id + `, entity_id bigint, user_id bigint not null, event varchar(255), created_at ` + ts + `, updated_at ` + ts + `)`,
		`create table sp_document_folders (id ` + id + `, name varchar(255) not null)`,
		`create table sp_roles (id ` + id + `, name varchar(255))`,
		`create table sp_model_has_roles (id ` + id + `, model_type varchar(191) not null, model_id bigint not null, role_id bigint)`,
		`insert into audit_logs (entity_id, user_id, event) values (42, 7, 'created')`,
		`insert into sp_model_has_roles (model_type, model_id, role_id) values ('App\User', 9, 1)`,
	} {
		if _, err := db.From(ctx).Exec(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}

	run(t, ctx, migrations.Settings{IDType: "integer", Attachments: true},
		migrations.EnhanceAuditLogs, migrations.RenameDocumentFolders, migrations.ConvertClientRefs)

	if has(t, ctx, "audit_logs") || !has(t, ctx, "sp_audit_logs") {
		t.Fatal("audit_logs was not renamed to sp_audit_logs")
	}
	if has(t, ctx, "sp_document_folders") || !has(t, ctx, "sp_attachment_folders") {
		t.Fatal("sp_document_folders was not renamed to sp_attachment_folders")
	}
	for _, col := range []string{"ip_address", "user_agent", "request_id"} {
		if ok, _ := schema.HasColumn(ctx, "sp_audit_logs", col); !ok {
			t.Errorf("sp_audit_logs.%s was not added", col)
		}
	}
	for _, c := range [][2]string{{"sp_audit_logs", "entity_id"}, {"sp_audit_logs", "user_id"}, {"sp_model_has_roles", "model_id"}} {
		got := columnType(t, ctx, c[0], c[1])
		if !strings.Contains(got, "char") && !strings.Contains(got, "text") {
			t.Errorf("%s.%s is still %s", c[0], c[1], got)
		}
	}
	// Nullability is kept as it was, and the data survives the conversion.
	cols, _ := schema.Columns(ctx, "sp_audit_logs")
	for _, c := range cols {
		if c.Name == "user_id" && c.Nullable {
			t.Error("user_id was NOT NULL and must stay so")
		}
		if c.Name == "entity_id" && !c.Nullable {
			t.Error("entity_id was nullable and must stay so")
		}
	}
	client.AssertDatabaseHas("sp_audit_logs", db.Values{"entity_id": "42", "user_id": "7"})
	client.AssertDatabaseHas("sp_model_has_roles", db.Values{"model_id": "9"})
}
