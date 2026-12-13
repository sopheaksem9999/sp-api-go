package testapp

import (
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"github.com/sopheak/sp-api-go/schema"
)

// Tables is the table set the write tests run on.
func Tables() []*schema.TableSchema {
	stamps := func(t *schema.TableSchema) *schema.TableSchema {
		return t.Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
			Column("deleted_at", schema.TypeTemporal).
			Column("created_by", schema.TypeNumber).Column("updated_by", schema.TypeNumber).Column("deleted_by", schema.TypeNumber)
	}
	return []*schema.TableSchema{
		stamps(schema.NewTable("accounts")).
			Column("name", schema.TypeText).Column("email", schema.TypeText).
			Column("balance", schema.TypeNumber).Column("active", schema.TypeBoolean).
			Column("meta", schema.TypeJSON).Column("secret", schema.TypeText).Hidden("secret").
			Column("version", schema.TypeNumber).
			Required("name").VersionColumn("version").SoftDeletes(true).Userstamps(true),
		stamps(schema.NewTable("orders")).
			Column("number", schema.TypeText).Column("status", schema.TypeText).
			Column("customer_id", schema.TypeNumber).
			Required("number").
			Relation(schema.HasMany("lines", "order_lines", "order_id")).
			Relation(schema.BelongsToMany("tags", "tags", "order_tags", "order_id", "tag_id")),
		schema.NewTable("order_lines").
			Column("order_id", schema.TypeNumber).Column("sku", schema.TypeText).Column("qty", schema.TypeNumber).
			Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
			Required("sku"),
		schema.NewTable("tags").Column("label", schema.TypeText).Required("label"),
		schema.NewTable("notes").
			Column("tenant_id", schema.TypeNumber).Column("body", schema.TypeText).
			Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
			Column("deleted_at", schema.TypeTemporal).
			TenantColumn("tenant_id").SoftDeletes(true).Required("body"),
		schema.NewTable("labels").IDType(schema.IDUUID).
			Column("name", schema.TypeText).Column("code", schema.TypeText).
			Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
			Required("name"),
		schema.NewTable("overrides").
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
