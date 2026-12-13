package spapi_test

import (
	"strings"
	"testing"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"

	spapi "github.com/sopheak/sp-api-go"
	"github.com/sopheak/sp-api-go/query"
	"github.com/sopheak/sp-api-go/schema"
)

func TestInvalidSettingStopsStartup(t *testing.T) {
	env := config.NewEnv(map[string]string{"SP_MCP_ATTACHMENTS": "true", "SP_ATTACHMENTS_ENABLED": "false"})
	err := spapi.ReadConfig(env).Validate()
	if err == nil || !strings.Contains(err.Error(), "SP_MCP_ATTACHMENTS") {
		t.Fatalf("want an error naming SP_MCP_ATTACHMENTS, got %v", err)
	}
}

func TestDefaultsAreValid(t *testing.T) {
	cfg := spapi.ReadConfig(config.NewEnv(nil))
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.Prefix != "api/v1" || cfg.RPCPrefix != "rpc" || cfg.TenantHeader != "X-Tenant-ID" || cfg.DefaultPerPage != 25 {
		t.Fatalf("defaults drifted: %+v", cfg)
	}
}

func TestRegisterIsIdempotent(t *testing.T) {
	// One Package value serves two applications; the second must register the
	// same routes without a duplicate-route or duplicate-service failure.
	pkg := spapi.New()
	for range 2 {
		app := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{pkg}})
		app.Get("/api/v1/mcp/schema").AssertMethodNotAllowed()
	}
}

func TestRegisteredTablesAreReadableAndRegisterIsIdempotent(t *testing.T) {
	pkg := spapi.New(func(r *spapi.Registry) {
		r.RegisterTable(schema.NewTable("invoices").Column("number", schema.TypeText))
	})
	for range 2 {
		laraveltest.New(t, laravel.Options{Packages: []laravel.Package{pkg}})
		tables := pkg.Tables().List()
		if len(tables) != 1 || tables[0].Name() != "invoices" {
			t.Fatalf("tables = %v", tables)
		}
	}
}

func TestADuplicateTableStopsStartup(t *testing.T) {
	pkg := spapi.New(func(r *spapi.Registry) {
		r.RegisterTable(schema.NewTable("invoices"))
		r.RegisterTable(schema.NewTable("invoices"))
	})
	if _, err := laravel.New(laravel.Options{Packages: []laravel.Package{pkg}}); err == nil || !strings.Contains(err.Error(), "invoices") {
		t.Fatalf("want an error naming the table, got %v", err)
	}
}

func TestPaginationSettingsHaveThePHPDefaults(t *testing.T) {
	opts := spapi.ReadConfig(config.NewEnv(nil)).QueryOptions()
	want := query.DefaultOptions()
	if opts != want {
		t.Fatalf("query options = %+v, want %+v", opts, want)
	}
	env := config.NewEnv(map[string]string{"SP_PAGINATION_SKIP_TOTAL": "true", "SP_API_LIMIT_MAX": "77", "SP_PAGINATION_CURSOR_COMPOSITE": "false"})
	got := spapi.ReadConfig(env).QueryOptions()
	if !got.SkipTotalDefault || got.LimitMax != 77 || got.Composite {
		t.Fatalf("env not read: %+v", got)
	}
}
