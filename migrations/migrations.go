// Package migrations ports the migrations of sopheak/sp-laravel-api under their
// PHP names, so a database migrated by the PHP package already has every one of
// them recorded in the `migrations` table and `migrate` does nothing to it, and
// an empty database gets the PHP schema.
//
// Every step is guarded (schema.HasTable, HasColumn, HasIndex) so a migration
// that finds its work already done changes nothing. Migrations are forward-only:
// Laravel for Go has no down step.
package migrations

import (
	"context"
	"slices"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

// Settings are the PHP config values the migrations read (record.id_type,
// record.enable_tenant_id, record.tenant_column, audit.enabled,
// attachments.enabled).
type Settings struct {
	// IDType is `integer` (bigint keys) or `uuid`.
	IDType string
	// TenantColumn is the tenant column of the built-in tables, "" when tenancy
	// is off.
	TenantColumn string
	// Audit creates sp_audit_logs.
	Audit bool
	// Attachments creates the three attachment tables.
	Attachments bool
}

// Defaults are the PHP defaults: integer keys, no tenancy, audit off,
// attachments on.
func Defaults() Settings { return Settings{IDType: "integer", Attachments: true} }

// All is the set for the PHP defaults. The package registers For(its settings).
var All = For(Defaults())

// PHP migration names, verbatim.
const (
	CreateAttachments     = "2024_01_01_000000_create_sp_attachments_tables"
	CreateWebhooks        = "2024_01_01_000001_create_sp_webhooks_tables"
	CreateAuditLogs       = "2025_01_27_000000_create_audit_logs_table"
	EnhanceAuditLogs      = "2025_02_27_000000_rename_and_enhance_sp_audit_logs_table"
	CreatePermissions     = "2026_05_13_000000_create_sp_permissions_tables"
	RenameDocumentFolders = "2026_08_02_000000_rename_sp_document_folders_table"
	ConvertClientRefs     = "2026_08_05_000000_convert_client_reference_columns_to_string"
)

// indexSafeLength is PHP's MigrationIdHelper::INDEX_SAFE_LENGTH.
const indexSafeLength = 191

// For returns the migrations for the given settings.
func For(s Settings) []db.Migration {
	if s.IDType == "" {
		s.IDType = "integer"
	}
	m := &builder{s: s}
	return []db.Migration{
		{Name: CreateAttachments, Run: m.createAttachments},
		{Name: CreateWebhooks, Run: m.createWebhooks},
		{Name: CreateAuditLogs, Run: m.createAuditLogs},
		{Name: EnhanceAuditLogs, Run: m.enhanceAuditLogs},
		{Name: CreatePermissions, Run: m.createPermissions},
		{Name: RenameDocumentFolders, Run: m.renameDocumentFolders},
		{Name: ConvertClientRefs, Run: m.convertClientReferences},
	}
}

type builder struct{ s Settings }

func (b *builder) uuid() bool { return b.s.IDType == "uuid" }

// primary is MigrationIdHelper::primary.
func (b *builder) primary(t *schema.Blueprint) {
	if b.uuid() {
		t.UUID("id").Primary()
		return
	}
	t.BigIncrements("id")
}

// foreign is MigrationIdHelper::foreign.
func (b *builder) foreign(t *schema.Blueprint, name string) *db.Column {
	if b.uuid() {
		return t.UUID(name)
	}
	return t.BigInteger(name).Unsigned()
}

// tenant adds the tenant column (nullable string, indexed unless length bounds
// say otherwise) when tenancy is on.
func (b *builder) tenant(t *schema.Blueprint, length int, index bool) {
	if b.s.TenantColumn == "" {
		return
	}
	c := t.String(b.s.TenantColumn).Nullable()
	if length > 0 {
		c.Length(length)
	}
	if index {
		c.Index()
	}
}

// create runs define as Create unless the table is already there.
func create(ctx context.Context, table string, define func(*schema.Blueprint)) error {
	if has, err := schema.HasTable(ctx, table); err != nil || has {
		return err
	}
	return schema.Create(ctx, table, define)
}

func (b *builder) createAttachments(ctx context.Context) error {
	if !b.s.Attachments {
		return nil
	}
	// The folders table is created under its old name and renamed by
	// 2026_08_02: the PHP history, kept so both names resolve to one table.
	if has, err := schema.HasTable(ctx, "sp_attachment_folders"); err != nil {
		return err
	} else if !has {
		if err := create(ctx, "sp_document_folders", func(t *schema.Blueprint) {
			b.primary(t)
			b.tenant(t, 0, true)
			t.String("name")
			b.foreign(t, "parent_id").Nullable().Index()
			t.String("scope").Default("internal").Index()
			t.String("visibility").Default("private").Index()
			t.String("owner_type").Nullable().Index()
			t.String("owner_id").Nullable().Index()
			t.JSON("metadata").Nullable()
			t.Timestamps()
		}); err != nil {
			return err
		}
	}
	if err := create(ctx, "sp_attachments", func(t *schema.Blueprint) {
		b.primary(t)
		b.tenant(t, 0, true)
		b.foreign(t, "folder_id").Nullable().Index()
		t.String("title").Nullable()
		t.Text("caption").Nullable()
		t.String("disk")
		t.String("path")
		t.String("filename")
		t.String("mime_type")
		t.BigInteger("size").Unsigned()
		t.Enum("visibility", "private", "public", "temp_private", "temp_public").Default("private")
		t.Timestamp("temp_timeout").Nullable().Index()
		t.Timestamps()
	}); err != nil {
		return err
	}
	return create(ctx, "sp_attachment_links", func(t *schema.Blueprint) {
		t.ID()
		b.tenant(t, 0, true)
		b.foreign(t, "attachment_id").Index()
		t.String("record_id").Index()
		t.String("record_type").Index()
		t.String("collection_name").Nullable().Index()
		t.Timestamps()
		t.Index("record_type", "record_id", "collection_name")
	})
}

func (b *builder) createWebhooks(ctx context.Context) error {
	if err := create(ctx, "sp_webhook_endpoints", func(t *schema.Blueprint) {
		b.primary(t)
		b.tenant(t, 0, true)
		t.String("name")
		t.String("url")
		t.String("secret")
		t.Boolean("is_active").Default(true)
		t.Timestamps()
	}); err != nil {
		return err
	}
	if err := create(ctx, "sp_webhook_subscriptions", func(t *schema.Blueprint) {
		b.primary(t)
		b.tenant(t, 0, true)
		b.foreign(t, "endpoint_id").Index()
		t.String("table_name").Index()
		t.String("event").Index()
		t.Timestamps()
	}); err != nil {
		return err
	}
	return create(ctx, "sp_webhook_deliveries", func(t *schema.Blueprint) {
		b.primary(t)
		b.tenant(t, 0, true)
		b.foreign(t, "endpoint_id").Index()
		t.String("event").Index()
		t.JSON("payload")
		t.Integer("response_status").Nullable()
		t.Text("response_body").Nullable()
		t.String("status").Default("pending").Index()
		t.Timestamps()
	})
}

func (b *builder) createAuditLogs(ctx context.Context) error {
	if !b.s.Audit {
		return nil
	}
	return create(ctx, "sp_audit_logs", func(t *schema.Blueprint) {
		b.primary(t)
		if b.s.TenantColumn != "" {
			t.String(b.s.TenantColumn).Nullable()
			t.Index(b.s.TenantColumn)
		}
		t.String("entity_name").Nullable()
		t.String("entity_type").Nullable()
		t.String("entity_id").Length(indexSafeLength).Nullable()
		t.String("user_id").Length(indexSafeLength).Nullable()
		t.String("event").Nullable()
		t.String("title").Nullable()
		t.String("subject").Nullable()
		t.Text("recap").Nullable()
		t.JSON("old_data").Nullable()
		t.JSON("new_data").Nullable()
		t.JSON("metadata").Nullable()
		t.Timestamps()
		t.Index("entity_type", "entity_id")
		t.Index("user_id")
		t.Index("event")
		t.Index("created_at")
	})
}

func (b *builder) enhanceAuditLogs(ctx context.Context) error {
	has, err := schema.HasTable(ctx, "audit_logs")
	if err != nil {
		return err
	}
	if has {
		if renamed, err := schema.HasTable(ctx, "sp_audit_logs"); err != nil {
			return err
		} else if !renamed {
			if err := schema.Rename(ctx, "audit_logs", "sp_audit_logs"); err != nil {
				return err
			}
		}
	}
	if has, err := schema.HasTable(ctx, "sp_audit_logs"); err != nil || !has {
		return err
	}
	var missing []string
	for _, col := range []string{"ip_address", "user_agent", "request_id"} {
		if has, err := schema.HasColumn(ctx, "sp_audit_logs", col); err != nil {
			return err
		} else if !has {
			missing = append(missing, col)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return schema.Alter(ctx, "sp_audit_logs", func(t *schema.Blueprint) {
		for _, col := range missing {
			t.String(col).Nullable()
		}
	})
}

func (b *builder) createPermissions(ctx context.Context) error {
	tc := b.s.TenantColumn
	if err := create(ctx, "sp_permissions", func(t *schema.Blueprint) {
		b.primary(t)
		t.String("name").Length(indexSafeLength)
		t.String("group").Nullable()
		t.String("guard_name")
		t.Text("description").Nullable()
		t.Timestamps()
		t.Unique("name")
		t.Index("group")
		t.Index("guard_name", "name")
	}); err != nil {
		return err
	}
	if err := create(ctx, "sp_roles", func(t *schema.Blueprint) {
		b.primary(t)
		if tc != "" {
			t.String(tc).Length(indexSafeLength).Nullable()
			t.Unique("key", tc).Name("sp_roles_key_tenant_unique")
		} else {
			t.Unique("key").Name("sp_roles_key_unique")
		}
		t.String("name")
		t.String("key").Length(indexSafeLength).Nullable()
		t.String("guard_name")
		t.Text("description").Nullable()
		t.Boolean("is_system").Nullable().Default(false)
		t.Boolean("is_master").Nullable().Default(false)
		t.Boolean("is_default").Nullable().Default(false)
		t.Timestamps()
		t.Index("guard_name", "name")
		t.Index("name")
		t.Index("is_default")
	}); err != nil {
		return err
	}
	if err := create(ctx, "sp_role_permissions", func(t *schema.Blueprint) {
		b.primary(t)
		b.foreign(t, "role_id")
		b.foreign(t, "permission_id")
		b.tenant(t, indexSafeLength, true)
		t.Timestamps()
		cols := []string{"role_id", "permission_id"}
		if tc != "" {
			cols = append(cols, tc)
		}
		t.Unique(cols...).Name("sp_role_permissions_unique")
		t.Foreign("role_id").References("sp_roles", "id").CascadeOnDelete()
		t.Foreign("permission_id").References("sp_permissions", "id").CascadeOnDelete()
	}); err != nil {
		return err
	}
	if err := create(ctx, "sp_model_has_roles", func(t *schema.Blueprint) {
		b.primary(t)
		t.String("model_type").Length(indexSafeLength)
		t.String("model_id").Length(indexSafeLength)
		b.foreign(t, "role_id")
		b.tenant(t, indexSafeLength, true)
		t.Timestamps()
		t.Index("model_type", "model_id")
		t.Index("role_id")
		cols := []string{"model_type", "model_id", "role_id"}
		if tc != "" {
			cols = append(cols, tc)
		}
		t.Unique(cols...).Name("sp_model_has_roles_unique")
		t.Foreign("role_id").References("sp_roles", "id").CascadeOnDelete()
	}); err != nil {
		return err
	}
	return create(ctx, "sp_model_permissions", func(t *schema.Blueprint) {
		b.primary(t)
		t.String("model_type").Length(indexSafeLength)
		t.String("model_id").Length(indexSafeLength)
		b.foreign(t, "permission_id")
		b.tenant(t, indexSafeLength, true)
		t.Timestamps()
		t.Index("model_type", "model_id")
		cols := []string{"model_type", "model_id", "permission_id"}
		if tc != "" {
			cols = append(cols, tc)
		}
		t.Unique(cols...).Name("sp_model_permissions_unique")
		t.Foreign("permission_id").References("sp_permissions", "id").CascadeOnDelete()
	})
}

func (b *builder) renameDocumentFolders(ctx context.Context) error {
	old, err := schema.HasTable(ctx, "sp_document_folders")
	if err != nil || !old {
		return err
	}
	if has, err := schema.HasTable(ctx, "sp_attachment_folders"); err != nil || has {
		return err
	}
	return schema.Rename(ctx, "sp_document_folders", "sp_attachment_folders")
}

// integerTypes are the column types the conversion widens to a string, as in PHP.
var integerTypes = []string{
	"bigint", "int8", "int", "int4", "integer", "mediumint", "smallint", "int2",
	"tinyint", "numeric", "decimal", "bigserial", "serial",
}

func isIntegerType(sqlType string) bool {
	t := strings.ToLower(sqlType)
	if i := strings.IndexAny(t, "( "); i >= 0 {
		t = t[:i]
	}
	return slices.Contains(integerTypes, t)
}

// convertClientReferences turns the four columns that hold client-owned keys
// from an integer type into a string, on installs migrated before the columns
// were fixed. It does nothing for a string column or a missing table.
func (b *builder) convertClientReferences(ctx context.Context) error {
	for _, target := range [][2]string{
		{"sp_model_has_roles", "model_id"}, {"sp_model_permissions", "model_id"},
		{"sp_audit_logs", "entity_id"}, {"sp_audit_logs", "user_id"},
	} {
		table, column := target[0], target[1]
		if has, err := schema.HasTable(ctx, table); err != nil || !has {
			if err != nil {
				return err
			}
			continue
		}
		columns, err := schema.Columns(ctx, table)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(columns, func(c db.ColumnInfo) bool { return c.Name == column })
		if i < 0 || !isIntegerType(columns[i].Type) {
			continue
		}
		nullable := columns[i].Nullable
		pg := db.From(ctx).Dialect() == db.Postgres
		if err := schema.Alter(ctx, table, func(t *schema.Blueprint) {
			c := t.String(column).Length(indexSafeLength).Change()
			if nullable {
				c.Nullable()
			}
			if pg {
				c.Using(column + "::varchar(191)")
			}
		}); err != nil {
			return err
		}
	}
	return nil
}
