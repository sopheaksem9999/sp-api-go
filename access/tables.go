package access

import "github.com/sopheaksem9999/sp-api-go/schema"

// PermissionTables are the built-in tables served over the CRUD routes when the
// permissions module is on (PHP config/sp-permissions.php): sp_permissions
// (read and update only), sp_roles with its `permissions` relation, and the
// three pivots, which the API reaches through the relations only. tenantColumn
// is the tenant column of sp_roles, or "" when tenancy is off.
func PermissionTables(tenantColumn string) []*schema.TableSchema {
	// Columns follow PHP's declaration order (the schema, the filter parameters
	// and the sortby values list them in that order), timestamps and the tenant
	// column last. NotNull is documentation only (PHP `nullable: false`).
	notNull := schema.ColumnInfo{NotNull: true}
	flag := schema.ColumnInfo{DBType: "boolean", NotNull: true}
	roles := schema.NewTable(TableRoles).PmsName("role").
		Column("name", schema.TypeText).Detail("name", notNull).
		Column("key", schema.TypeText).Column("guard_name", schema.TypeText).Default("guard_name", "api").
		Column("description", schema.TypeText).
		Column("is_system", schema.TypeBoolean).Detail("is_system", flag).
		Column("is_master", schema.TypeBoolean).Detail("is_master", flag).
		Column("is_default", schema.TypeBoolean).Detail("is_default", flag).
		Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
		Required("name").
		Relation(schema.BelongsToMany("permissions", TablePermissions, TableRolePermissions, "role_id", "permission_id")).
		Searchable("name", "key")
	if tenantColumn != "" {
		// PHP declares the tenant column of sp_roles (and only of sp_roles).
		roles.Column(tenantColumn, schema.TypeText).TenantColumn(tenantColumn)
	}
	permissions := schema.NewTable(TablePermissions).PmsName("permission").
		Column("name", schema.TypeText).Detail("name", notNull).
		Column("group", schema.TypeText).
		Column("guard_name", schema.TypeText).Detail("guard_name", notNull).
		Column("description", schema.TypeText).
		Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
		Disable("create", "delete").
		Relation(schema.BelongsToMany("roles", TableRoles, TableRolePermissions, "permission_id", "role_id")).
		Searchable("name", "group")
	return []*schema.TableSchema{permissions, roles}
}
