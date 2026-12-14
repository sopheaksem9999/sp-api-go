package webhooks

import "github.com/sopheaksem9999/sp-api-go/schema"

// Table names (PHP migration layout).
const (
	EndpointsTable     = "sp_webhook_endpoints"
	SubscriptionsTable = "sp_webhook_subscriptions"
	DeliveriesTable    = "sp_webhook_deliveries"
)

// IsWebhookTable reports whether name is one of the module's own tables; their
// writes never produce webhooks.
func IsWebhookTable(name string) bool {
	return name == EndpointsTable || name == SubscriptionsTable || name == DeliveriesTable
}

// Tables are the three tables served over the CRUD routes when the module is
// on: the endpoint's `secret` is hidden from every response, and deliveries are
// read only (the job owns them).
func Tables(idType, tenantColumn string) []*schema.TableSchema {
	stamps := func(t *schema.TableSchema) *schema.TableSchema {
		if idType == "uuid" {
			t.IDType(schema.IDUUID)
		}
		t.Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal)
		if tenantColumn != "" {
			// PHP's config does not declare the column, so the document leaves it out.
			t.Column(tenantColumn, schema.TypeText).Detail(tenantColumn, schema.ColumnInfo{Undocumented: true}).TenantColumn(tenantColumn)
		}
		return t
	}
	return []*schema.TableSchema{
		stamps(schema.NewTable(EndpointsTable).PmsName("webhook").
			Column("name", schema.TypeText).Column("url", schema.TypeText).Column("secret", schema.TypeText).
			Column("is_active", schema.TypeBoolean).
			Detail("is_active", schema.ColumnInfo{DBType: "boolean", NotNull: true}).
			Hidden("secret").Required("name", "url", "secret").Default("is_active", true).
			Searchable("name", "url")),
		stamps(schema.NewTable(SubscriptionsTable).PmsName("webhook").
			Column("endpoint_id", schema.TypeOther).Column("table_name", schema.TypeText).Column("event", schema.TypeText).
			Required("endpoint_id", "table_name", "event")),
		stamps(schema.NewTable(DeliveriesTable).PmsName("webhook").
			Column("endpoint_id", schema.TypeOther).Column("event", schema.TypeText).Column("payload", schema.TypeJSON).
			Column("response_status", schema.TypeNumber).Column("response_body", schema.TypeText).Column("status", schema.TypeText).
			// documentation only (PHP `nullable: false`, `integer`)
			Detail("event", schema.ColumnInfo{NotNull: true}).Detail("payload", schema.ColumnInfo{DBType: "json", NotNull: true}).
			Detail("status", schema.ColumnInfo{NotNull: true}).Detail("endpoint_id", schema.ColumnInfo{NotNull: true}).
			Detail("response_status", schema.ColumnInfo{DBType: "integer"}).
			Disable("create", "update", "delete", "restore")),
	}
}
