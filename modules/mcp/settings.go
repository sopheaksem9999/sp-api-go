// Package mcp is the Model Context Protocol surface of the package: a JSON-RPC
// 2.0 server over HTTP (`/mcp`, `/mcp/message`, `/mcp/schema`) and stdio
// (`sp-api:mcp`) that exposes the registered tables as tools. Every data tool
// runs through the same access pipeline and record service as the REST routes,
// so permissions, tenancy, hidden columns, triggers and after-commit side
// effects are the same.
package mcp

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/url"
	"strings"
	"time"

	"go.laravel.com/config"

	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Schema token strength: shorter than this, or with fewer distinct bytes (a
// run of one character, `abab...`), and the endpoint refuses everyone.
const (
	MinSchemaTokenLen      = 16
	MinSchemaTokenDistinct = 8
)

// Exposure modes (PHP `record.mcp.mode`).
const (
	ModeAll       = "all"
	ModeAllowlist = "allowlist"
)

// AttachmentSettings are the SP_MCP_ATTACHMENTS* settings.
type AttachmentSettings struct {
	Enabled         bool  // SP_MCP_ATTACHMENTS
	MaxInlineRead   int64 // SP_MCP_ATTACHMENTS_MAX_INLINE_READ_BYTES
	MaxInlineUpload int64 // SP_MCP_ATTACHMENTS_MAX_INLINE_UPLOAD_BYTES
	ReadScope       string
	WriteScope      string
}

// Settings are the MCP settings every transport shares.
type Settings struct {
	SchemaEnabled bool   // SP_API_MCP_ENABLED
	SchemaToken   string // SP_API_MCP_TOKEN
	DataEnabled   bool   // SP_RECORD_MCP_ENABLED (PHP: SP_MCP_ENABLED)

	ReadOnly           bool          // SP_MCP_READ_ONLY (default true)
	Mode               string        // SP_MCP_MODE (default allowlist: only `all` widens it)
	ScopeRead          string        // SP_MCP_SCOPE_READ
	ScopeWrite         string        // SP_MCP_SCOPE_WRITE
	RatePerMinute      int           // SP_MCP_RATE_LIMIT_PER_MINUTE (0 is off)
	MaxBody            int           // SP_MCP_MAX_BODY_BYTES
	MaxBatch           int           // SP_MCP_MAX_BATCH
	MaxResult          int           // SP_MCP_MAX_RESULT_BYTES
	ToolTimeout        time.Duration // SP_MCP_TOOL_TIMEOUT seconds
	MaxPerPage         int           // SP_MCP_MAX_PER_PAGE
	RequestDeadline    time.Duration // SP_MCP_REQUEST_DEADLINE seconds
	SchemaFailureLimit int           // SP_MCP_SCHEMA_FAILURE_LIMIT failed token attempts a minute; 0 is off
	AllowedOrigins     []string      // SP_MCP_ALLOWED_ORIGINS

	Attachments AttachmentSettings
	ReadPlan    ReadPlanSettings
	OAuth       OAuthSettings
}

// ReadSettings reads the settings from env. It does not validate; see Validate.
func ReadSettings(env *config.Env) Settings {
	mode := strings.ToLower(strings.TrimSpace(env.String("SP_MCP_MODE", ModeAllowlist)))
	if mode != ModeAll {
		mode = ModeAllowlist
	}
	list := func(key string) []string {
		var out []string
		for _, item := range strings.Split(env.String(key, ""), ",") {
			if item = strings.TrimSpace(item); item != "" {
				out = append(out, item)
			}
		}
		return out
	}
	return Settings{
		SchemaEnabled:      env.Bool("SP_API_MCP_ENABLED", false),
		SchemaToken:        env.String("SP_API_MCP_TOKEN", ""),
		DataEnabled:        env.Bool("SP_RECORD_MCP_ENABLED", env.Bool("SP_MCP_ENABLED", false)),
		ReadOnly:           env.Bool("SP_MCP_READ_ONLY", true),
		Mode:               mode,
		ScopeRead:          strings.TrimSpace(env.String("SP_MCP_SCOPE_READ", "mcp:read")),
		ScopeWrite:         strings.TrimSpace(env.String("SP_MCP_SCOPE_WRITE", "mcp:write")),
		RatePerMinute:      env.Int("SP_MCP_RATE_LIMIT_PER_MINUTE", 0),
		MaxBody:            env.Int("SP_MCP_MAX_BODY_BYTES", 1<<20),
		MaxBatch:           env.Int("SP_MCP_MAX_BATCH", 20),
		MaxResult:          env.Int("SP_MCP_MAX_RESULT_BYTES", 1<<20),
		ToolTimeout:        time.Duration(env.Int("SP_MCP_TOOL_TIMEOUT", 30)) * time.Second,
		MaxPerPage:         env.Int("SP_MCP_MAX_PER_PAGE", 100),
		RequestDeadline:    time.Duration(env.Int("SP_MCP_REQUEST_DEADLINE", 60)) * time.Second,
		SchemaFailureLimit: env.Int("SP_MCP_SCHEMA_FAILURE_LIMIT", 10),
		AllowedOrigins:     list("SP_MCP_ALLOWED_ORIGINS"),
		OAuth: OAuthSettings{
			Resource:             strings.TrimSpace(env.String("SP_MCP_OAUTH_RESOURCE", "")),
			AuthorizationServers: list("SP_MCP_OAUTH_AUTHORIZATION_SERVERS"),
			ScopesSupported:      list("SP_MCP_OAUTH_SCOPES_SUPPORTED"),
			ResourceMetadataURL:  strings.TrimSpace(env.String("SP_MCP_OAUTH_RESOURCE_METADATA_URL", "")),
		},
		ReadPlan: ReadPlanSettings{
			Enabled:              env.Bool("SP_MCP_READ_PLAN_ENABLED", false),
			Allowlist:            strings.FieldsFunc(env.String("SP_MCP_READ_PLAN_ALLOWLIST", ""), func(r rune) bool { return r == ',' || r == ' ' }),
			MaxBytes:             env.Int("SP_MCP_READ_PLAN_MAX_BYTES", 16384),
			MaxDepth:             env.Int("SP_MCP_READ_PLAN_MAX_DEPTH", 24),
			MaxSteps:             env.Int("SP_MCP_READ_PLAN_MAX_STEPS", 8),
			MaxCalls:             env.Int("SP_MCP_READ_PLAN_MAX_CALLS", 8),
			MaxRows:              env.Int("SP_MCP_READ_PLAN_MAX_ROWS", 100),
			MaxDuration:          time.Duration(env.Int("SP_MCP_READ_PLAN_MAX_DURATION_MS", 2000)) * time.Millisecond,
			MaxIntermediateBytes: env.Int("SP_MCP_READ_PLAN_MAX_INTERMEDIATE_BYTES", 131072),
			MaxResultBytes:       env.Int("SP_MCP_READ_PLAN_MAX_RESULT_BYTES", 32768),
		},
		Attachments: AttachmentSettings{
			Enabled:         env.Bool("SP_MCP_ATTACHMENTS", false),
			MaxInlineRead:   int64(env.Int("SP_MCP_ATTACHMENTS_MAX_INLINE_READ_BYTES", 262144)),
			MaxInlineUpload: int64(env.Int("SP_MCP_ATTACHMENTS_MAX_INLINE_UPLOAD_BYTES", 1048576)),
			ReadScope:       strings.TrimSpace(env.String("SP_MCP_ATTACHMENTS_READ_SCOPE", "attachment:read")),
			WriteScope:      strings.TrimSpace(env.String("SP_MCP_ATTACHMENTS_WRITE_SCOPE", "attachment:write")),
		},
	}
}

// TokenStrong reports whether token is long and varied enough to be a secret.
func TokenStrong(token string) bool {
	if len(token) < MinSchemaTokenLen {
		return false
	}
	var seen [256]bool
	distinct := 0
	for i := range len(token) {
		if !seen[token[i]] {
			seen[token[i]] = true
			distinct++
		}
	}
	return distinct >= MinSchemaTokenDistinct
}

// Validate is the startup check. It names the offending setting, never its
// value. maxUploadBytes is the attachments module's own upload limit and
// attachmentsEnabled says whether the module is on; they matter only with
// SP_MCP_ATTACHMENTS=true (with the flag off nothing about attachments is
// checked).
func (s Settings) Validate(maxUploadBytes int64, attachmentsEnabled bool) error {
	switch {
	case s.SchemaEnabled && s.SchemaToken != "" && !TokenStrong(s.SchemaToken):
		return fmt.Errorf("sp-api: SP_API_MCP_TOKEN must be at least %d bytes with at least %d distinct bytes when it is set", MinSchemaTokenLen, MinSchemaTokenDistinct)
	case strings.TrimSpace(s.ScopeRead) == "" || strings.TrimSpace(s.ScopeWrite) == "":
		return fmt.Errorf("sp-api: SP_MCP_SCOPE_READ and SP_MCP_SCOPE_WRITE must not be empty")
	case s.MaxBody < 1024:
		return fmt.Errorf("sp-api: SP_MCP_MAX_BODY_BYTES must be at least 1024")
	case s.MaxBatch < 1:
		return fmt.Errorf("sp-api: SP_MCP_MAX_BATCH must be at least 1")
	case s.MaxResult < 1024:
		return fmt.Errorf("sp-api: SP_MCP_MAX_RESULT_BYTES must be at least 1024")
	case s.MaxPerPage < 1:
		return fmt.Errorf("sp-api: SP_MCP_MAX_PER_PAGE must be at least 1")
	case s.ToolTimeout < time.Second || s.RequestDeadline < time.Second:
		return fmt.Errorf("sp-api: SP_MCP_TOOL_TIMEOUT and SP_MCP_REQUEST_DEADLINE must be at least 1 second")
	case s.RatePerMinute < 0 || s.SchemaFailureLimit < 0:
		return fmt.Errorf("sp-api: SP_MCP_RATE_LIMIT_PER_MINUTE and SP_MCP_SCHEMA_FAILURE_LIMIT must not be negative")
	}
	a := s.Attachments
	if !a.Enabled {
		return nil
	}
	switch {
	case !attachmentsEnabled:
		return fmt.Errorf("sp-api: SP_MCP_ATTACHMENTS is true, but the attachments module is disabled (SP_ATTACHMENTS_ENABLED)")
	case a.MaxInlineRead < 1024 || a.MaxInlineRead > maxUploadBytes:
		return fmt.Errorf("sp-api: SP_MCP_ATTACHMENTS_MAX_INLINE_READ_BYTES must be between 1024 and the attachments upload limit (%d)", maxUploadBytes)
	case a.MaxInlineUpload < 1024 || a.MaxInlineUpload > maxUploadBytes:
		return fmt.Errorf("sp-api: SP_MCP_ATTACHMENTS_MAX_INLINE_UPLOAD_BYTES must be between 1024 and the attachments upload limit (%d)", maxUploadBytes)
	case strings.TrimSpace(a.ReadScope) == "" || strings.TrimSpace(a.WriteScope) == "":
		return fmt.Errorf("sp-api: SP_MCP_ATTACHMENTS_READ_SCOPE and SP_MCP_ATTACHMENTS_WRITE_SCOPE must not be empty")
	}
	return nil
}

// VerifySchemaToken compares the bearer token with the configured one in
// constant time. It refuses everyone while the configured token is weak or when
// no token was sent. Both sides are hashed first so neither content nor length
// shows in the timing.
func (s Settings) VerifySchemaToken(given string) bool {
	if !TokenStrong(s.SchemaToken) || given == "" {
		return false
	}
	a, b := sha256.Sum256([]byte(s.SchemaToken)), sha256.Sum256([]byte(given))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

// CanRead says whether a key with these scopes may call a read tool: the read
// or the write scope. No principal means no restriction.
func (s Settings) CanRead(p *Principal) bool {
	return p == nil || p.hasScope(s.ScopeRead) || p.hasScope(s.ScopeWrite)
}

// CanWrite says whether a key may call a write tool.
func (s Settings) CanWrite(p *Principal) bool { return p == nil || p.hasScope(s.ScopeWrite) }

// CanReadAttachments is the attachments layer of CanRead.
func (s Settings) CanReadAttachments(p *Principal) bool {
	return p == nil || p.hasScope(s.Attachments.ReadScope) || p.hasScope(s.Attachments.WriteScope)
}

// CanWriteAttachments is the attachments layer of CanWrite.
func (s Settings) CanWriteAttachments(p *Principal) bool {
	return p == nil || p.hasScope(s.Attachments.WriteScope)
}

// OriginAllowed is the DNS-rebinding and cross-site guard of the HTTP
// transport. present says an Origin header was sent (a server-side client sends
// none, which is allowed). An origin that does not parse (`null`, a path, a
// scheme other than http or https) is refused. With AllowedOrigins set only
// those exact origins pass; without it the origin must be a loopback host or
// have the request's own host.
func (s Settings) OriginAllowed(origin, host string, present bool) bool {
	if !present {
		return true
	}
	parsed, ok := parseOrigin(origin)
	if !ok {
		return false
	}
	if len(s.AllowedOrigins) > 0 {
		for _, allowed := range s.AllowedOrigins {
			if a, ok := parseOrigin(allowed); ok && a == parsed {
				return true
			}
		}
		return false
	}
	if isLoopback(parsed.host) {
		return true
	}
	h := stripPort(strings.ToLower(strings.TrimSpace(host)))
	return h != "" && h == parsed.host
}

type originParts struct{ scheme, host, port string }

func parseOrigin(raw string) (originParts, bool) {
	u, err := url.Parse(strings.TrimSpace(strings.ToLower(raw)))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		(u.Path != "" && u.Path != "/") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return originParts{}, false
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return originParts{scheme: u.Scheme, host: u.Hostname(), port: port}, true
}

func stripPort(authority string) string {
	if strings.HasPrefix(authority, "[") {
		if i := strings.Index(authority, "]"); i > 0 {
			return authority[1:i]
		}
	}
	if i := strings.LastIndex(authority, ":"); i >= 0 && strings.Count(authority, ":") == 1 {
		return authority[:i]
	}
	return authority
}

func isLoopback(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return strings.HasPrefix(host, "127.")
}

// ExposureActions are the actions a table's MCP exposure is decided per.
var ExposureActions = []string{"list", "read", "create", "update", "delete"}

// Allows reports whether agents may call action on t (PHP McpExposure::allows):
// a table with MCP(false) never; an unset one only under mode `all`;
// MCPActions, when set, lists the allowed actions.
func (s Settings) Allows(t *schema.TableSchema, action string) bool {
	on, set := t.MCPSetting()
	if set && !on {
		return false
	}
	if !set && s.Mode != ModeAll {
		return false
	}
	actions := t.MCPActionList()
	if actions == nil {
		return true
	}
	for _, a := range actions {
		if a == action {
			return true
		}
	}
	return false
}

// Visible reports whether any action of t is exposed.
func (s Settings) Visible(t *schema.TableSchema) bool {
	for _, a := range ExposureActions {
		if s.Allows(t, a) {
			return true
		}
	}
	return false
}
