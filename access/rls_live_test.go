package access_test

import (
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"strings"
	"testing"

	"go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/laraveltest"

	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/query"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Needs SP_API_TEST_PG_URL (a superuser or table owner, able to create roles)
// and skips without it. The table is created and committed by the owner, row
// level security is switched on with the package's own statements, and the
// service then runs as a NON-OWNER role (RLS does not bind a table's owner or
// a superuser) on a one-connection pool, so every request reuses the same
// connection.

const (
	tenantA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	tenantB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

func notesTable() *schema.TableSchema {
	return schema.NewTable("rls_notes").Public().IDType(schema.IDUUID).
		Column("tenant_id", schema.TypeUUID).Column("body", schema.TypeText).
		TenantColumn("tenant_id").Required("body")
}

func withUser(t *testing.T, raw, user, password string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal("SP_API_TEST_PG_URL is not a URL")
	}
	u.User = url.UserPassword(user, password)
	return u.String()
}

// open is an application on url with a pool of the given size.
func open(t *testing.T, url string, connections int) *laravel.App {
	t.Helper()
	cfg := laraveltest.Config()
	cfg.Database.URL = url
	cfg.Database.MaxConnections = connections
	app, err := laravel.New(laravel.Options{Config: cfg, Drivers: []db.Driver{postgres.Driver}})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func TestRLSNeverLeaksTheTenantOfAReusedPooledConnection(t *testing.T) {
	adminURL := os.Getenv("SP_API_TEST_PG_URL")
	if adminURL == "" {
		t.Skip("SP_API_TEST_PG_URL is not set")
	}
	ctx := context.Background()
	admin, err := db.Open(db.Config{URL: adminURL, MaxConnections: 2}, postgres.Driver)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	exec := func(sql string) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	// The live CI server requires SCRAM on TCP connections. Use an ephemeral
	// login so the test never depends on a preconfigured role or password.
	role := "spapi_rls_app_" + strings.ToLower(rand.Text())
	password := rand.Text()
	if _, err := admin.Exec(ctx, "create role "+role+" login nosuperuser nobypassrls password '"+password+"'"); err != nil {
		t.Fatal("could not provision the temporary PostgreSQL RLS test login")
	}
	defer func() {
		if _, err := admin.Exec(ctx, "drop role "+role); err != nil {
			t.Errorf("drop PostgreSQL RLS test role: %v", err)
		}
	}()

	exec("drop table if exists rls_notes")
	exec(`create table rls_notes (id uuid primary key, tenant_id uuid not null, body text not null)`)
	defer func() { _, _ = admin.Exec(ctx, "drop table if exists rls_notes") }()
	exec("grant select, insert, update, delete on rls_notes to " + role)

	statements, err := access.EnableRLSStatements("rls_notes", "tenant_id", access.RLSCastFor("uuid"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range statements {
		exec(s)
	}
	exec("insert into rls_notes values ('11111111-1111-4111-8111-111111111111', '" + tenantA + "', 'a-secret'), ('22222222-2222-4222-8222-222222222222', '" + tenantB + "', 'b-secret')")

	// The service as the non-owner, on ONE connection.
	app := open(t, withUser(t, adminURL, role, password), 1)
	defer app.Close()
	actx := app.Context(ctx)
	conn := db.From(actx)
	tables := schema.NewRegistry()
	if err := tables.RegisterTable(notesTable()); err != nil {
		t.Fatal(err)
	}
	svc := crud.NewService(tables, query.DefaultOptions(), true)
	notes, _ := tables.Get("rls_notes")

	bodies := func(tenant string) []string {
		t.Helper()
		res, err := svc.List(actx, notes, crud.Caller{TenantID: tenant}, url.Values{})
		if err != nil {
			t.Fatalf("list as %s: %v", tenant, err)
		}
		var out []string
		for _, row := range res.Rows {
			out = append(out, row["body"].(string))
		}
		return out
	}

	// Sanity: the role really is subject to RLS (this is what the app must
	// survive), and RLS alone, with no tenant setting, is the PHP policy:
	// no tenant means no restriction.
	var count int
	if err := conn.QueryRowContext(actx, "select count(*) from rls_notes").Scan(&count); err != nil || count != 2 {
		t.Fatalf("no tenant setting: count = %d, %v (PHP policy shows every row)", count, err)
	}

	for round := 0; round < 3; round++ {
		if got := bodies(tenantA); len(got) != 1 || got[0] != "a-secret" {
			t.Fatalf("tenant A saw %v", got)
		}
		if got := bodies(tenantB); len(got) != 1 || got[0] != "b-secret" {
			t.Fatalf("tenant B, on the connection tenant A just used, saw %v", got)
		}
	}

	// The policy alone, with no tenant predicate from the application: inside
	// the service's transaction a plain count sees only the caller's rows, for
	// A then B then A on the one reused connection.
	for _, tenant := range []string{tenantA, tenantB, tenantA} {
		var visible int
		err := svc.Transaction(actx, crud.Caller{TenantID: tenant}, func(ctx context.Context) error {
			return db.From(ctx).QueryRowContext(ctx, "select count(*) from rls_notes").Scan(&visible)
		})
		if err != nil || visible != 1 {
			t.Fatalf("raw count under tenant %s = %d, %v; the policy leaked", tenant, visible, err)
		}
	}

	// Database-level proof, independent of the application's WHERE: after a
	// tenant transaction the setting reads back as '' (not NULL) and the
	// policy must treat that as "no tenant" without a cast error.
	if err := db.Transaction(actx, func(ctx context.Context) error {
		sql, args := access.TenantStatement(&[]string{tenantA}[0])
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			return err
		}
		var n int
		return db.From(ctx).QueryRowContext(ctx, "select count(*) from rls_notes").Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	var setting string
	if err := conn.QueryRowContext(actx, "select coalesce(current_setting('app.tenant_id', true), '<null>')").Scan(&setting); err != nil {
		t.Fatal(err)
	}
	if setting != "" {
		t.Fatalf("a transaction-local setting outlived its transaction: %q", setting)
	}
	if err := conn.QueryRowContext(actx, "select count(*) from rls_notes").Scan(&count); err != nil {
		t.Fatalf("the policy raised on an empty setting: %v", err)
	}

	// Writes: the row is created under the tenant and the policy lets it in.
	if _, err := svc.Create(actx, notes, crud.Caller{TenantID: tenantB}, map[string]any{"body": "b-new"}); err != nil {
		t.Fatalf("create as B: %v", err)
	}
	if got := bodies(tenantA); len(got) != 1 {
		t.Fatalf("tenant A sees %v after B wrote", got)
	}
	if got := bodies(tenantB); len(got) != 2 {
		t.Fatalf("tenant B sees %v", got)
	}

	// The application keeps its own tenant predicate: even a role that
	// bypasses RLS never gets another tenant's rows through the API.
	owner := open(t, adminURL, 2)
	defer owner.Close()
	adminCtx := owner.Context(ctx)
	adminSvc := crud.NewService(tables, query.DefaultOptions(), true)
	res, err := adminSvc.List(adminCtx, notes, crud.Caller{TenantID: tenantA}, url.Values{})
	if err != nil || len(res.Rows) != 1 {
		t.Fatalf("owner connection, tenant A: %v %v", res, err)
	}

	// A missing tenant stays an application error, not a policy fall-through.
	_, err = svc.List(actx, notes, crud.Caller{}, url.Values{})
	if env, ok := err.(*envelope.Error); !ok || env.Status != 400 {
		t.Fatalf("no tenant = %v", err)
	}
}
