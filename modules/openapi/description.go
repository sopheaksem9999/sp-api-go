package openapi

import (
	_ "embed"
	"strconv"
	"strings"
)

//go:embed description.md.tmpl
var descriptionTemplate string

// description is `info.description`: PHP's prose with the configured values.
func (g *generator) description() string {
	composite := "disabled"
	if g.s.CursorComposite {
		composite = "enabled"
	}
	return strings.NewReplacer(
		"{{API_PREFIX}}", g.s.APIPrefix,
		"{{TENANT_HEADER}}", g.s.TenantHeader,
		"{{TENANT_COLUMN}}", g.s.TenantColumn,
		"{{RATE_LIMITS}}", " none (global `api-reads` / `api-writes` / `api-functions` limits apply)",
		"{{MAX_DEPTH}}", strconv.Itoa(g.s.MaxDepth),
		"{{MAX_PER_PAGE}}", strconv.Itoa(g.s.PerPageMax),
		"{{PAGINATION_MODE}}", g.s.PaginationMode,
		"{{CURSOR_COLUMN}}", g.s.CursorColumn,
		"{{COMPOSITE}}", composite,
		"{{SKIP_TOTAL}}", strconv.FormatBool(g.s.SkipTotalDefault),
	).Replace(descriptionTemplate)
}

// LLMS is the agent contract served at `/docs/llms.txt` and `/docs/llms.mdx`
// (PHP generateLlmMdx): counts only, no table or column names.
func LLMS(src Source) string {
	s := src.Settings.withDefaults()
	openAPIPath := "/" + s.APIPrefix + "/docs/openapi.json"
	openAPIURL := openAPIPath
	if s.ServerURL != "" {
		openAPIURL = s.ServerURL + openAPIPath
	}
	globalRPC := "/" + s.APIPrefix + "/{functionName}"
	tableRPC := "/" + s.APIPrefix + "/{table}/{functionName}"
	if s.RPCPrefix != "" {
		globalRPC = "/" + s.APIPrefix + "/" + s.RPCPrefix + "/{functionName}"
		tableRPC = "/" + s.APIPrefix + "/{table}/" + s.RPCPrefix + "/{functionName}"
	}
	return strings.NewReplacer(
		"{{OPENAPI_URL}}", openAPIURL,
		"{{TENANT_HEADER}}", s.TenantHeader,
		"{{TENANT_COLUMN}}", s.TenantColumn,
		"{{API_PREFIX}}", s.APIPrefix,
		"{{GLOBAL_RPC}}", globalRPC,
		"{{TABLE_RPC}}", tableRPC,
		"{{TABLES}}", strconv.Itoa(len(src.exposed())),
		"{{FUNCTIONS}}", strconv.Itoa(len(src.globalFunctions())),
	).Replace(llmsTemplate)
}

//go:embed llms.md.tmpl
var llmsTemplate string
