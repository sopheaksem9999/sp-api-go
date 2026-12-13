package spapi_test

import (
	"strings"
	"testing"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"

	spapi "github.com/sopheak/sp-api-go"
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
