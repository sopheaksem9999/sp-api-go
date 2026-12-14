package migrations_test

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/laraveltest"

	spapi "github.com/sopheaksem9999/sp-api-go"
)

// These tests need SP_API_TEST_PG_URL (a role that may create databases) and skip
// without it. The expectations under testdata/ come from the PHP package itself:
// `php_default.txt` and `php_audit.txt` are structure.sql run against a
// PostgreSQL database that the package's own PHP migrations (orchestra
// testbench, `migrate`) built, without and with SP_LARAVEL_API_AUDIT_LOG_ENABLED;
// `php_audit_dump.sql` is that second database dumped with pg_dump (schema and
// the `migrations` rows).

//go:embed testdata/structure.sql
var structureSQL string

//go:embed testdata/php_default.txt
var phpDefault string

//go:embed testdata/php_audit.txt
var phpAudit string

//go:embed testdata/php_tenant_uuid.txt
var phpTenantUUID string

//go:embed testdata/php_audit_dump.sql
var phpAuditDump string

func adminURL(t *testing.T) string {
	t.Helper()
	raw := os.Getenv("SP_API_TEST_PG_URL")
	if raw == "" {
		t.Skip("SP_API_TEST_PG_URL is not set")
	}
	return raw
}

// freshDatabase creates an empty database beside the admin one and drops it
// when the test ends.
func freshDatabase(t *testing.T, name string) string {
	t.Helper()
	raw := adminURL(t)
	ctx := context.Background()
	admin, err := db.Open(db.Config{URL: raw, MaxConnections: 1}, postgres.Driver)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	_, _ = admin.Exec(ctx, "drop database if exists "+name+" with (force)")
	if _, err := admin.Exec(ctx, "create database "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		a, err := db.Open(db.Config{URL: raw, MaxConnections: 1}, postgres.Driver)
		if err == nil {
			_, _ = a.Exec(ctx, "drop database if exists "+name+" with (force)")
			a.Close()
		}
	})
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal("SP_API_TEST_PG_URL is not a URL")
	}
	u.Path = "/" + name
	return u.String()
}

// application is an application over databaseURL with the package installed
// and the given environment, and no test transaction around it.
func application(t *testing.T, databaseURL string, env map[string]string) *laravel.App {
	t.Helper()
	cfg := laraveltest.Config()
	cfg.Database.URL = databaseURL
	cfg.Database.MaxConnections = 2
	app, err := laravel.New(laravel.Options{
		Config: cfg, Env: config.NewEnv(env), Drivers: []db.Driver{postgres.Driver},
		Packages: []laravel.Package{spapi.New()},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close() })
	return app
}

func call(t *testing.T, app *laravel.App, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if err := app.Call(context.Background(), console.New(nil, &out, &errOut), args...); err != nil {
		t.Fatalf("%v: %v\n%s%s", args, err, out.String(), errOut.String())
	}
	return out.String() + errOut.String()
}

// structure is the normalised description of the sp_* tables.
func structure(t *testing.T, app *laravel.App) string {
	t.Helper()
	rows, err := db.Select[struct{ Line string }](app.Context(context.Background()), structureSQL)
	if err != nil {
		t.Fatal(err)
	}
	lines := make([]string, 0, len(rows))
	for _, r := range rows {
		lines = append(lines, r.Line)
	}
	return strings.Join(lines, "\n") + "\n"
}

func diff(t *testing.T, want, got string) {
	t.Helper()
	if want == got {
		return
	}
	w, g := strings.Split(strings.TrimSpace(want), "\n"), strings.Split(strings.TrimSpace(got), "\n")
	var out []string
	for _, l := range w {
		if !slices.Contains(g, l) {
			out = append(out, "- PHP only: "+l)
		}
	}
	for _, l := range g {
		if !slices.Contains(w, l) {
			out = append(out, "+ Go only:  "+l)
		}
	}
	t.Fatalf("the schema differs from the PHP one (%d lines):\n%s", len(out), strings.Join(out, "\n"))
}

func ranMigrations(t *testing.T, app *laravel.App) []string {
	t.Helper()
	rows, err := db.Select[struct {
		Migration string
		Batch     int
	}](app.Context(context.Background()), "select migration, batch from migrations order by id")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		out = append(out, fmt.Sprintf("%s@%d", r.Migration, r.Batch))
	}
	return out
}

func TestEmptyDatabaseGetsThePHPSchema(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"defaults":   {nil, phpDefault},
		"with_audit": {map[string]string{"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "true"}, phpAudit},
		// Tenancy on a custom column, uuid keys and audit: set through PHP config
		// (record.enable_tenant_id, tenant_column, id_type) when the golden was built.
		"tenant_uuid": {map[string]string{
			"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "true", "SP_ENABLE_TENANT_ID": "true",
			"SP_API_TENANT_COLUMN": "org_id", "SP_API_ID_TYPE": "uuid",
		}, phpTenantUUID},
	} {
		t.Run(name, func(t *testing.T) {
			app := application(t, freshDatabase(t, "spapi_mig_"+name), tc.env)
			out := call(t, app, "migrate", "--force")
			if !strings.Contains(out, "7 migrations ran") {
				t.Errorf("want seven migrations to run, got:\n%s", out)
			}
			diff(t, tc.want, structure(t, app))
			if got := ranMigrations(t, app); len(got) != 7 || !strings.HasPrefix(got[0], "2024_01_01_000000_create_sp_attachments_tables@1") {
				t.Errorf("migrations table = %v", got)
			}
			// A second run finds nothing to do.
			if out := call(t, app, "migrate", "--force"); !strings.Contains(out, "No pending migrations") {
				t.Errorf("second run:\n%s", out)
			}
		})
	}
}

// loadDump replays a pg_dump file statement by statement.
func loadDump(t *testing.T, app *laravel.App, dump string) {
	t.Helper()
	ctx := app.Context(context.Background())
	var stmt strings.Builder
	for _, line := range strings.Split(dump, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "" && stmt.Len() == 0, strings.HasPrefix(trimmed, "--") && stmt.Len() == 0:
			continue
		case stmt.Len() == 0 && (strings.HasPrefix(trimmed, "SET ") || strings.Contains(trimmed, "set_config('search_path'")):
			continue
		}
		stmt.WriteString(line + "\n")
		if strings.HasSuffix(trimmed, ";") {
			if _, err := db.From(ctx).Exec(ctx, stmt.String()); err != nil {
				t.Fatalf("%v\n%s", err, stmt.String())
			}
			stmt.Reset()
		}
	}
}

// The acceptance test of the cutover: a database the PHP package migrated is
// adopted as it is. `migrate` runs nothing, records nothing and changes no table.
func TestAPHPMigratedDatabaseIsLeftAlone(t *testing.T) {
	app := application(t, freshDatabase(t, "spapi_mig_php"), map[string]string{"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "true"})
	loadDump(t, app, phpAuditDump)
	// pg_dump spells the CHECK of sp_attachments.visibility differently from the
	// way PostgreSQL stored it, so the restored schema is compared with itself
	// after `migrate`, not with the golden file.
	restored := structure(t, app)
	before := ranMigrations(t, app)
	if len(before) != 10 {
		t.Fatalf("the restored migrations table has %d rows: %v", len(before), before)
	}

	out := call(t, app, "migrate", "--force")
	if !strings.Contains(out, "No pending migrations") {
		t.Errorf("want nothing to run, got:\n%s", out)
	}
	if after := ranMigrations(t, app); !slices.Equal(before, after) {
		t.Errorf("migrations table changed:\n%v\n%v", before, after)
	}
	diff(t, restored, structure(t, app))
	status := call(t, app, "migrate:status")
	if strings.Contains(status, "Pending") {
		t.Errorf("migrate:status shows a pending migration:\n%s", status)
	}
}
