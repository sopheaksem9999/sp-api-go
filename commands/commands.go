// Package commands holds the console commands of the package: `sp-api:setup`,
// `validate`, `list-tables`, `make-table`, `generate-tables`, `cache:status`,
// `enable-pgsql-rls`, `export-openapi`, `export-bruno`, `export-postman` and the
// three cleanups (`clean-audit-logs`, `clean-temp-attachments`,
// `clean-webhook-deliveries`). They port the PHP package's
// `sp-laravel-api:*` commands: same options, same exit codes (0 success, 1
// failure, 2 for the export commands' option errors), with the Go package's own
// registry in place of PHP's config files.
//
// The package root builds an Env at Register and hands it to All.
package commands

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/schedule"

	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
	"github.com/sopheaksem9999/sp-api-go/modules/exporters"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Settings are the package settings the commands read or report.
type Settings struct {
	Prefix, TenantColumn, TenantColumnType, IDType string

	Tenancy, Cache, Audit, AuditArchive, Webhooks, Attachments, Permissions, Broadcast bool

	AuditRetentionDays, WebhooksRetentionDays int
	BroadcastTables                           []string
	MCPSchema, MCPData                        bool

	// ConfigError is what the startup validation said (nil when the settings are
	// valid; an invalid setting normally stops startup, so this is for hosts that
	// build the Env themselves).
	ConfigError error
}

// Env is everything the commands need from the running package.
type Env struct {
	Settings Settings
	// Tables are the registered tables, built-ins included.
	Tables func() []*schema.TableSchema
	// Spec renders the internal OpenAPI document as JSON.
	Spec func() ([]byte, error)
	// Export are the options of the Bruno and Postman exporters.
	Export exporters.Options
	// OpenAPIOutput is the default file of export-openapi.
	OpenAPIOutput string
	// CacheNamespace and CacheVersion read the query cache's namespace state;
	// both are nil while the cache is off.
	CacheNamespace func(table, tenantKey string) string
	CacheVersion   func(ctx context.Context, table, tenantKey string) (int64, error)
	// CleanTemp removes expired temporary attachments (nil when the module is off).
	CleanTemp func(ctx context.Context, o attachments.CleanOptions) (attachments.CleanReport, error)
	// Migrations are the names of the package migrations.
	Migrations []string
}

// All returns the commands, ready for app.Commands.
func All(e *Env) []laravel.Command {
	return []laravel.Command{
		&setup{env: e}, &validate{env: e}, &listTables{env: e}, &generateTables{env: e}, &makeTable{env: e}, &cacheStatus{env: e},
		&enableRLS{env: e}, &exportOpenAPI{env: e}, &exportBruno{exportCmd{env: e, format: "Bruno", defaultOutput: "api-client/bruno"}},
		&exportPostman{exportCmd{env: e, format: "Postman", defaultOutput: "api-client/postman/collection.json"}},
		newCleanAuditLogs(e), &cleanTempAttachments{env: e}, newCleanWebhookDeliveries(e),
	}
}

// Scheduled lists the command lines the package schedules daily, with the
// reason each may be skipped (the module is off, or its retention is 0).
func (e *Env) Scheduled() []Scheduled {
	s := e.Settings
	return []Scheduled{
		{Command: "sp-api:clean-audit-logs", Active: s.Audit && s.AuditRetentionDays > 0 && !s.AuditArchive},
		{Command: "sp-api:clean-temp-attachments", Active: s.Attachments && e.CleanTemp != nil},
		{Command: "sp-api:clean-webhook-deliveries", Active: s.Webhooks && s.WebhooksRetentionDays > 0},
	}
}

// Scheduled is one scheduled cleanup.
type Scheduled struct {
	Command string
	// Active is false when running it would only fail or do nothing: the module
	// is off, the retention is 0 (keep forever) or archiving is on.
	Active bool
}

// Schedule adds the three cleanups to s, daily and without overlapping. They run
// with --force: a scheduled run has nobody to answer a prompt. One whose module is
// off, or whose retention is 0, is skipped instead of failing every night.
func Schedule(e *Env, s *schedule.Schedule) {
	for _, c := range e.Scheduled() {
		active := c.Active
		s.Command(c.Command, "--force").Daily().WithoutOverlapping().Blocking().
			Skip(func(context.Context) (bool, error) { return !active, nil })
	}
}

// fail prints message on standard error and ends the command with code.
func fail(c *console.Console, code int, format string, a ...any) error {
	c.Error(fmt.Sprintf(format, a...))
	return console.Exit(code)
}

// repeated is a repeatable string flag (--table a --table b).
type repeated []string

func (r *repeated) String() string     { return strings.Join(*r, ",") }
func (r *repeated) Set(v string) error { *r = append(*r, v); return nil }

func tableFlag(f *flag.FlagSet, into *repeated, usage string) { f.Var(into, "table", usage) }
