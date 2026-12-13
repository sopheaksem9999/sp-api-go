package spapi

import (
	"fmt"
	"strings"

	"go.laravel.com/config"

	"github.com/sopheak/sp-api-go/query"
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

	AttachmentsEnabled bool // SP_ATTACHMENTS_ENABLED
	MCPAttachments     bool // SP_MCP_ATTACHMENTS
}

// ReadConfig reads the settings from env. It does not validate; see Validate.
func ReadConfig(env *config.Env) Config {
	return Config{
		Prefix:             strings.Trim(env.String("SP_API_PREFIX", "api/v1"), "/"),
		RPCPrefix:          strings.Trim(env.String("SP_API_RPC_PREFIX", "rpc"), "/"),
		TenantHeader:       env.String("SP_API_TENANT_HEADER", "X-Tenant-ID"),
		EnableTenantID:     env.Bool("SP_ENABLE_TENANT_ID", false),
		DefaultPerPage:     env.Int("SP_API_DEFAULT_PER_PAGE", 25),
		PerPageMax:         env.Int("SP_API_PER_PAGE_MAX", 10000),
		BulkMax:            env.Int("SP_API_BULK_MAX", 1000),
		BulkOperations:     env.Bool("SP_BULK_OPERATIONS", true),
		BulkBodyBytes:      int64(env.Int("SP_API_BULK_BODY_BYTES", 16<<20)),
		LimitMax:           env.Int("SP_API_LIMIT_MAX", 10000),
		SkipTotalDefault:   env.Bool("SP_PAGINATION_SKIP_TOTAL", false),
		CursorComposite:    env.Bool("SP_PAGINATION_CURSOR_COMPOSITE", true),
		CursorBoundary:     env.Bool("SP_PAGINATION_CURSOR_BOUNDARY", true),
		AttachmentsEnabled: env.Bool("SP_ATTACHMENTS_ENABLED", true),
		MCPAttachments:     env.Bool("SP_MCP_ATTACHMENTS", false),
	}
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
	case c.MCPAttachments && !c.AttachmentsEnabled:
		return fmt.Errorf("sp-api: SP_MCP_ATTACHMENTS is true, but the attachments module is disabled (SP_ATTACHMENTS_ENABLED)")
	}
	return nil
}
