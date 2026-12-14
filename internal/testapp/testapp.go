// Package testapp builds a fresh application with the package installed.
package testapp

import (
	"os"
	"testing"

	"go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// PGURLEnv names the environment variable that points the dual-database tests
// at a PostgreSQL server. Unset, those tests skip.
const PGURLEnv = "SP_API_TEST_PG_URL"

// New returns a test client over an app with sp-api-go installed and a fresh
// in-memory SQLite database per client.
func New(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	return build(t, "sqlite::memory:", nil, with)
}

// NewWithTables is New with tables registered on the package.
func NewWithTables(t testing.TB, tables []*schema.TableSchema, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	return build(t, "sqlite::memory:", tables, with)
}

// Auto is NewWithTables on SQLite, or on PostgreSQL when SP_API_TEST_PG_URL is
// set, so one suite runs against either database.
func Auto(t testing.TB, tables []*schema.TableSchema, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	if url := os.Getenv(PGURLEnv); url != "" {
		return build(t, url, tables, with)
	}
	return build(t, "sqlite::memory:", tables, with)
}

// NewPostgres is New over the PostgreSQL server in SP_API_TEST_PG_URL, or skips
// the test when it is unset. Each client runs in a rolled-back transaction.
func NewPostgres(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	url := os.Getenv(PGURLEnv)
	if url == "" {
		t.Skipf("%s is not set", PGURLEnv)
	}
	return build(t, url, nil, with)
}

// AutoConfigured is Auto with a host configure function run after the tables
// (RPC functions, hooks).
func AutoConfigured(t testing.TB, tables []*schema.TableSchema, configure func(*spapi.Registry), with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	url := "sqlite::memory:"
	if v := os.Getenv(PGURLEnv); v != "" {
		url = v
	}
	return buildWith(t, url, tables, configure, with)
}

func build(t testing.TB, databaseURL string, tables []*schema.TableSchema, with []laraveltest.Option) *laraveltest.Client {
	t.Helper()
	return buildWith(t, databaseURL, tables, nil, with)
}

func buildWith(t testing.TB, databaseURL string, tables []*schema.TableSchema, configure func(*spapi.Registry), with []laraveltest.Option) *laraveltest.Client {
	t.Helper()
	cfg := laraveltest.Config()
	cfg.Database.URL = databaseURL
	options := laravel.Options{
		Config:  cfg,
		Drivers: []db.Driver{postgres.Driver, mysql.Driver, sqlite.Driver},
		Packages: []laravel.Package{spapi.New(func(r *spapi.Registry) {
			for _, table := range tables {
				r.RegisterTable(table)
			}
			if configure != nil {
				configure(r)
			}
		})},
	}
	return laraveltest.New(t, options, append([]laraveltest.Option{laraveltest.RefreshDatabase}, with...)...)
}
