package webhooks

import "github.com/sopheak/sp-api-go/schema"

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
			t.Column(tenantColumn, schema.TypeText).TenantColumn(tenantColumn)
		}
		return t
	}
	return []*schema.TableSchema{
		stamps(schema.NewTable(EndpointsTable).PmsName("webhook").
			Column("name", schema.TypeText).Column("url", schema.TypeText).Column("secret", schema.TypeText).
			Column("is_active", schema.TypeBoolean).
			Hidden("secret").Required("name", "url", "secret").Default("is_active", true).
			Searchable("name", "url")),
		stamps(schema.NewTable(SubscriptionsTable).PmsName("webhook").
			Column("endpoint_id", schema.TypeOther).Column("table_name", schema.TypeText).Column("event", schema.TypeText).
			Required("endpoint_id", "table_name", "event")),
		stamps(schema.NewTable(DeliveriesTable).PmsName("webhook").
			Column("endpoint_id", schema.TypeOther).Column("event", schema.TypeText).Column("payload", schema.TypeJSON).
			Column("response_status", schema.TypeNumber).Column("response_body", schema.TypeText).Column("status", schema.TypeText).
			Disable("create", "update", "delete", "restore")),
	}
}
