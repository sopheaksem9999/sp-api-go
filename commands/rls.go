package commands

import (
	"context"
	"flag"
	"slices"
	"strings"

	"go.laravel.com/console"
	"go.laravel.com/db"
	goschema "go.laravel.com/schema"

	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

type tenantPlan struct{ tables, skipped []string }

// tenantTables is PHP TenantRlsInspector::resolve: the registered tables that
// name a tenant column, narrowed to only (when given), split into those whose
// database table has the column and those that do not.
func tenantTables(ctx context.Context, registered []*schema.TableSchema, only []string) tenantPlan {
	var plan tenantPlan
	for _, t := range registered {
		if t.Tenant() == "" || (len(only) > 0 && !slices.Contains(only, t.Name())) {
			continue
		}
		if has, err := goschema.HasColumn(ctx, t.Name(), t.Tenant()); err != nil || !has {
			plan.skipped = append(plan.skipped, t.Name())
			continue
		}
		plan.tables = append(plan.tables, t.Name())
	}
	slices.Sort(plan.tables)
	slices.Sort(plan.skipped)
	return plan
}

// coveredTables are the tables with row-level security switched on and the
// tenant_isolation policy (PHP TenantRlsInspector::coveredTables).
func coveredTables(ctx context.Context, tables []string) ([]string, error) {
	var covered []string
	for _, t := range tables {
		rows, err := db.Select[struct{ N int }](ctx,
			`select count(*) as n from pg_class c where c.oid = to_regclass(?) and c.relkind in ('r', 'p') and c.relrowsecurity
			   and exists (select 1 from pg_policy p where p.polrelid = c.oid and p.polname = ?)`, t, access.PolicyName)
		if err != nil {
			return nil, err
		}
		if len(rows) == 1 && rows[0].N > 0 {
			covered = append(covered, t)
		}
	}
	slices.Sort(covered)
	return covered, nil
}

type enableRLS struct {
	env    *Env
	dryRun bool
	tables repeated
}

func (*enableRLS) Name() string      { return "sp-api:enable-pgsql-rls" }
func (*enableRLS) Aliases() []string { return []string{"sp-laravel-api:enable-pgsql-rls"} }
func (*enableRLS) Description() string {
	return "Enable PostgreSQL Row-Level Security on tenant-scoped tables"
}
func (e *enableRLS) Flags(f *flag.FlagSet) {
	f.BoolVar(&e.dryRun, "dry-run", false, "Print SQL instead of executing")
	tableFlag(f, &e.tables, "Specific tables only (repeatable)")
}

func (e *enableRLS) Run(ctx context.Context, c *console.Console) error {
	if db.From(ctx).Dialect() != db.Postgres {
		return fail(c, 1, "This command only supports PostgreSQL.")
	}
	column := e.env.Settings.TenantColumn
	cast := access.RLSCastFor(e.env.Settings.TenantColumnType)
	plan := tenantTables(ctx, e.env.Tables(), e.tables)
	for _, name := range plan.skipped {
		c.Warnf("Skipping %s: the column does not exist.", name)
	}
	for _, name := range e.tables {
		if !slices.ContainsFunc(e.env.Tables(), func(t *schema.TableSchema) bool { return t.Name() == name && t.Tenant() != "" }) {
			c.Warnf("Skipping %s: not a registered tenant-scoped table.", name)
		}
	}
	if len(plan.tables) == 0 {
		c.Warn("No tenant-scoped tables found matching the criteria.")
		return nil
	}
	c.Linef("Found %d table(s) with a tenant column.", len(plan.tables))

	type step struct {
		table string
		sql   []string
	}
	var steps []step
	for _, name := range plan.tables {
		t, _ := lookup(e.env.Tables(), name)
		col := t.Tenant()
		if col == "" {
			col = column
		}
		stmts, err := access.EnableRLSStatements(name, col, cast)
		if err != nil {
			return fail(c, 1, "Refused: table %s: %v", name, err)
		}
		steps = append(steps, step{name, stmts})
	}
	if e.dryRun {
		for _, s := range steps {
			for _, sql := range s.sql {
				c.Line(sql)
			}
		}
		c.Info("Dry-run complete. No changes were made.")
		return nil
	}
	// PostgreSQL DDL is transactional: every table or none.
	err := db.Transaction(ctx, func(ctx context.Context) error {
		for _, s := range steps {
			for _, sql := range s.sql {
				if _, err := db.From(ctx).Exec(ctx, sql); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return fail(c, 1, "Failed to apply RLS: nothing was changed (rolled back). Run it as the table owner.")
	}
	for _, s := range steps {
		c.Infof("Applied RLS on %s.", s.table)
	}
	c.Info("RLS enabled successfully on all tenant-scoped tables.")
	return nil
}

func lookup(tables []*schema.TableSchema, name string) (*schema.TableSchema, bool) {
	for _, t := range tables {
		if strings.EqualFold(t.Name(), name) {
			return t, true
		}
	}
	return nil, false
}
