package commands

import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"go.laravel.com/console"
	goschema "go.laravel.com/schema"
)

// ignoredTables are never generated: the package's own, Laravel's and OAuth's
// (PHP $ignoredTables).
var ignoredTables = []string{
	"sp_attachments", "sp_attachment_links", "sp_attachment_folders", "sp_document_folders",
	"sp_webhook_endpoints", "sp_webhook_subscriptions", "sp_webhook_deliveries",
	"sp_roles", "sp_permissions", "sp_role_permissions", "sp_model_has_roles", "sp_model_has_permissions", "sp_model_permissions",
	"sp_audit_logs", "audit_logs", "migrations", "failed_jobs", "jobs", "job_batches", "password_resets",
	"password_reset_tokens", "personal_access_tokens", "sessions", "cache", "cache_locks", "queue_jobs", "queue_failed_jobs",
	"oauth_auth_codes", "oauth_access_tokens", "oauth_clients", "oauth_personal_access_clients", "oauth_refresh_tokens",
}

// hiddenColumns are never exposed by the API.
var hiddenColumns = []string{"password", "remember_token", "two_factor_secret", "two_factor_recovery_codes"}

func ignored(table string) bool {
	return strings.HasPrefix(table, "sqlite_") || strings.Contains(table, "_has_") || slices.Contains(ignoredTables, table)
}

// dbColumn is a column as the database reports it.
type dbColumn struct {
	name, typ    string
	nullable     bool
	hasDefault   bool
	autoIncrment bool
}

type dbTable struct {
	name    string
	columns []dbColumn
	primary []string
	fks     []fk
}

type fk struct{ column, table, referenced string }

// familyOf maps a database type to the schema's column family name.
func familyOf(typ string) string {
	full := strings.ToLower(strings.TrimSpace(typ))
	if full == "tinyint(1)" {
		return "TypeBoolean"
	}
	base := full
	if i := strings.IndexAny(base, "( "); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "uuid":
		return "TypeUUID"
	case "bigint", "bigserial", "int8", "int", "integer", "smallint", "mediumint", "tinyint", "serial", "smallserial",
		"int2", "int4", "decimal", "numeric", "money", "float", "double", "real", "float4", "float8":
		return "TypeNumber"
	case "bool", "boolean":
		return "TypeBoolean"
	case "timestamp", "timestamptz", "datetime", "date":
		return "TypeTemporal"
	case "json", "jsonb":
		return "TypeJSON"
	}
	return "TypeText"
}

func singular(name string) string {
	switch {
	case strings.HasSuffix(name, "ies"):
		return strings.TrimSuffix(name, "ies") + "y"
	case strings.HasSuffix(name, "ss"):
		return name
	}
	return strings.TrimSuffix(name, "s")
}

func introspect(ctx context.Context) ([]dbTable, error) {
	infos, err := goschema.Tables(ctx)
	if err != nil {
		return nil, err
	}
	var out []dbTable
	for _, info := range infos {
		columns, err := goschema.Columns(ctx, info.Name)
		if err != nil {
			return nil, err
		}
		t := dbTable{name: info.Name}
		for _, c := range columns {
			t.columns = append(t.columns, dbColumn{name: c.Name, typ: c.Type, nullable: c.Nullable, hasDefault: c.Default != nil, autoIncrment: c.AutoIncrement})
		}
		indexes, err := goschema.Indexes(ctx, info.Name)
		if err != nil {
			return nil, err
		}
		for _, i := range indexes {
			if i.Primary {
				t.primary = i.Columns
			}
		}
		fks, err := goschema.ForeignKeys(ctx, info.Name)
		if err != nil {
			return nil, err
		}
		for _, f := range fks {
			if len(f.Columns) == 1 && len(f.ForeignColumns) == 1 {
				t.fks = append(t.fks, fk{f.Columns[0], f.ForeignTable, f.ForeignColumns[0]})
			}
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b dbTable) int { return strings.Compare(a.name, b.name) })
	return out, nil
}

type generateTables struct {
	env    *Env
	tables repeated
	output string
	force  bool
}

func (*generateTables) Name() string { return "sp-api:generate-tables" }
func (*generateTables) Aliases() []string {
	return []string{"sp-laravel-api:generate-tables", "sp-api:generate-all-configs", "sp-laravel-api:generate-all-configs", "sp-api:generate-record-tables-from-db", "sp-laravel-api:generate-record-tables-from-db"}
}
func (*generateTables) Description() string {
	return "Generate table definitions (Go source) from the database tables that are not registered"
}
func (g *generateTables) Flags(f *flag.FlagSet) {
	tableFlag(f, &g.tables, "Limit to these tables (repeatable)")
	f.StringVar(&g.output, "output", "", "Write the source to this file instead of printing it")
	f.BoolVar(&g.force, "force", false, "Overwrite --output when it already exists")
}

func (g *generateTables) Run(ctx context.Context, c *console.Console) error {
	if g.output != "" && !g.force {
		if _, err := os.Stat(g.output); err == nil {
			return fail(c, 1, "%s already exists; pass --force to overwrite it.", g.output)
		}
	}
	c.Info("Scanning database tables to generate table definitions.")
	tables, err := introspect(ctx)
	if err != nil {
		return fail(c, 1, "The database schema could not be read.")
	}
	registered := map[string]bool{}
	for _, t := range g.env.Tables() {
		registered[t.Name()] = true
	}
	names := make([]string, len(tables))
	for i, t := range tables {
		names[i] = t.name
	}
	tenant := ""
	if g.env.Settings.Tenancy {
		tenant = g.env.Settings.TenantColumn
	}
	var body strings.Builder
	generated := 0
	for _, t := range tables {
		if ignored(t.name) || registered[t.name] || (len(g.tables) > 0 && !slices.Contains(g.tables, t.name)) {
			continue
		}
		src, reason := render(t, names, tenant)
		if reason != "" {
			c.Warnf("Skipping `%s`: %s.", t.name, reason)
			continue
		}
		body.WriteString(src)
		generated++
	}
	if generated == 0 {
		c.Warn("No new tables to generate.")
		return nil
	}
	source := "// Generated by `sp-api:generate-tables`. Review it, then register each table with\n" +
		"// `r.RegisterTable(t)` in the function you pass to `spapi.New`. Tables require a signed-in\n" +
		"// caller by default: tighten Filterable/Sortable and the permissions before exposing one,\n" +
		"// or call .Public() for an open table.\n" +
		"package tables\n\n" +
		"import \"github.com/sopheak/sp-api-go/schema\"\n\n" +
		"// Generated returns the generated table definitions.\n" +
		"func Generated() []*schema.TableSchema {\n\treturn []*schema.TableSchema{\n" + body.String() + "\t}\n}\n"
	if g.output == "" {
		c.Line(source)
		return nil
	}
	if err := os.WriteFile(g.output, []byte(source), 0o644); err != nil {
		return fail(c, 1, "Could not write %s.", g.output)
	}
	c.Infof("Wrote %d table(s) to %s.", generated, g.output)
	return nil
}

// render is the Go source of one table, or the reason it is skipped.
func render(t dbTable, all []string, tenant string) (string, string) {
	var pk string
	switch len(t.primary) {
	case 1:
		pk = t.primary[0]
	case 0:
		return "", "no primary key"
	default:
		return "", "composite primary key"
	}
	has := func(name string) bool {
		return slices.ContainsFunc(t.columns, func(c dbColumn) bool { return c.name == name })
	}
	var pkCol dbColumn
	for _, c := range t.columns {
		if c.name == pk {
			pkCol = c
		}
	}
	typ := strings.ReplaceAll(strings.ToLower(pkCol.typ), " ", "")
	uuidKey := familyOf(pkCol.typ) == "TypeUUID" || strings.HasPrefix(typ, "char(36)") || strings.HasPrefix(typ, "varchar(36)")

	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	w("\t\tschema.NewTable(%q).\n", t.name)
	w("\t\t\tPrimaryKey(%q).\n", pk)
	if uuidKey {
		w("\t\t\tIDType(schema.IDUUID).\n")
	}
	w("\t\t\tPmsName(%q).\n", singular(t.name))
	if tenant != "" && has(tenant) {
		w("\t\t\tTenantColumn(%q).\n", tenant)
	}
	if has("deleted_at") {
		w("\t\t\tSoftDeletes(true).\n")
	}
	if has("created_by") && has("updated_by") {
		w("\t\t\tUserstamps(true).\n")
	}
	var searchable, hidden, readOnly, required []string
	for _, c := range t.columns {
		family := familyOf(c.typ)
		if c.name == pk && uuidKey {
			family = "TypeUUID"
		}
		w("\t\t\tColumn(%q, schema.%s).\n", c.name, family)
		stamp := c.name == "created_at" || c.name == "updated_at" || c.name == "deleted_at"
		if stamp || c.name == pk {
			readOnly = append(readOnly, c.name)
		}
		switch {
		case slices.Contains(hiddenColumns, c.name):
			hidden = append(hidden, c.name)
		case family == "TypeText" && c.name != pk && !strings.HasSuffix(c.name, "_id"):
			searchable = append(searchable, c.name)
		}
		if !c.nullable && !c.hasDefault && !c.autoIncrment && !stamp && c.name != pk && !(tenant != "" && c.name == tenant) {
			required = append(required, c.name)
		}
	}
	list := func(method string, names []string) {
		if len(names) == 0 {
			return
		}
		q := make([]string, len(names))
		for i, n := range names {
			q[i] = fmt.Sprintf("%q", n)
		}
		w("\t\t\t%s(%s).\n", method, strings.Join(q, ", "))
	}
	list("Required", required)
	list("ReadOnly", readOnly)
	list("Searchable", searchable)
	list("Hidden", hidden)

	used := map[string]bool{}
	for _, f := range t.fks {
		name := strings.TrimSuffix(f.column, "_id")
		if name == "" {
			name = f.column
		}
		if !used[f.column] && !has(name) {
			used[f.column] = true
			w("\t\t\tRelation(schema.BelongsTo(%q, %q, %q)).\n", name, f.table, f.column)
		}
	}
	for _, c := range t.columns {
		base, found := strings.CutSuffix(c.name, "_id")
		if !found || base == "" || used[c.name] || c.name == tenant || has(base) {
			continue
		}
		for _, target := range []string{base, base + "s"} {
			if slices.Contains(all, target) && target != t.name {
				used[c.name] = true
				w("\t\t\tRelation(schema.BelongsTo(%q, %q, %q)).\n", base, target, c.name)
				break
			}
		}
	}
	// Every call above ends in ".": close the chain with a no-op setter.
	w("\t\t\tAuthRead(true),\n")
	return b.String(), ""
}
