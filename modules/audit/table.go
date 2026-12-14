package audit

import "github.com/sopheaksem9999/sp-api-go/schema"

// AuditTable is the sp_audit_logs table served over the CRUD routes when the
// audit module is on (PHP config/sp-audit.php): read only for everyone,
// `audit_log` permissions, tenant scoped when tenancy is on.
func AuditTable(idType, tenantColumn string) *schema.TableSchema {
	t := schema.NewTable(Table).PmsName("audit_log").
		Column("entity_name", schema.TypeText).Column("entity_type", schema.TypeText).Column("entity_id", schema.TypeText).
		Column("user_id", schema.TypeText).Column("event", schema.TypeText).Column("title", schema.TypeText).
		Column("subject", schema.TypeText).Column("recap", schema.TypeText).
		Column("old_data", schema.TypeJSON).Column("new_data", schema.TypeJSON).Column("metadata", schema.TypeJSON).
		Column("ip_address", schema.TypeText).Column("user_agent", schema.TypeText).Column("request_id", schema.TypeText).
		Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
		Disable("create", "update", "delete", "restore").
		Searchable("title", "subject", "recap", "entity_type")
	if idType == "uuid" {
		t.IDType(schema.IDUUID)
	}
	if tenantColumn != "" {
		// PHP's config does not declare the column, so the document leaves it out.
		t.Column(tenantColumn, schema.TypeText).Detail(tenantColumn, schema.ColumnInfo{Undocumented: true}).TenantColumn(tenantColumn)
	}
	return t
}
