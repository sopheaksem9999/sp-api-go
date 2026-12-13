// Package access holds the authorization side of the package. This file is the
// PostgreSQL tenant context and row-level security helpers.
package access

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"go.laravel.com/db"
)

// TenantSetting is the custom PostgreSQL setting the tenant_isolation policies
// read.
const TenantSetting = "app.tenant_id"

// PolicyName is the policy EnableRLSStatements creates (PHP's
// TenantRlsInspector::POLICY_NAME).
const PolicyName = "tenant_isolation"

// TenantStatement is the statement that gives the current transaction its
// tenant: `select set_config('app.tenant_id', ?, true)`. The third argument
// `true` makes the setting local to the transaction, so a pooled connection
// never carries a tenant into the next request.
//
// No tenant (nil or blank) binds the empty string, never NULL: that is what
// PHP binds, and it is what a connection reads back after any earlier use of
// the setting (`current_setting(..., true)` is NULL only until the setting is
// first touched on a connection and ” from then on), so the policies treat
// ” and NULL alike through NULLIF.
func TenantStatement(tenantID *string) (sql string, args []any) {
	value := ""
	if tenantID != nil {
		value = strings.TrimSpace(*tenantID)
	}
	return "select set_config('" + TenantSetting + "', ?, true)", []any{value}
}

// ApplyTenant runs TenantStatement on ctx's connection. Call it as the first
// statement of a db.Transaction (set_config(..., true) outside a transaction
// ends with its own statement). It does nothing off PostgreSQL.
func ApplyTenant(ctx context.Context, tenantID *string) error {
	if db.From(ctx).Dialect() != db.Postgres {
		return nil
	}
	sql, args := TenantStatement(tenantID)
	_, err := db.Exec(ctx, sql, args...)
	return err
}

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)

// RLSCastFor is the type the tenant setting is cast to for a tenant column of
// the given kind, as PHP's EnablePgsqlRlsCommand::resolveCastType: integer and
// bigint columns compare as bigint, uuid as uuid, anything else as text.
func RLSCastFor(columnType string) string {
	switch columnType {
	case "integer", "bigint":
		return "bigint"
	case "uuid":
		return "uuid"
	}
	return "text"
}

// EnableRLSStatements are the statements that switch row-level security on for
// a tenant table and create its tenant_isolation policy, the ones PHP's
// `sp-laravel-api:enable-pgsql-rls` runs. cast is "bigint", "uuid" or "text"
// (see RLSCastFor). Run them as the table's owner.
//
// The policy shows every row while no tenant is set and the tenant's rows
// otherwise; NULLIF makes a ” setting count as "no tenant", so the cast only
// ever sees a real value. FORCE ROW LEVEL SECURITY is not used: the table's
// owner and superusers bypass the policy, so it is defence in depth, and the
// application also puts the tenant in every WHERE.
func EnableRLSStatements(table, tenantColumn, cast string) ([]string, error) {
	if !identifier.MatchString(table) {
		return nil, errors.New("access: the table is not a plain identifier")
	}
	if !identifier.MatchString(tenantColumn) || strings.Contains(tenantColumn, ".") {
		return nil, errors.New("access: the tenant column is not a plain identifier")
	}
	switch cast {
	case "bigint", "uuid", "text":
	default:
		return nil, errors.New("access: the tenant cast must be bigint, uuid or text")
	}
	setting := "NULLIF(current_setting('" + TenantSetting + "', true), '')"
	return []string{
		"ALTER TABLE " + table + " ENABLE ROW LEVEL SECURITY;",
		"DROP POLICY IF EXISTS " + PolicyName + " ON " + table + ";",
		"CREATE POLICY " + PolicyName + " ON " + table +
			" USING (" + setting + " IS NULL OR " + tenantColumn + " = " + setting + "::" + cast + ");",
	}, nil
}
