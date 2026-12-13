package spapi

import (
	"fmt"
	"strings"

	"go.laravel.com/config"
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
		AttachmentsEnabled: env.Bool("SP_ATTACHMENTS_ENABLED", true),
		MCPAttachments:     env.Bool("SP_MCP_ATTACHMENTS", false),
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
	case c.BulkMax < 1:
		return fmt.Errorf("sp-api: SP_API_BULK_MAX must be at least 1")
	case c.MCPAttachments && !c.AttachmentsEnabled:
		return fmt.Errorf("sp-api: SP_MCP_ATTACHMENTS is true, but the attachments module is disabled (SP_ATTACHMENTS_ENABLED)")
	}
	return nil
}
