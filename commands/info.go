package commands

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"

	"go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/db"
	goschema "go.laravel.com/schema"

	"github.com/sopheaksem9999/sp-api-go/schema"
)

// envNames are the environment variables the package reads (names only, never
// values).
var envNames = []string{
	"SP_API_PREFIX", "SP_API_RPC_PREFIX", "SP_API_ID_TYPE", "SP_ENABLE_TENANT_ID", "SP_API_TENANT_COLUMN",
	"SP_API_TENANT_COLUMN_TYPE", "SP_API_TENANT_HEADER", "SP_PERMISSIONS_ENABLED", "SP_LARAVEL_API_AUDIT_LOG_ENABLED",
	"SP_LARAVEL_API_AUDIT_LOG_RETENTION_DAYS", "SP_LARAVEL_API_WEBHOOKS_ENABLED", "SP_LARAVEL_API_WEBHOOKS_RETENTION_DAYS",
	"SP_ATTACHMENTS_ENABLED", "SP_ATTACHMENTS_TEMP_LIFETIME_MINUTES", "SP_LARAVEL_API_CACHE_API", "SP_BROADCAST_EVENTS",
	"SP_BROADCAST_TABLES", "SP_RECORD_MCP_ENABLED", "SP_API_MCP_ENABLED", "SP_LARAVEL_API_DOCS_ENABLED",
}

// setup (PHP `setup`): the PHP command publishes config files; a Go host has
// nothing to publish, so it says what to do instead.
type setup struct {
	env   *Env
	force bool
}

func (*setup) Name() string      { return "sp-api:setup" }
func (*setup) Aliases() []string { return []string{"sp-laravel-api:setup"} }
func (*setup) Description() string {
	return "Explain how to set the package up (nothing is published)"
}
func (s *setup) Flags(f *flag.FlagSet) {
	f.BoolVar(&s.force, "force", false, "Accepted for PHP parity; there is nothing to overwrite")
}

func (s *setup) Run(_ context.Context, c *console.Console) error {
	lines := []string{
		"sp-api-go needs no publish step.",
		"  - Settings are read from the environment when the application starts.",
		"  - The package migrations are registered with the application: run `migrate`.",
		"    A database the PHP package already migrated is adopted as it is.",
		"  - Register your tables in `spapi.New(func(r *spapi.Registry) { r.RegisterTable(...) })`.",
		"  - `sp-api:generate-tables` writes table definitions from an existing database.",
		"Recommended layout (one file per table, one generated register_all.go):",
		"  tables/",
		"    customers_table.go   func RegisterCustomers(r *spapi.Registry)",
		"    register_all.go      func RegisterAll(r *spapi.Registry), generated, do not edit",
		"  main.go                spapi.New(tables.RegisterAll)",
		"Commands:",
		"  sp-api:make-table customers [--table T] [--tenant] [--soft-deletes] [--dir tables] [--force]",
		"                         writes tables/customers_table.go and refreshes register_all.go",
		"  sp-api:generate-tables --dir tables [--table T] [--force]",
		"                         writes one file per unregistered database table and refreshes register_all.go",
		"First run: sp-api:setup, sp-api:generate-tables --dir tables, migrate, sp-api:validate.",
		"  - The cleanups run daily through the scheduler: run `schedule:work`, or `schedule:run` every minute from cron.",
		"Environment variables the package reads (names only):",
	}
	for _, l := range lines {
		c.Line(l)
	}
	for _, n := range envNames {
		c.Line("  " + n)
	}
	c.Line("Run `sp-api:validate` to check the setup.")
	return nil
}

// level of a validation finding.
type level int

const (
	ok level = iota
	info
	warning
	problem
)

type finding struct {
	level   level
	message string
}

type validate struct {
	env *Env
	fix bool
}

func (*validate) Name() string        { return "sp-api:validate" }
func (*validate) Aliases() []string   { return []string{"sp-laravel-api:validate"} }
func (*validate) Description() string { return "Validate the package setup" }
func (v *validate) Flags(f *flag.FlagSet) {
	f.BoolVar(&v.fix, "fix", false, "Accepted for PHP parity; nothing is changed")
}

func (v *validate) Run(ctx context.Context, c *console.Console) error {
	c.Info("Validating the sp-api-go setup...")
	findings := v.configuration()
	findings = append(findings, v.database(ctx)...)
	findings = append(findings, v.tables()...)

	icons := map[level]string{ok: "[ok]   ", info: "[info] ", warning: "[warn] ", problem: "[error]"}
	var passed, warnings, errors int
	c.NewLine()
	c.Line("Validation results:")
	for _, f := range findings {
		c.Line("  " + icons[f.level] + " " + f.message)
		switch f.level {
		case ok:
			passed++
		case warning:
			warnings++
		case problem:
			errors++
		}
	}
	c.NewLine()
	c.Line("Summary:")
	c.Linef("  Passed: %d", passed)
	c.Linef("  Warnings: %d", warnings)
	c.Linef("  Errors: %d", errors)
	switch {
	case errors > 0:
		return fail(c, 1, "Setup validation failed. Please fix the errors above.")
	case warnings > 0:
		c.Warn("Setup validation completed with warnings.")
	default:
		c.Info("Setup validation passed.")
	}
	return nil
}

func (v *validate) configuration() []finding {
	s := v.env.Settings
	var out []finding
	if s.ConfigError != nil {
		out = append(out, finding{problem, "Invalid configuration: " + s.ConfigError.Error()})
	} else {
		out = append(out, finding{ok, "The settings are valid"})
	}
	if s.Tenancy && strings.TrimSpace(s.TenantColumn) == "" {
		out = append(out, finding{problem, "Tenancy is on but SP_API_TENANT_COLUMN is empty."})
	}
	switch s.TenantColumnType {
	case "string", "integer", "bigint", "uuid":
	default:
		out = append(out, finding{warning, "SP_API_TENANT_COLUMN_TYPE is not string, integer, bigint or uuid: the RLS policy casts to text."})
	}
	if s.Audit && s.AuditRetentionDays == 0 {
		out = append(out, finding{info, "Audit retention is 0: entries are kept forever."})
	}
	if s.Audit && s.AuditArchive {
		out = append(out, finding{warning, "SP_LARAVEL_API_AUDIT_LOG_ARCHIVE_ENABLED is on, but archiving is not ported: sp-api:clean-audit-logs refuses to run."})
	}
	if s.Broadcast {
		tables := map[string]bool{}
		for _, t := range v.env.Tables() {
			tables[t.Name()] = true
		}
		for _, name := range s.BroadcastTables {
			if !tables[name] {
				out = append(out, finding{warning, fmt.Sprintf("SP_BROADCAST_TABLES lists unregistered table `%s`.", name)})
			}
		}
	}
	return out
}

func (v *validate) database(ctx context.Context) []finding {
	s := v.env.Settings
	conn := db.From(ctx)
	if _, err := db.Select[struct{ One int }](ctx, "select 1 as one"); err != nil {
		return []finding{{problem, "Database connection failed (check DATABASE_URL and that the server is reachable)."}}
	}
	out := []finding{{ok, "Database connection successful"}, {info, "Database driver: " + dialectName(conn.Dialect())}}
	has := func(table string) bool {
		found, err := goschema.HasTable(ctx, table)
		return err == nil && found
	}
	if !has("migrations") {
		return append(out, finding{problem, "Migrations table missing - run: migrate"})
	}
	out = append(out, finding{ok, "Migrations table exists"})
	ran, err := db.Select[struct{ Migration string }](ctx, "select migration from migrations")
	if err != nil {
		return append(out, finding{problem, "The migrations table could not be read."})
	}
	done := map[string]bool{}
	for _, r := range ran {
		done[r.Migration] = true
	}
	var pending []string
	for _, name := range v.env.Migrations {
		if !done[name] {
			pending = append(pending, name)
		}
	}
	if len(pending) > 0 {
		out = append(out, finding{warning, "Package migrations pending - run: migrate (" + strings.Join(pending, ", ") + ")"})
	} else {
		out = append(out, finding{ok, "Every package migration has run"})
	}

	missing := func(tables ...string) []string {
		var m []string
		for _, t := range tables {
			if !has(t) {
				m = append(m, t)
			}
		}
		return m
	}
	if s.Audit {
		if len(missing("sp_audit_logs")) == 0 {
			out = append(out, finding{ok, "Audit logs table exists"})
		} else {
			out = append(out, finding{warning, "Audit logs table missing - run: migrate"})
		}
	}
	if s.Webhooks {
		if m := missing("sp_webhook_endpoints", "sp_webhook_subscriptions", "sp_webhook_deliveries"); len(m) == 0 {
			out = append(out, finding{ok, "Webhook tables exist"})
		} else {
			out = append(out, finding{problem, "Missing webhook tables: " + strings.Join(m, ", ") + " - run: migrate"})
		}
	}
	if s.Attachments {
		if m := missing("sp_attachments", "sp_attachment_folders", "sp_attachment_links"); len(m) == 0 {
			out = append(out, finding{ok, "Attachment tables exist"})
		} else {
			out = append(out, finding{problem, "Missing attachment tables: " + strings.Join(m, ", ") + " - run: migrate"})
		}
	}
	if s.Permissions {
		if m := missing("sp_permissions", "sp_roles", "sp_role_permissions", "sp_model_has_roles", "sp_model_permissions"); len(m) == 0 {
			out = append(out, finding{ok, "Built-in permission tables (sp_*) exist"})
		} else {
			out = append(out, finding{warning, "Missing built-in permission tables: " + strings.Join(m, ", ") + " - run: migrate"})
		}
	}
	if conn.Dialect() == db.Postgres && s.Tenancy {
		out = append(out, v.rls(ctx)...)
	}
	return out
}

// rls reports the tenant tables that have no active row-level security, when
// any has (PHP validateTenantRls).
func (v *validate) rls(ctx context.Context) []finding {
	tables := tenantTables(ctx, v.env.Tables(), nil).tables
	if len(tables) == 0 {
		return nil
	}
	covered, err := coveredTables(ctx, tables)
	if err != nil {
		return []finding{{warning, "Could not check row-level security."}}
	}
	if len(covered) == 0 {
		return []finding{{ok, "RLS is not enabled on any tenant table; tenant isolation relies on the application filter."}}
	}
	var out []finding
	for _, t := range tables {
		if !slices.Contains(covered, t) {
			out = append(out, finding{problem, fmt.Sprintf("Tenant table '%s' has no active row-level security (the tenant_isolation policy is missing or RLS is switched off). Run: sp-api:enable-pgsql-rls --table %s", t, t)})
		}
	}
	if len(out) == 0 {
		out = append(out, finding{ok, fmt.Sprintf("Row-level security covers all %d tenant tables", len(tables))})
	}
	return out
}

// tables checks the registered tables against each other.
func (v *validate) tables() []finding {
	registered := v.env.Tables()
	names := map[string]bool{}
	for _, t := range registered {
		names[t.Name()] = true
	}
	var out []finding
	if len(registered) == 0 {
		return []finding{{warning, "No tables are registered."}}
	}
	clean := true
	add := func(l level, format string, a ...any) {
		clean = false
		out = append(out, finding{l, fmt.Sprintf(format, a...)})
	}
	for _, t := range registered {
		if tc := t.Tenant(); tc != "" && !t.HasColumn(tc) {
			add(problem, "Table `%s` names tenant column `%s` but does not declare it.", t.Name(), tc)
		}
		if v.env.Settings.Tenancy && t.Tenant() == "" {
			add(warning, "Table `%s` has no tenant column: its rows are shared by every tenant.", t.Name())
		}
		for _, h := range t.HiddenColumns() {
			if !t.HasColumn(h) {
				add(warning, "Table `%s` hides undeclared column `%s`.", t.Name(), h)
			}
		}
		for _, rel := range t.Relations() {
			if !names[rel.Table] {
				add(problem, "Table `%s` relation `%s` targets unregistered table `%s`.", t.Name(), rel.Name, rel.Table)
			}
		}
	}
	if clean {
		out = append(out, finding{ok, fmt.Sprintf("%d registered tables are consistent", len(registered))})
	}
	return out
}

// listTables (PHP `list-tables`).
type listTables struct {
	env    *Env
	source string
}

func (*listTables) Name() string      { return "sp-api:list-tables" }
func (*listTables) Aliases() []string { return []string{"sp-laravel-api:list-tables"} }
func (*listTables) Description() string {
	return "List the tables registered with the package"
}
func (l *listTables) Flags(f *flag.FlagSet) {
	f.StringVar(&l.source, "source", "all", "Filter by source: all | file | attributes (Go tables are registered in code: `file`; `attributes` is always empty)")
}

func (l *listTables) Run(_ context.Context, c *console.Console) error {
	source := strings.ToLower(strings.TrimSpace(l.source))
	if source == "" {
		source = "all"
	}
	if !slices.Contains([]string{"all", "file", "attributes"}, source) {
		return fail(c, 1, "Invalid --source value %q. Use: all, file, or attributes.", l.source)
	}
	var rows [][]string
	if source != "attributes" {
		tables := slices.Clone(l.env.Tables())
		slices.SortFunc(tables, func(a, b *schema.TableSchema) int { return strings.Compare(a.Name(), b.Name()) })
		for _, t := range tables {
			rows = append(rows, []string{
				t.Name(), t.Name(), orDash(strings.Join(t.PmsNames(), ",")),
				yn(t.RequiresAuthRead()) + "/" + yn(t.RequiresAuthWrite()),
				yesNo(t.HasSoftDeletes()), yesNo(t.Tenant() != ""), "file", "",
			})
		}
	}
	if len(rows) == 0 {
		c.Warn("No tables found for source: " + source)
		return nil
	}
	c.Table([]string{"Key", "Table", "PMS Name", "Auth R/W", "Soft Del", "Tenant", "Source", "Note"}, rows)
	c.NewLine()
	c.Linef("Total: %d table(s)", len(rows))
	return nil
}

func dialectName(d db.Dialect) string {
	switch d {
	case db.Postgres:
		return "postgres"
	case db.SQLite:
		return "sqlite"
	case db.MySQL:
		return "mysql"
	case db.MariaDB:
		return "mariadb"
	}
	return "unknown"
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func yn(b bool) string {
	if b {
		return "Y"
	}
	return "N"
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// cacheStatus (PHP `cache:status`).
type cacheStatus struct {
	env    *Env
	tenant string
}

func (*cacheStatus) Name() string      { return "sp-api:cache:status" }
func (*cacheStatus) Aliases() []string { return []string{"sp-laravel-api:cache:status"} }
func (*cacheStatus) Description() string {
	return "Show the cache namespace versions of the records API"
}
func (*cacheStatus) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "table", Description: "Optional table to inspect"}}
}
func (s *cacheStatus) Flags(f *flag.FlagSet) {
	f.StringVar(&s.tenant, "tenant", "", "Also show this tenant's namespace")
}

func (s *cacheStatus) Run(ctx context.Context, c *console.Console) error {
	if !s.env.Settings.Cache || s.env.CacheVersion == nil {
		c.Warn("Records API cache is disabled (SP_LARAVEL_API_CACHE_API=false). Nothing to inspect.")
		return nil
	}
	var names []string
	if len(c.Args) > 0 {
		names = []string{c.Args[0]}
	} else {
		for _, t := range s.env.Tables() {
			names = append(names, t.Name())
		}
		slices.Sort(names)
	}
	if len(names) == 0 {
		c.Info("No tables registered.")
		return nil
	}
	for i, name := range names {
		g, err := s.env.CacheVersion(ctx, name, "global")
		if err != nil {
			return fail(c, 1, "The cache could not be read.")
		}
		c.Line("Table: " + name)
		c.Linef("  Global namespace:       %s = v%d", s.env.CacheNamespace(name, "global"), g)
		if t := strings.TrimSpace(s.tenant); t != "" && s.env.Settings.Tenancy {
			tv, err := s.env.CacheVersion(ctx, name, t)
			if err != nil {
				return fail(c, 1, "The cache could not be read.")
			}
			c.Linef("  Tenant namespace:       %s = v%d", s.env.CacheNamespace(name, t), tv)
		}
		if i < len(names)-1 {
			c.NewLine()
		}
	}
	return nil
}
