package testapp

import (
	"context"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Tables is the table set the write tests run on. The tables are public (no
// authentication): the write, query and bulk tests are about records, not access.
func Tables() []*schema.TableSchema {
	stamps := func(t *schema.TableSchema) *schema.TableSchema {
		return t.Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
			Column("deleted_at", schema.TypeTemporal).
			Column("created_by", schema.TypeNumber).Column("updated_by", schema.TypeNumber).Column("deleted_by", schema.TypeNumber)
	}
	return []*schema.TableSchema{
		stamps(schema.NewTable("accounts")).Public().
			Column("name", schema.TypeText).Column("email", schema.TypeText).
			Column("balance", schema.TypeNumber).Column("active", schema.TypeBoolean).
			Column("meta", schema.TypeJSON).Column("secret", schema.TypeText).Hidden("secret").
			Column("version", schema.TypeNumber).
			Required("name").VersionColumn("version").SoftDeletes(true).Userstamps(true),
		stamps(schema.NewTable("orders")).Public().
			Column("number", schema.TypeText).Column("status", schema.TypeText).
			Column("customer_id", schema.TypeNumber).
			Required("number").
			Relation(schema.HasMany("lines", "order_lines", "order_id")).
			Relation(schema.BelongsToMany("tags", "tags", "order_tags", "order_id", "tag_id")),
		schema.NewTable("order_lines").Public().
			Column("order_id", schema.TypeNumber).Column("sku", schema.TypeText).Column("qty", schema.TypeNumber).
			Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
			Required("sku"),
		schema.NewTable("tags").Public().Column("label", schema.TypeText).Required("label"),
		schema.NewTable("notes").Public().
			Column("tenant_id", schema.TypeNumber).Column("body", schema.TypeText).
			Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
			Column("deleted_at", schema.TypeTemporal).
			TenantColumn("tenant_id").SoftDeletes(true).Required("body"),
		schema.NewTable("labels").Public().IDType(schema.IDUUID).
			Column("name", schema.TypeText).Column("code", schema.TypeText).
			Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
			Required("name"),
		schema.NewTable("overrides").Public().
			Column("title", schema.TypeText).
			Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
			OverrideTimestamps(true),
	}
}

// CreateTables creates the fixture tables on the client's database.
func CreateTables(t testing.TB, client *laraveltest.Client) {
	t.Helper()
	ctx := client.Context()
	pg := db.From(ctx).Dialect() == db.Postgres
	id := "integer primary key autoincrement"
	ts, num, boolean, uuid := "timestamp", "double precision", "boolean", "varchar(36)"
	if pg {
		id, num, uuid = "bigserial primary key", "numeric(14,2)", "uuid"
	}
	ddl := []string{
		`create table accounts (id ` + id + `, name text not null, email text, balance ` + num + `, active ` + boolean + `, meta text,
			secret text, version bigint not null default 1, created_at ` + ts + `, updated_at ` + ts + `, deleted_at ` + ts + `,
			created_by bigint, updated_by bigint, deleted_by bigint)`,
		`create unique index accounts_email_unique on accounts (email)`,
		`create table orders (id ` + id + `, number text not null, status text, customer_id bigint,
			created_at ` + ts + `, updated_at ` + ts + `, deleted_at ` + ts + `,
			created_by bigint, updated_by bigint, deleted_by bigint)`,
		`create unique index orders_number_unique on orders (number)`,
		`create table order_lines (id ` + id + `, order_id bigint not null references orders (id), sku text not null, qty bigint,
			created_at ` + ts + `, updated_at ` + ts + `)`,
		`create table tags (id ` + id + `, label text not null)`,
		`create table order_tags (order_id bigint not null, tag_id bigint not null)`,
		`create table notes (id ` + id + `, tenant_id bigint, body text not null, created_at ` + ts + `, updated_at ` + ts + `, deleted_at ` + ts + `)`,
		`create table labels (id ` + uuid + ` primary key, name text not null, code text, created_at ` + ts + `, updated_at ` + ts + `)`,
		`create unique index labels_code_unique on labels (code)`,
		`create table overrides (id ` + id + `, title text, created_at ` + ts + `, updated_at ` + ts + `)`,
	}
	for _, statement := range ddl {
		if _, err := db.From(ctx).Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
}

// dropMigrated removes tables the package migrations already created on the
// client's database, so a fixture can create its own variant of them.
func dropMigrated(t testing.TB, ctx context.Context, tables ...string) {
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

// CreatePermissionTables creates the built-in permission tables (PHP layout,
// without the tenant column).
func CreatePermissionTables(t testing.TB, client *laraveltest.Client) {
	t.Helper()
	ctx := client.Context()
	dropMigrated(t, ctx, "sp_model_permissions", "sp_model_has_roles", "sp_role_permissions", "sp_roles", "sp_permissions")
	id, ts := "integer primary key autoincrement", "timestamp"
	if db.From(ctx).Dialect() == db.Postgres {
		id = "bigserial primary key"
	}
	for _, statement := range []string{
		`create table sp_permissions (id ` + id + `, name varchar(191) not null unique, "group" varchar(255), guard_name varchar(255) not null, description text, created_at ` + ts + `, updated_at ` + ts + `)`,
		`create table sp_roles (id ` + id + `, name varchar(255) not null, "key" varchar(191) unique, guard_name varchar(255) not null, description text, is_system boolean default false, is_master boolean default false, is_default boolean default false, created_at ` + ts + `, updated_at ` + ts + `)`,
		`create table sp_role_permissions (id ` + id + `, role_id bigint not null, permission_id bigint not null, created_at ` + ts + `, updated_at ` + ts + `)`,
		`create table sp_model_has_roles (id ` + id + `, model_type varchar(191) not null, model_id varchar(191) not null, role_id bigint not null, tenant_id varchar(191), created_at ` + ts + `, updated_at ` + ts + `)`,
		`create table sp_model_permissions (id ` + id + `, model_type varchar(191) not null, model_id varchar(191) not null, permission_id bigint not null, tenant_id varchar(191), created_at ` + ts + `, updated_at ` + ts + `)`,
	} {
		if _, err := db.From(ctx).Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
}

func idAndTypes(ctx context.Context, uuidKeys bool) (id, ts, js, str string) {
	pg := db.From(ctx).Dialect() == db.Postgres
	switch {
	case uuidKeys && pg:
		id = "uuid primary key"
	case uuidKeys:
		id = "varchar(36) primary key"
	case pg:
		id = "bigserial primary key"
	default:
		id = "integer primary key autoincrement"
	}
	ts, js, str = "timestamp", "text", "varchar(255)"
	if pg {
		js = "json"
	}
	return id, ts, js, str
}

// CreateAuditTable creates sp_audit_logs (PHP migration layout, with the tenant
// column).
func CreateAuditTable(t testing.TB, client *laraveltest.Client, uuidKeys bool) {
	t.Helper()
	ctx := client.Context()
	dropMigrated(t, ctx, "sp_audit_logs")
	id, ts, js, str := idAndTypes(ctx, uuidKeys)
	ddl := `create table sp_audit_logs (id ` + id + `, tenant_id ` + str + `, entity_name ` + str + `, entity_type ` + str + `,
		entity_id ` + str + `, user_id ` + str + `, event ` + str + `, title ` + str + `, subject ` + str + `, recap text,
		old_data ` + js + `, new_data ` + js + `, metadata ` + js + `, ip_address ` + str + `, user_agent ` + str + `, request_id ` + str + `,
		created_at ` + ts + `, updated_at ` + ts + `)`
	if _, err := db.From(ctx).Exec(ctx, ddl); err != nil {
		t.Fatal(err)
	}
}

// CreateWebhookTables creates the three sp_webhook_* tables (PHP migration layout).
func CreateWebhookTables(t testing.TB, client *laraveltest.Client, uuidKeys bool) {
	t.Helper()
	ctx := client.Context()
	dropMigrated(t, ctx, "sp_webhook_deliveries", "sp_webhook_subscriptions", "sp_webhook_endpoints")
	id, ts, js, str := idAndTypes(ctx, uuidKeys)
	boolean := "boolean"
	for _, ddl := range []string{
		`create table sp_webhook_endpoints (id ` + id + `, tenant_id ` + str + `, name ` + str + ` not null, url ` + str + ` not null,
			secret ` + str + ` not null, is_active ` + boolean + ` not null default true, created_at ` + ts + `, updated_at ` + ts + `)`,
		`create table sp_webhook_subscriptions (id ` + id + `, tenant_id ` + str + `, endpoint_id ` + str + ` not null,
			table_name ` + str + ` not null, event ` + str + ` not null, created_at ` + ts + `, updated_at ` + ts + `)`,
		`create table sp_webhook_deliveries (id ` + id + `, tenant_id ` + str + `, endpoint_id ` + str + ` not null, event ` + str + ` not null,
			payload ` + js + ` not null, response_status integer, response_body text, status ` + str + ` not null,
			created_at ` + ts + `, updated_at ` + ts + `)`,
	} {
		if _, err := db.From(ctx).Exec(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
}

// CreateAttachmentTables creates sp_attachments, sp_attachment_folders and
// sp_attachment_links (PHP migration layout: UUID keys on the first two, an
// integer key on the links).
func CreateAttachmentTables(t testing.TB, client *laraveltest.Client, tenant bool) {
	t.Helper()
	ctx := client.Context()
	dropMigrated(t, ctx, "sp_attachment_links", "sp_attachments", "sp_attachment_folders")
	uuid, ts, js, str := idAndTypes(ctx, true)
	link, _, _, _ := idAndTypes(ctx, false)
	tc := ""
	if tenant {
		tc = "tenant_id " + str + ", "
	}
	for _, ddl := range []string{
		`create table sp_attachments (id ` + uuid + `, ` + tc + `folder_id ` + str + `, title ` + str + `, caption text, disk ` + str + ` not null,
			path ` + str + ` not null, filename ` + str + ` not null, mime_type ` + str + ` not null, size bigint not null,
			visibility ` + str + ` not null default 'private', temp_timeout ` + ts + `, created_at ` + ts + `, updated_at ` + ts + `, deleted_at ` + ts + `)`,
		`create table sp_attachment_folders (id ` + uuid + `, ` + tc + `name ` + str + ` not null, parent_id ` + str + `, scope ` + str + ` not null default 'internal',
			visibility ` + str + ` not null default 'private', owner_type ` + str + `, owner_id ` + str + `, metadata ` + js + `, created_at ` + ts + `, updated_at ` + ts + `, deleted_at ` + ts + `)`,
		`create table sp_attachment_links (id ` + link + `, ` + tc + `attachment_id ` + str + ` not null, record_id ` + str + ` not null,
			record_type ` + str + ` not null, collection_name ` + str + `, created_at ` + ts + `, updated_at ` + ts + `)`,
	} {
		if _, err := db.From(ctx).Exec(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
}
