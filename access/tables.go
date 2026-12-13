package access

import "github.com/sopheak/sp-api-go/schema"

// PermissionTables are the built-in tables served over the CRUD routes when the
// permissions module is on (PHP config/sp-permissions.php): sp_permissions
// (read and update only), sp_roles with its `permissions` relation, and the
// three pivots, which the API reaches through the relations only. tenantColumn
// is the tenant column of sp_roles, or "" when tenancy is off.
func PermissionTables(tenantColumn string) []*schema.TableSchema {
	stamps := func(t *schema.TableSchema) *schema.TableSchema {
		return t.Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal)
	}
	roles := stamps(schema.NewTable(TableRoles)).PmsName("role").
		Column("name", schema.TypeText).Column("key", schema.TypeText).Column("guard_name", schema.TypeText).Default("guard_name", "api").
		Column("description", schema.TypeText).Column("is_system", schema.TypeBoolean).
		Column("is_master", schema.TypeBoolean).Column("is_default", schema.TypeBoolean).
		Required("name").
		Relation(schema.BelongsToMany("permissions", TablePermissions, TableRolePermissions, "role_id", "permission_id")).
		Searchable("name", "key")
	if tenantColumn != "" {
		roles.Column(tenantColumn, schema.TypeText).TenantColumn(tenantColumn)
	}
	permissions := stamps(schema.NewTable(TablePermissions)).PmsName("permission").
		Column("name", schema.TypeText).Column("group", schema.TypeText).Column("guard_name", schema.TypeText).
		Column("description", schema.TypeText).
		Disable("create", "delete").
		Relation(schema.BelongsToMany("roles", TableRoles, TableRolePermissions, "permission_id", "role_id")).
		Searchable("name", "group")
	return []*schema.TableSchema{permissions, roles}
}
