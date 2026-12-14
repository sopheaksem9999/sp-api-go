package commands_test

import (
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schedule"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/commands"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

func newApp(t *testing.T, env map[string]string, configure ...func(*spapi.Registry)) *laraveltest.Client {
	t.Helper()
	vars := map[string]string{}
	maps.Copy(vars, env)
	client := testapp.AutoConfigured(t, testapp.Tables(), func(r *spapi.Registry) {
		r.Authorizer(access.AllowAll)
		for _, fn := range configure {
			fn(r)
		}
	}, laraveltest.Env(vars))
	testapp.CreateTables(t, client)
	return client
}

func exec(t *testing.T, c *laraveltest.Client, sql string, args ...any) {
	t.Helper()
	ctx := c.Context()
	if _, err := db.From(ctx).Exec(ctx, sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func count(t *testing.T, c *laraveltest.Client, table string) int {
	t.Helper()
	n, err := db.Table(table).Count(c.Context())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestEveryCommandIsRegistered(t *testing.T) {
	c := newApp(t, nil)
	for _, name := range []string{
		"sp-api:setup", "sp-api:validate", "sp-api:list-tables", "sp-api:generate-tables", "sp-api:cache:status",
		"sp-api:enable-pgsql-rls", "sp-api:export-openapi", "sp-api:export-bruno", "sp-api:export-postman",
		"sp-api:clean-audit-logs", "sp-api:clean-temp-attachments", "sp-api:clean-webhook-deliveries", "sp-api:mcp",
	} {
		// An unknown command fails; a known one prints its usage.
		if r := c.Command(name + " --help"); r.Code != 0 {
			t.Errorf("%s is not registered: %s", name, r.Stderr)
		}
	}
	c.Command("sp-api:nope").AssertFailed()
}

// phpAliases are the PHP command names every command also answers to.
var phpAliases = map[string][]string{
	"sp-api:setup":                  {"sp-laravel-api:setup"},
	"sp-api:validate":               {"sp-laravel-api:validate"},
	"sp-api:list-tables":            {"sp-laravel-api:list-tables"},
	"sp-api:generate-tables":        {"sp-laravel-api:generate-tables", "sp-laravel-api:generate-all-configs", "sp-api:generate-all-configs", "sp-laravel-api:generate-record-tables-from-db", "sp-api:generate-record-tables-from-db"},
	"sp-api:export-openapi":         {"sp-laravel-api:export-openapi"},
	"sp-api:export-bruno":           {"sp-laravel-api:export-bruno"},
	"sp-api:export-postman":         {"sp-laravel-api:export-postman"},
	"sp-api:clean-audit-logs":       {"sp-laravel-api:clean-audit-logs"},
	"sp-api:clean-temp-attachments": {"sp-laravel-api:clean-temp-attachments"},
	"sp-api:enable-pgsql-rls":       {"sp-laravel-api:enable-pgsql-rls"},
	"sp-api:cache:status":           {"sp-laravel-api:cache:status"},
	"sp-api:mcp":                    {"sp-laravel-api:mcp"},
}

func TestEveryCommandAnswersToItsPHPNames(t *testing.T) {
	c := newApp(t, nil)
	for name, aliases := range phpAliases {
		for _, alias := range aliases {
			if r := c.Command(alias + " --help"); r.Code != 0 {
				t.Errorf("%s (alias of %s) is not registered: %s", alias, name, r.Stderr)
			}
		}
	}
}

func TestAnAliasRunsLikeItsCommand(t *testing.T) {
	c := newApp(t, nil)
	out := filepath.Join(t.TempDir(), "spec.json")
	for _, tc := range []struct{ name, args string }{
		{"sp-api:setup", ""},
		{"sp-api:validate", ""},
		{"sp-api:list-tables", ""},
		{"sp-api:generate-tables", ""},
		{"sp-api:generate-tables", "--table nothing"},
		{"sp-api:cache:status", ""},
		{"sp-api:enable-pgsql-rls", "--dry-run"},
		{"sp-api:export-openapi", "--output " + out},
		{"sp-api:export-bruno", "--dry-run --output " + filepath.Join(t.TempDir(), "b")},
		{"sp-api:export-postman", "--dry-run --output " + filepath.Join(t.TempDir(), "p.json")},
		{"sp-api:clean-audit-logs", "--dry-run"},
		{"sp-api:clean-temp-attachments", ""},
	} {
		want := c.Command(strings.TrimSpace(tc.name + " " + tc.args))
		for _, alias := range phpAliases[tc.name] {
			got := c.Command(strings.TrimSpace(alias + " " + tc.args))
			if got.Code != want.Code || got.Stdout != want.Stdout || got.Stderr != want.Stderr {
				t.Errorf("%s differs from %s %s:\ncode %d vs %d\n%q\n%q\n%q\n%q", alias, tc.name, tc.args, got.Code, want.Code, got.Stdout, want.Stdout, got.Stderr, want.Stderr)
			}
		}
	}
}

func TestSetupExplainsAndNeverPrintsValues(t *testing.T) {
	c := newApp(t, map[string]string{"APP_KEY": "base64:SECRETSECRETSECRET"})
	r := c.Command("sp-api:setup").AssertSuccessful()
	if !strings.Contains(r.Stdout, "SP_API_PREFIX") || !strings.Contains(r.Stdout, "migrate") {
		t.Errorf("setup output: %s", r.Stdout)
	}
	if strings.Contains(r.Stdout+r.Stderr, "SECRETSECRET") {
		t.Error("setup printed a secret")
	}
}

func TestValidatePassesOnAMigratedApp(t *testing.T) {
	c := newApp(t, nil)
	r := c.Command("sp-api:validate").AssertSuccessful()
	if !strings.Contains(r.Stdout, "Errors: 0") {
		t.Errorf("%s", r.Stdout)
	}
}

// Two applications in one test hang on PostgreSQL DDL, so each case is a test.
func TestValidateExitsOneOnAnError(t *testing.T) {
	// Webhooks on, tables gone: an error, as in PHP.
	c := newApp(t, map[string]string{"SP_LARAVEL_API_WEBHOOKS_ENABLED": "true"})
	testapp.CreateWebhookTables(t, c, false)
	exec(t, c, "drop table sp_webhook_deliveries")
	r := c.Command("sp-api:validate").AssertExitCode(1)
	if !strings.Contains(r.Stdout+r.Stderr, "sp_webhook_deliveries") {
		t.Errorf("the missing table is not named:\n%s\n%s", r.Stdout, r.Stderr)
	}
}

func TestValidateExitsZeroOnWarningsOnly(t *testing.T) {
	// Audit on, table gone: a warning, as in PHP; the exit code stays 0.
	c := newApp(t, map[string]string{"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "true"})
	testapp.CreateAuditTable(t, c, false)
	exec(t, c, "drop table sp_audit_logs")
	r := c.Command("sp-api:validate").AssertSuccessful()
	if !strings.Contains(r.Stdout, "Audit logs table missing") || !strings.Contains(r.Stdout, "Warnings: 1") {
		t.Errorf("want the audit warning:\n%s", r.Stdout)
	}
}

func TestValidateFlagsAnInconsistentTable(t *testing.T) {
	c := newApp(t, nil, func(r *spapi.Registry) {
		r.RegisterTable(schema.NewTable("broken").Column("name", schema.TypeText).TenantColumn("org_id"))
		r.RegisterTable(schema.NewTable("linked").Column("name", schema.TypeText).Relation(schema.BelongsTo("owner", "nowhere", "owner_id")))
	})
	r := c.Command("sp-api:validate").AssertExitCode(1)
	out := r.Stdout + r.Stderr
	if !strings.Contains(out, "broken") || !strings.Contains(out, "org_id") || !strings.Contains(out, "nowhere") {
		t.Errorf("%s", out)
	}
}

func TestValidateReportsPendingPackageMigrations(t *testing.T) {
	c := newApp(t, nil)
	exec(t, c, "delete from migrations where migration like '%sp_webhooks%'")
	r := c.Command("sp-api:validate").AssertSuccessful()
	if !strings.Contains(r.Stdout, "2024_01_01_000001_create_sp_webhooks_tables") {
		t.Errorf("want the pending migration named:\n%s", r.Stdout)
	}
}

func TestListTables(t *testing.T) {
	c := newApp(t, nil)
	r := c.Command("sp-api:list-tables").AssertSuccessful()
	for _, want := range []string{"accounts", "orders", "sp_attachments", "Total:"} {
		if !strings.Contains(r.Stdout, want) {
			t.Errorf("missing %q in:\n%s", want, r.Stdout)
		}
	}
	c.Command("sp-api:list-tables --source bogus").AssertExitCode(1)
	if r := c.Command("sp-api:list-tables --source attributes").AssertSuccessful(); !strings.Contains(r.Stderr+r.Stdout, "No tables found") {
		t.Errorf("attributes: %s", r.Stdout)
	}
}

func TestGenerateTablesWritesGoSourceForUnregisteredTables(t *testing.T) {
	c := newApp(t, nil)
	id := "integer primary key autoincrement"
	if db.From(c.Context()).Dialect() == db.Postgres {
		id = "bigserial primary key"
	}
	exec(t, c, `create table gadgets (id `+id+`, name varchar(255) not null, price numeric(10,2), owner_id bigint, deleted_at timestamp, created_at timestamp, updated_at timestamp, password varchar(255))`)
	exec(t, c, `create table nokey (name varchar(255))`)

	r := c.Command("sp-api:generate-tables").AssertSuccessful()
	src := r.Stdout
	for _, want := range []string{`schema.NewTable("gadgets")`, `Column("name", schema.TypeText)`, `Column("price", schema.TypeNumber)`, `SoftDeletes(true)`, `Hidden("password")`} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %s in:\n%s", want, src)
		}
	}
	for _, not := range []string{`NewTable("accounts")`, `NewTable("sp_`, `NewTable("migrations")`, `NewTable("nokey")`} {
		if strings.Contains(src, not) {
			t.Errorf("must not generate %s", not)
		}
	}
	if !strings.Contains(r.Stderr, "nokey") {
		t.Errorf("a table without a primary key must be reported as skipped: %s", r.Stderr)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "tables.go", src, parser.AllErrors); err != nil {
		t.Errorf("the generated source does not parse: %v\n%s", err, src)
	}

	out := filepath.Join(t.TempDir(), "tables.go")
	c.Command("sp-api:generate-tables --output " + out).AssertSuccessful()
	if _, err := os.Stat(out); err != nil {
		t.Fatal(err)
	}
	c.Command("sp-api:generate-tables --output " + out).AssertExitCode(1)
	c.Command("sp-api:generate-tables --force --output " + out).AssertSuccessful()
	if r := c.Command("sp-api:generate-tables --table nothing").AssertSuccessful(); strings.Contains(r.Stdout, "gadgets") {
		t.Error("--table did not narrow the result")
	}
}

func TestCacheStatusWhenOff(t *testing.T) {
	off := newApp(t, nil)
	if r := off.Command("sp-api:cache:status").AssertSuccessful(); !strings.Contains(r.Stderr+r.Stdout, "disabled") {
		t.Errorf("off: %s", r.Stderr)
	}
}

func TestCacheStatus(t *testing.T) {
	c := newApp(t, map[string]string{"SP_LARAVEL_API_CACHE_API": "true"})
	before := c.Command("sp-api:cache:status accounts").AssertSuccessful().Stdout
	if !strings.Contains(before, "Table: accounts") || !strings.Contains(before, "ns:table:accounts") || strings.Contains(before, "orders") {
		t.Errorf("%s", before)
	}
	if all := c.Command("sp-api:cache:status").AssertSuccessful().Stdout; !strings.Contains(all, "Table: orders") {
		t.Errorf("all: %s", all)
	}
	c.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme"}).AssertOK()
	if after := c.Command("sp-api:cache:status accounts").AssertSuccessful().Stdout; after == before {
		t.Errorf("a write must bump the namespace version:\n%s", after)
	}
}

func TestEnablePgsqlRLSRefusesOtherDatabases(t *testing.T) {
	c := newApp(t, nil)
	if db.From(c.Context()).Dialect() == db.Postgres {
		t.Skip("covered by the PostgreSQL test")
	}
	r := c.Command("sp-api:enable-pgsql-rls --dry-run").AssertExitCode(1)
	if !strings.Contains(r.Stderr, "only supports PostgreSQL") {
		t.Errorf("%s", r.Stderr)
	}
}

func TestEnablePgsqlRLSOnPostgreSQL(t *testing.T) {
	c := newApp(t, map[string]string{"SP_API_TENANT_COLUMN_TYPE": "bigint"})
	if db.From(c.Context()).Dialect() != db.Postgres {
		t.Skip("needs SP_API_TEST_PG_URL")
	}
	if r := c.Command("sp-api:enable-pgsql-rls --dry-run --table notes").AssertSuccessful(); !strings.Contains(r.Stdout, "CREATE POLICY tenant_isolation ON notes") ||
		!strings.Contains(r.Stdout, "ALTER TABLE notes ENABLE ROW LEVEL SECURITY;") || !strings.Contains(r.Stdout, "::bigint") {
		t.Errorf("dry run: %s", r.Stdout)
	}
	covered := func() bool {
		n, err := db.Table("pg_policy").WhereRaw("polname = 'tenant_isolation' and polrelid = 'notes'::regclass").Count(c.Context())
		if err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
	if covered() {
		t.Fatal("the dry run changed the database")
	}
	// A table that is not tenant scoped is skipped with a warning.
	if r := c.Command("sp-api:enable-pgsql-rls --table notes --table accounts").AssertSuccessful(); !strings.Contains(r.Stderr, "accounts") {
		t.Errorf("want a skip warning for accounts: %s", r.Stderr)
	}
	if !covered() {
		t.Error("the policy was not created")
	}
	// Re-running is safe: the policy is dropped and created again.
	c.Command("sp-api:enable-pgsql-rls --table notes").AssertSuccessful()
}

func TestExportOpenAPI(t *testing.T) {
	c := newApp(t, nil)
	dir := t.TempDir()
	out := filepath.Join(dir, "spec.json")
	r := c.Command("sp-api:export-openapi --output " + out + " --pretty").AssertSuccessful()
	if !strings.Contains(r.Stdout+r.Stderr, "exported successfully") {
		t.Errorf("%s", r.Stdout)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || doc["openapi"] != "3.0.3" {
		t.Fatalf("not an OpenAPI document: %v %v", err, doc["openapi"])
	}
	if !strings.Contains(string(raw), "\n  ") {
		t.Error("--pretty did not indent")
	}
	if paths, _ := doc["paths"].(map[string]any); paths["/api/v1/accounts"] == nil {
		t.Errorf("no /api/v1/accounts path (%d paths)", len(paths))
	}

	// The extension follows the format.
	c.Command("sp-api:export-openapi --format yaml --output " + out).AssertSuccessful()
	yaml, err := os.ReadFile(filepath.Join(dir, "spec.yaml"))
	if err != nil || !strings.HasPrefix(string(yaml), "openapi:") {
		t.Fatalf("yaml: %v %q", err, string(yaml)[:min(40, len(yaml))])
	}
	c.Command("sp-api:export-openapi --format xml --output " + out).AssertExitCode(1)
}

func TestExportBrunoAndPostman(t *testing.T) {
	c := newApp(t, nil)
	dir := filepath.Join(t.TempDir(), "bruno")

	r := c.Command("sp-api:export-bruno --dry-run --output " + dir).AssertSuccessful()
	if !strings.Contains(r.Stdout, "OpenAPI spec loaded") || !strings.Contains(r.Stdout, "+ Added") {
		t.Errorf("summary: %s", r.Stdout)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("--dry-run wrote files")
	}
	c.Command("sp-api:export-bruno --output " + dir).AssertSuccessful()
	for _, f := range []string{"bruno.json", "collection.bru", "environments/Local.bru"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	var bru int
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, _ error) error {
		if strings.HasSuffix(p, ".bru") {
			bru++
		}
		return nil
	})
	if bru < 5 {
		t.Errorf("only %d .bru files", bru)
	}
	// A second run keeps what exists.
	if r := c.Command("sp-api:export-bruno --output " + dir).AssertSuccessful(); !strings.Contains(r.Stdout, "- Skipped") {
		t.Errorf("rerun: %s", r.Stdout)
	}
	c.Command("sp-api:export-bruno --output " + dir + " --force --regen accounts").AssertExitCode(2)
	if r := c.Command("sp-api:export-bruno --output " + dir + " --regen nosuchtable").AssertExitCode(2); !strings.Contains(r.Stderr+r.Stdout, "Invalid --regen") {
		t.Errorf("regen: %s %s", r.Stdout, r.Stderr)
	}
	c.Command("sp-api:export-bruno --output " + dir + " --regen accounts").AssertSuccessful()

	file := filepath.Join(t.TempDir(), "sub", "postman.json")
	c.Command("sp-api:export-postman --output " + file).AssertSuccessful()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var coll map[string]any
	if err := json.Unmarshal(raw, &coll); err != nil || coll["item"] == nil {
		t.Fatalf("not a collection: %v", err)
	}
	// Merging into an existing file keeps it valid.
	c.Command("sp-api:export-postman --output " + file).AssertSuccessful()
	os.WriteFile(file, []byte("{not json"), 0o644)
	c.Command("sp-api:export-postman --output " + file).AssertExitCode(1)
}

func ago(d time.Duration) string { return time.Now().UTC().Add(-d).Format("2006-01-02 15:04:05") }

func TestCleanAuditLogs(t *testing.T) {
	c := newApp(t, map[string]string{"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "true"})
	testapp.CreateAuditTable(t, c, false)
	for i := 0; i < 25; i++ {
		at := ago(10 * 24 * time.Hour)
		if i >= 12 {
			at = ago(time.Hour)
		}
		exec(t, c, "insert into sp_audit_logs (event, entity_type, created_at, updated_at) values (?, ?, ?, ?)", "created", "accounts", at, at)
	}
	// Retention defaults to 365 days: nothing is old enough.
	r := c.Command("sp-api:clean-audit-logs --force").AssertSuccessful()
	if !strings.Contains(r.Stdout+r.Stderr, "No audit logs found older than 365 days") || count(t, c, "sp_audit_logs") != 25 {
		t.Errorf("%s", r.Stdout+r.Stderr)
	}

	r = c.Command("sp-api:clean-audit-logs --days 5 --dry-run").AssertSuccessful()
	if !strings.Contains(r.Stdout+r.Stderr, "Would delete 12 audit log records") || count(t, c, "sp_audit_logs") != 25 {
		t.Errorf("dry run: %s", r.Stdout+r.Stderr)
	}
	// Without --force the command asks; "no" cancels.
	c.Command("sp-api:clean-audit-logs --days 5", laraveltest.Answer("Are you sure you want to delete 12 audit log records?", "no")).AssertSuccessful()
	if count(t, c, "sp_audit_logs") != 25 {
		t.Fatal("a refused confirmation still deleted rows")
	}
	// Batches smaller than the set, ids that cross a digit boundary (9 -> 10).
	r = c.Command("sp-api:clean-audit-logs --days 5 --force --batch-size 5").AssertSuccessful()
	if !strings.Contains(r.Stdout+r.Stderr, "Successfully deleted 12 audit log records") || count(t, c, "sp_audit_logs") != 13 {
		t.Errorf("%s (left %d)", r.Stdout+r.Stderr, count(t, c, "sp_audit_logs"))
	}
	c.Command("sp-api:clean-audit-logs --days 0 --force").AssertExitCode(1)
	c.Command("sp-api:clean-audit-logs --days=-3 --force").AssertExitCode(1)
	c.Command("sp-api:clean-audit-logs --days 5 --force --batch-size 0").AssertExitCode(1)
}

// Archiving is not ported: never delete what the operator asked to keep.
func TestCleanAuditLogsRefusesWhileArchivingIsOn(t *testing.T) {
	arch := newApp(t, map[string]string{"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "true", "SP_LARAVEL_API_AUDIT_LOG_ARCHIVE_ENABLED": "true"})
	if r := arch.Command("sp-api:clean-audit-logs --force --days 1").AssertExitCode(1); !strings.Contains(r.Stderr, "ARCHIVE") {
		t.Errorf("archive: %s", r.Stderr)
	}
}

func TestCleanAuditLogsNeedsTheModule(t *testing.T) {
	c := newApp(t, nil)
	c.Command("sp-api:clean-audit-logs --force").AssertExitCode(1)
}

func TestCleanWebhookDeliveries(t *testing.T) {
	c := newApp(t, map[string]string{"SP_LARAVEL_API_WEBHOOKS_ENABLED": "true", "SP_LARAVEL_API_WEBHOOKS_RETENTION_DAYS": "7"})
	testapp.CreateWebhookTables(t, c, false)
	for i := 0; i < 6; i++ {
		at := ago(30 * 24 * time.Hour)
		if i >= 4 {
			at = ago(time.Hour)
		}
		exec(t, c, "insert into sp_webhook_deliveries (endpoint_id, event, payload, status, created_at, updated_at) values (?, ?, ?, ?, ?, ?)", "1", "created", "{}", "success", at, at)
	}
	if r := c.Command("sp-api:clean-webhook-deliveries --dry-run").AssertSuccessful(); !strings.Contains(r.Stdout+r.Stderr, "Would delete 4 webhook deliveries") || count(t, c, "sp_webhook_deliveries") != 6 {
		t.Errorf("dry run: %s", r.Stdout+r.Stderr)
	}
	r := c.Command("sp-api:clean-webhook-deliveries --force --batch-size 3").AssertSuccessful()
	if !strings.Contains(r.Stdout+r.Stderr, "Successfully deleted 4 webhook deliveries") || count(t, c, "sp_webhook_deliveries") != 2 {
		t.Errorf("%s", r.Stdout+r.Stderr)
	}
	c.Command("sp-api:clean-webhook-deliveries --days 0 --force").AssertExitCode(1)
}

func TestCleanTempAttachments(t *testing.T) {
	c := newApp(t, nil)
	// The default id type is integer: the keys come from the sequence.
	insert := func(path, visibility string, timeout *string, created string) {
		exec(t, c, `insert into sp_attachments (disk, path, filename, mime_type, size, visibility, temp_timeout, created_at, updated_at)
			values ('local', ?, 'a.txt', 'text/plain', 3, ?, ?, ?, ?)`, "tmp/"+path, visibility, timeout, created, created)
	}
	past, future := ago(time.Hour), time.Now().UTC().Add(time.Hour).Format("2006-01-02 15:04:05")
	insert("expired", "temp_private", &past, ago(2*time.Hour))
	insert("ahead", "temp_public", &future, ago(48*time.Hour)) // not due: its timeout is ahead
	insert("fallback", "temp_private", nil, ago(48*time.Hour)) // no timeout: the 1440 minute fallback
	insert("permanent", "private", nil, ago(48*time.Hour))     // not temporary

	if r := c.Command("sp-api:clean-temp-attachments --dry-run").AssertSuccessful(); !strings.Contains(r.Stdout+r.Stderr, "Found 2 temporary attachments") || count(t, c, "sp_attachments") != 4 {
		t.Errorf("dry run: %s", r.Stdout+r.Stderr)
	}
	c.Command("sp-api:clean-temp-attachments", laraveltest.Answer("Are you sure you want to delete old temporary attachments?", "no")).AssertSuccessful()
	if count(t, c, "sp_attachments") != 4 {
		t.Fatal("a refused confirmation still deleted rows")
	}
	r := c.Command("sp-api:clean-temp-attachments --force").AssertSuccessful()
	if !strings.Contains(r.Stdout+r.Stderr, "Successfully deleted 2 temporary attachments") || count(t, c, "sp_attachments") != 2 {
		t.Errorf("%s", r.Stdout+r.Stderr)
	}
	c.Command("sp-api:clean-temp-attachments --force --minutes 0").AssertExitCode(1)
	c.Command("sp-api:clean-temp-attachments --force --minutes=-5").AssertExitCode(1)
	// A short window makes the future-timeout row irrelevant (it has a timeout) and keeps it.
	c.Command("sp-api:clean-temp-attachments --force --minutes 1").AssertSuccessful()
	if count(t, c, "sp_attachments") != 2 {
		t.Errorf("rows left = %d", count(t, c, "sp_attachments"))
	}
}

func TestCleanTempAttachmentsNeedsTheModule(t *testing.T) {
	c := newApp(t, map[string]string{"SP_ATTACHMENTS_ENABLED": "false"})
	c.Command("sp-api:clean-temp-attachments --force").AssertExitCode(1)
}

func TestTheCleanupCommandsAreScheduledDailyWithoutOverlapping(t *testing.T) {
	// The package registers commands.Schedule with the application's schedule; here
	// it runs on a schedule of its own so the tasks can be inspected.
	env := &commands.Env{
		Settings: commands.Settings{Audit: true, AuditRetentionDays: 30, Webhooks: true, WebhooksRetentionDays: 7, Attachments: true},
		CleanTemp: func(context.Context, attachments.CleanOptions) (attachments.CleanReport, error) {
			return attachments.CleanReport{}, nil
		},
	}
	names := []string{"sp-api:clean-audit-logs", "sp-api:clean-temp-attachments", "sp-api:clean-webhook-deliveries"}
	s := schedule.New(schedule.Config{Cache: cache.New(cache.NewMemoryStore(), ""), Commands: names})
	commands.Schedule(env, s)
	if err := s.Check(); err != nil {
		t.Fatal(err)
	}
	tasks, err := s.List(context.Background(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, task := range tasks {
		got = append(got, task.Command)
		if task.Expression != "0 0 * * *" || !task.WithoutOverlapping || !slices.Contains(task.Args, "--force") {
			t.Errorf("%s: want daily, without overlapping, non-interactive: %+v", task.Command, task)
		}
	}
	if !slices.Equal(got, names) {
		t.Errorf("scheduled %v", got)
	}

	// The same set from a running application is listed by schedule:list.
	c := newApp(t, nil)
	r := c.Command("schedule:list").AssertSuccessful()
	for _, name := range names {
		if !strings.Contains(r.Stdout+r.Stderr, name) {
			t.Errorf("schedule:list does not show %s:\n%s", name, r.Stdout)
		}
	}
}

func TestACleanupWhoseModuleIsOffIsNotScheduledToFail(t *testing.T) {
	// Audit off, webhooks off, retention 0, archive on: none is worth running.
	for _, s := range []commands.Settings{
		{}, {Audit: true, AuditRetentionDays: 0}, {Audit: true, AuditRetentionDays: 5, AuditArchive: true},
		{Webhooks: true, WebhooksRetentionDays: 0},
	} {
		env := &commands.Env{Settings: s}
		for _, sc := range env.Scheduled() {
			if sc.Active {
				t.Errorf("%+v: %s must be skipped", s, sc.Command)
			}
		}
	}
	on := &commands.Env{Settings: commands.Settings{Audit: true, AuditRetentionDays: 5, Webhooks: true, WebhooksRetentionDays: 5}}
	var active []string
	for _, sc := range on.Scheduled() {
		if sc.Active {
			active = append(active, sc.Command)
		}
	}
	if !slices.Equal(active, []string{"sp-api:clean-audit-logs", "sp-api:clean-webhook-deliveries"}) {
		t.Errorf("active = %v", active)
	}
}

// The schedule is not only built: when the clock reaches the daily slot,
// `schedule:run` of a running application executes the three cleanups, which
// delete what is past retention and keep the rest.
func TestScheduleRunExecutesTheDueCleanups(t *testing.T) {
	c := newApp(t, map[string]string{
		"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "true", "SP_LARAVEL_API_AUDIT_LOG_RETENTION_DAYS": "30",
		"SP_LARAVEL_API_WEBHOOKS_ENABLED": "true", "SP_LARAVEL_API_WEBHOOKS_RETENTION_DAYS": "7",
	})
	testapp.CreateAuditTable(t, c, false)
	testapp.CreateWebhookTables(t, c, false)
	midnight := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return midnight.Add(-d).Format("2006-01-02 15:04:05") }
	for _, age := range []time.Duration{90 * 24 * time.Hour, 60 * 24 * time.Hour, time.Hour} {
		exec(t, c, "insert into sp_audit_logs (event, entity_type, created_at, updated_at) values (?, ?, ?, ?)", "created", "accounts", at(age), at(age))
		exec(t, c, "insert into sp_webhook_deliveries (endpoint_id, event, payload, status, created_at, updated_at) values (?, ?, ?, ?, ?, ?)", "1", "created", "{}", "success", at(age), at(age))
	}
	expired, kept := at(3*24*time.Hour), midnight.Add(time.Hour).Format("2006-01-02 15:04:05")
	for _, row := range []struct{ path, timeout string }{{"gone", expired}, {"stays", kept}} {
		exec(t, c, `insert into sp_attachments (disk, path, filename, mime_type, size, visibility, temp_timeout, created_at, updated_at)
			values ('local', ?, 'a.txt', 'text/plain', 3, 'temp_private', ?, ?, ?)`, "tmp/"+row.path, row.timeout, at(5*24*time.Hour), at(5*24*time.Hour))
	}

	// outside the daily slot nothing is due
	c.TravelTo(midnight.Add(-time.Minute))
	r := c.Command("schedule:run").AssertSuccessful()
	if !strings.Contains(r.Stdout+r.Stderr, "No scheduled tasks are due") || count(t, c, "sp_audit_logs") != 3 {
		t.Fatalf("before midnight: %s", r.Stdout+r.Stderr)
	}

	c.TravelTo(midnight)
	r = c.Command("schedule:run").AssertSuccessful()
	out := r.Stdout + r.Stderr
	for _, name := range []string{"sp-api:clean-audit-logs", "sp-api:clean-temp-attachments", "sp-api:clean-webhook-deliveries"} {
		if !strings.Contains(out, name) {
			t.Errorf("schedule:run did not run %s:\n%s", name, out)
		}
	}
	// the one inside retention stays; the temp cleanup itself audits its deletion
	left, err := db.Table("sp_audit_logs").Where("event", "=", "created").Count(c.Context())
	if err != nil || left != 1 {
		t.Errorf("created audit rows left = %d (%v), want the one inside retention", left, err)
	}
	if n := count(t, c, "sp_webhook_deliveries"); n != 1 {
		t.Errorf("deliveries left = %d, want the one inside retention", n)
	}
	if n := count(t, c, "sp_attachments"); n != 1 {
		t.Errorf("temp attachments left = %d, want the one whose timeout is ahead", n)
	}
}
