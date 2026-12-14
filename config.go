package spapi

import (
	"fmt"
	"strings"

	"go.laravel.com/config"

	"github.com/sopheaksem9999/sp-api-go/migrations"
	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
	"github.com/sopheaksem9999/sp-api-go/modules/mcp"
	"github.com/sopheaksem9999/sp-api-go/query"
)

// Config holds the package settings, read once from the environment.
type Config struct {
	Prefix         string // SP_API_PREFIX, no leading/trailing slash
	RPCPrefix      string // SP_API_RPC_PREFIX
	TenantHeader   string // SP_API_TENANT_HEADER
	EnableTenantID bool   // SP_ENABLE_TENANT_ID
	DefaultPerPage int    // SP_API_DEFAULT_PER_PAGE
	PerPageMax     int    // SP_API_PER_PAGE_MAX
	BulkMax        int    // SP_API_BULK_MAX
	BulkOperations bool   // SP_BULK_OPERATIONS: serve the bulk routes
	BulkBodyBytes  int64  // SP_API_BULK_BODY_BYTES: body limit of the bulk and upsert routes
	LimitMax       int    // SP_API_LIMIT_MAX (PHP record.limit_max)

	SkipTotalDefault bool // SP_PAGINATION_SKIP_TOTAL
	CursorComposite  bool // SP_PAGINATION_CURSOR_COMPOSITE: c1. tokens when paging off the key
	CursorBoundary   bool // SP_PAGINATION_CURSOR_BOUNDARY: compute last_cursor

	PermissionsEnabled  bool     // SP_PERMISSIONS_ENABLED: the built-in sp_permissions / sp_roles Authorizer
	PermissionsCacheTTL int      // SP_PERMISSIONS_CACHE_TTL seconds
	PermissionSeparator string   // SP_PERMISSION_SEPARATOR
	PermissionTenant    bool     // SP_PERMISSION_TENANT_SCOPED: direct permissions are filtered by the pivot tenant (PHP permissions.tenant_scoped)
	PermissionModelType string   // SP_PERMISSIONS_MODEL_TYPE: match assignments on this model_type too (Go only; empty = model_id alone)
	OwnRecordsPrefix    string   // SP_OWN_RECORDS_PERMISSION_PREFIX; empty turns own-records scoping off
	OwnerColumns        []string // SP_OWN_RECORDS_OWNER_COLUMNS

	IDType string // SP_API_ID_TYPE: `integer` or `uuid`, the key of the built-in audit and webhook tables (PHP record.id_type)
	Debug  bool   // APP_ENV is local or testing: X-Debug diagnostics are answered (PHP ignores the header elsewhere)

	CacheEnabled bool // SP_LARAVEL_API_CACHE_API
	CacheTTL     int  // SP_LARAVEL_API_CACHE_API_TTL seconds

	AuditEnabled        bool     // SP_LARAVEL_API_AUDIT_LOG_ENABLED
	AuditExcludedAttrs  []string // SP_API_AUDIT_EXCLUDED_ATTRIBUTES (PHP audit.excluded_attributes)
	AuditExcludedEvents []string // SP_API_AUDIT_EXCLUDED_EVENTS (PHP audit.excluded_events)
	AuditDiffOnly       bool     // SP_LARAVEL_API_AUDIT_LOG_DIFF_ONLY
	AuditRetentionDays  int      // SP_LARAVEL_API_AUDIT_LOG_RETENTION_DAYS (PHP audit.retention_days); 0 keeps entries forever
	AuditArchive        bool     // SP_LARAVEL_API_AUDIT_LOG_ARCHIVE_ENABLED: PHP archives before deleting; Go does not, so the cleanup refuses to run

	WebhooksEnabled       bool   // SP_LARAVEL_API_WEBHOOKS_ENABLED
	WebhooksQueue         string // SP_LARAVEL_API_WEBHOOKS_QUEUE
	WebhooksMaxPayload    int    // SP_LARAVEL_API_WEBHOOKS_MAX_PAYLOAD bytes
	WebhooksAllowPrivate  bool   // SP_LARAVEL_API_WEBHOOKS_ALLOW_PRIVATE_IPS (PHP webhooks.allow_private_ips)
	WebhooksTenantRate    int    // SP_API_WEBHOOKS_TENANT_RATE: deliveries one tenant may dispatch per second before the rest are spaced out
	WebhooksRetentionDays int    // SP_LARAVEL_API_WEBHOOKS_RETENTION_DAYS (Go only; PHP never prunes deliveries): clean-webhook-deliveries removes older ones; 0 keeps them

	BroadcastEvents bool     // SP_BROADCAST_EVENTS
	BroadcastTables []string // SP_BROADCAST_TABLES: empty means every table
	BroadcastNow    bool     // SP_BROADCAST_NOW: publish synchronously (SendNow) instead of queueing

	TenantColumn     string // SP_API_TENANT_COLUMN: the tenant column of the built-in tables (PHP record.tenant_column)
	TenantColumnType string // SP_API_TENANT_COLUMN_TYPE: string, integer, bigint or uuid, the cast of the PostgreSQL RLS policy (PHP record.tenant_column_type)

	AppName  string // APP_NAME: the document title
	AppURL   string // APP_URL: servers[0].url and the host the docs login may call
	AppEmail string // APP_EMAIL: info.contact.email

	DocsEnabled                     bool   // SP_LARAVEL_API_DOCS_ENABLED (Go only; PHP has no switch): false leaves out /{api}/docs/* and /api-docs*
	DocsPrivate                     bool   // SP_LARAVEL_API_DOCS_PRIVATE: /{api}/docs/* answer 404, /api-docs/openapi.json needs a signed-in caller
	DocsAllowPrivateIPs             bool   // SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS: the docs login may reach loopback and private addresses (local and testing only)
	DocsAllowPrivateIPsInProduction bool   // SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS_IN_PRODUCTION: keeps the switch above effective elsewhere
	DocsEmail                       string // SP_LARAVEL_API_DOCS_EMAIL: the one username the docs login accepts
	DocsLoginAPI                    string // SP_LARAVEL_API_DOCS_LOGIN_API (PHP api_docs.login_api)
	FilterDocsURL                   string // SP_LARAVEL_API_FILTER_DOCUMENTATION_URL

	AttachmentsEnabled bool // SP_ATTACHMENTS_ENABLED

	// MCP are the SP_API_MCP_* / SP_MCP_* settings (schema and data servers).
	MCP mcp.Settings

	// Attachments are the module's own settings (SP_ATTACHMENTS_*, APP_KEY).
	Attachments attachments.Settings
}

// ReadConfig reads the settings from env. It does not validate; see Validate.
func ReadConfig(env *config.Env) Config {
	return Config{
		Prefix:              strings.Trim(env.String("SP_API_PREFIX", "api/v1"), "/"),
		RPCPrefix:           strings.Trim(env.String("SP_API_RPC_PREFIX", "rpc"), "/"),
		TenantHeader:        env.String("SP_API_TENANT_HEADER", "X-Tenant-ID"),
		EnableTenantID:      env.Bool("SP_ENABLE_TENANT_ID", false),
		DefaultPerPage:      env.Int("SP_API_DEFAULT_PER_PAGE", 25),
		PerPageMax:          env.Int("SP_API_PER_PAGE_MAX", 10000),
		BulkMax:             env.Int("SP_API_BULK_MAX", 1000),
		BulkOperations:      env.Bool("SP_BULK_OPERATIONS", true),
		BulkBodyBytes:       int64(env.Int("SP_API_BULK_BODY_BYTES", 16<<20)),
		LimitMax:            env.Int("SP_API_LIMIT_MAX", 10000),
		SkipTotalDefault:    env.Bool("SP_PAGINATION_SKIP_TOTAL", false),
		CursorComposite:     env.Bool("SP_PAGINATION_CURSOR_COMPOSITE", true),
		CursorBoundary:      env.Bool("SP_PAGINATION_CURSOR_BOUNDARY", true),
		TenantColumn:        env.String("SP_API_TENANT_COLUMN", "tenant_id"),
		TenantColumnType:    strings.ToLower(env.String("SP_API_TENANT_COLUMN_TYPE", "string")),
		IDType:              strings.ToLower(env.String("SP_API_ID_TYPE", "integer")),
		Debug:               isLocalEnv(env.String("APP_ENV", "production")),
		CacheEnabled:        env.Bool("SP_LARAVEL_API_CACHE_API", false),
		CacheTTL:            env.Int("SP_LARAVEL_API_CACHE_API_TTL", 3600),
		AuditEnabled:        env.Bool("SP_LARAVEL_API_AUDIT_LOG_ENABLED", false),
		AuditExcludedAttrs:  csv(env.String("SP_API_AUDIT_EXCLUDED_ATTRIBUTES", "password,remember_token,email_verified_at,created_at,updated_at,deleted_at")),
		AuditExcludedEvents: csv(env.String("SP_API_AUDIT_EXCLUDED_EVENTS", "")),
		AuditDiffOnly:       env.Bool("SP_LARAVEL_API_AUDIT_LOG_DIFF_ONLY", false),
		AuditRetentionDays:  env.Int("SP_LARAVEL_API_AUDIT_LOG_RETENTION_DAYS", 365),
		AuditArchive:        env.Bool("SP_LARAVEL_API_AUDIT_LOG_ARCHIVE_ENABLED", false),

		WebhooksEnabled:       env.Bool("SP_LARAVEL_API_WEBHOOKS_ENABLED", false),
		WebhooksQueue:         env.String("SP_LARAVEL_API_WEBHOOKS_QUEUE", "default"),
		WebhooksMaxPayload:    env.Int("SP_LARAVEL_API_WEBHOOKS_MAX_PAYLOAD", 1048576),
		WebhooksAllowPrivate:  env.Bool("SP_LARAVEL_API_WEBHOOKS_ALLOW_PRIVATE_IPS", false),
		WebhooksTenantRate:    env.Int("SP_API_WEBHOOKS_TENANT_RATE", 4),
		WebhooksRetentionDays: env.Int("SP_LARAVEL_API_WEBHOOKS_RETENTION_DAYS", 30),

		BroadcastEvents:                 env.Bool("SP_BROADCAST_EVENTS", false),
		BroadcastTables:                 csv(env.String("SP_BROADCAST_TABLES", "")),
		BroadcastNow:                    env.Bool("SP_BROADCAST_NOW", false),
		PermissionsEnabled:              env.Bool("SP_PERMISSIONS_ENABLED", env.Bool("SP_PERMISSION_ENABLED", false)),
		PermissionsCacheTTL:             env.Int("SP_PERMISSIONS_CACHE_TTL", 3600),
		PermissionTenant:                env.Bool("SP_PERMISSION_TENANT_SCOPED", false),
		PermissionModelType:             env.String("SP_PERMISSIONS_MODEL_TYPE", ""),
		PermissionSeparator:             env.String("SP_PERMISSION_SEPARATOR", ":"),
		OwnRecordsPrefix:                env.String("SP_OWN_RECORDS_PERMISSION_PREFIX", "viewOwn"),
		OwnerColumns:                    ownerColumns(env.String("SP_OWN_RECORDS_OWNER_COLUMNS", "created_by_id,created_by")),
		AppName:                         env.String("APP_NAME", "Laravel"),
		AppURL:                          strings.TrimRight(env.String("APP_URL", ""), "/"),
		AppEmail:                        env.String("APP_EMAIL", ""),
		DocsEnabled:                     env.Bool("SP_LARAVEL_API_DOCS_ENABLED", true),
		DocsPrivate:                     env.Bool("SP_LARAVEL_API_DOCS_PRIVATE", false),
		DocsAllowPrivateIPs:             env.Bool("SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS", false),
		DocsAllowPrivateIPsInProduction: env.Bool("SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS_IN_PRODUCTION", false),
		DocsEmail:                       env.String("SP_LARAVEL_API_DOCS_EMAIL", ""),
		DocsLoginAPI:                    env.String("SP_LARAVEL_API_DOCS_LOGIN_API", "/v1/auth/login"),
		FilterDocsURL:                   env.String("SP_LARAVEL_API_FILTER_DOCUMENTATION_URL", ""),
		AttachmentsEnabled:              env.Bool("SP_ATTACHMENTS_ENABLED", true),
		MCP:                             mcp.ReadSettings(env),
		Attachments:                     attachments.ReadSettings(env),
	}
}

func isLocalEnv(appEnv string) bool {
	switch strings.ToLower(strings.TrimSpace(appEnv)) {
	case "local", "testing":
		return true
	}
	return false
}

func csv(raw string) []string {
	var out []string
	for _, c := range strings.Split(raw, ",") {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func ownerColumns(raw string) []string {
	var out []string
	for _, c := range strings.Split(raw, ",") {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

// MigrationSettings are the values the package migrations (PHP names) read.
func (c Config) MigrationSettings() migrations.Settings {
	s := migrations.Settings{IDType: c.IDType, Audit: c.AuditEnabled, Attachments: c.AttachmentsEnabled}
	if c.EnableTenantID {
		s.TenantColumn = c.TenantColumn
	}
	return s
}

// QueryOptions are the pagination settings the list endpoints pass to package
// query.
func (c Config) QueryOptions() query.Options {
	return query.Options{
		DefaultPerPage:   c.DefaultPerPage,
		PerPageMax:       c.PerPageMax,
		LimitMax:         c.LimitMax,
		SkipTotalDefault: c.SkipTotalDefault,
		Composite:        c.CursorComposite,
		Boundary:         c.CursorBoundary,
	}
}

// Validate is the startup check: it names the offending setting, never a value
// that could be a secret.
func (c Config) Validate() error {
	switch {
	case c.Prefix == "":
		return fmt.Errorf("sp-api: SP_API_PREFIX must not be empty")
	case c.RPCPrefix == "":
		return fmt.Errorf("sp-api: SP_API_RPC_PREFIX must not be empty")
	case c.DefaultPerPage < 1 || c.DefaultPerPage > c.PerPageMax:
		return fmt.Errorf("sp-api: SP_API_DEFAULT_PER_PAGE must be between 1 and SP_API_PER_PAGE_MAX")
	case c.LimitMax < 1:
		return fmt.Errorf("sp-api: SP_API_LIMIT_MAX must be at least 1")
	case c.BulkMax < 1:
		return fmt.Errorf("sp-api: SP_API_BULK_MAX must be at least 1")
	case c.BulkBodyBytes < 1024:
		return fmt.Errorf("sp-api: SP_API_BULK_BODY_BYTES must be at least 1024")
	case c.PermissionSeparator == "":
		return fmt.Errorf("sp-api: SP_PERMISSION_SEPARATOR must not be empty")
	case c.PermissionsCacheTTL < 0:
		return fmt.Errorf("sp-api: SP_PERMISSIONS_CACHE_TTL must not be negative")
	case c.IDType != "integer" && c.IDType != "uuid":
		return fmt.Errorf("sp-api: SP_API_ID_TYPE must be integer or uuid")
	case c.CacheTTL < 1:
		return fmt.Errorf("sp-api: SP_LARAVEL_API_CACHE_API_TTL must be at least 1")
	case c.WebhooksMaxPayload < 0:
		return fmt.Errorf("sp-api: SP_LARAVEL_API_WEBHOOKS_MAX_PAYLOAD must not be negative")
	case c.WebhooksTenantRate < 1:
		return fmt.Errorf("sp-api: SP_API_WEBHOOKS_TENANT_RATE must be at least 1")
	case c.AuditRetentionDays < 0:
		return fmt.Errorf("sp-api: SP_LARAVEL_API_AUDIT_LOG_RETENTION_DAYS must not be negative")
	case c.WebhooksRetentionDays < 0:
		return fmt.Errorf("sp-api: SP_LARAVEL_API_WEBHOOKS_RETENTION_DAYS must not be negative")
	case c.AttachmentsEnabled && c.Attachments.Validate() != nil:
		return c.Attachments.Validate()
	}
	return c.MCP.Validate(c.Attachments.MaxUploadBytes, c.AttachmentsEnabled)
}

// DocsLoginAllowsPrivate reports whether the docs login may call loopback and
// private addresses: the switch is development-only and ignored elsewhere unless
// the in-production opt-in is also set.
func (c Config) DocsLoginAllowsPrivate() bool {
	return c.DocsAllowPrivateIPs && (c.Debug || c.DocsAllowPrivateIPsInProduction)
}
