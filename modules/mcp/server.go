package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/date"
	"go.laravel.com/rate"

	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/handlers"
	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
	"github.com/sopheaksem9999/sp-api-go/modules/mcp/protocol"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// ProtocolVersion is the MCP revision of a client that names none: it predates
// negotiation.
const ProtocolVersion = "2024-11-05"

// protocolVersions are the revisions the server speaks, newest last.
var protocolVersions = []string{ProtocolVersion, "2025-03-26", "2025-06-18", "2025-11-25"}

// negotiateProtocol is the client's revision when spoken, else the newest.
func negotiateProtocol(requested any) string {
	switch v, _ := requested.(string); {
	case requested == nil:
		return ProtocolVersion
	case slices.Contains(protocolVersions, v):
		return v
	}
	return protocolVersions[len(protocolVersions)-1]
}

const (
	maxToolName  = 128
	maxErrorText = 2000
	// genericFailure is what a server fault says: no SQL, path or disk name.
	genericFailure = "An error occurred. The details are in the application log."
)

// Server answers MCP messages for one application. It holds no per-request
// state: the caller, tenant and scopes come from the context of each call.
type Server struct {
	Settings Settings
	Records  *crud.Service
	Gate     *access.Gate
	// OwnerColumns are the owner column candidates after a table's own (own-records
	// scoping), as the REST routes use them.
	OwnerColumns []string
	// Files is the attachments core, nil when the module is off.
	Files *attachments.Core
	// Tenancy says SP_ENABLE_TENANT_ID is on.
	Tenancy        bool
	RPCPrefix      string
	APIPrefix      string // without slashes: `api/v1`
	TenantHeader   string
	DefaultPerPage int
	// ServerName is serverInfo.name.
	ServerName string
}

// Dispatcher is the JSON-RPC dispatcher of one transport. schemaOnly serves the
// schema tools alone and needs no caller.
func (s *Server) Dispatcher(schemaOnly bool) protocol.Dispatcher {
	d := protocol.Dispatcher{
		Handle: func(ctx context.Context, m protocol.Message) (any, error) {
			return s.route(ctx, schemaOnly, m)
		},
		MaxBody:  s.Settings.MaxBody,
		MaxBatch: s.Settings.MaxBatch,
		Deadline: s.Settings.RequestDeadline,
	}
	if !schemaOnly {
		d.Before = s.rateLimit
	}
	return d
}

// rateLimit counts the messages of a body against the principal's key. Only a
// principal with a RateLimitKey is limited (PHP ThrottleMcpPrincipal): there is
// no per-user fallback. A refusal is a JSON-RPC -32000, never the REST envelope.
func (s *Server) rateLimit(ctx context.Context, messages int) *protocol.Outcome {
	return s.chargeMessages(ctx, messages, false)
}

func (s *Server) chargeMessages(ctx context.Context, messages int, bounded bool) *protocol.Outcome {
	p := PrincipalFrom(ctx)
	if s.Settings.RatePerMinute <= 0 || p == nil || p.RateLimitKey == "" {
		return nil
	}
	limit := rate.PerMinute(s.Settings.RatePerMinute)
	for range messages {
		if _, err := rate.Attempt(ctx, "sp-api:mcp:"+p.RateLimitKey, limit); err != nil {
			var over *rate.TooManyAttemptsError
			if errors.As(err, &over) {
				out := protocol.Quick(http.StatusTooManyRequests, protocol.ServerError, "Rate limit exceeded. Try again later.")
				out.RetryAfter = int(over.RetryAfter.Seconds()) + 1
				return &out
			}
			if bounded {
				slog.ErrorContext(ctx, "sp-api: MCP plan rate accounting failed")
			} else {
				slog.ErrorContext(ctx, "sp-api: mcp rate limiter failed", "error", err)
			}
			out := protocol.Quick(http.StatusInternalServerError, protocol.InternalError, "Internal error")
			return &out
		}
	}
	return nil
}

// caller is who and where one call runs as: never taken from tool arguments.
type caller struct {
	actor  string
	authed bool
	tenant string
	scopes *Principal
}

func (s *Server) callerOf(ctx context.Context) caller {
	c := caller{scopes: PrincipalFrom(ctx)}
	if p, ok := s.Gate.Principal(ctx); ok {
		c.actor, c.authed = p.ID(), true
	}
	// With a granted set the request's tenant does not choose: inTenant does.
	if c.scopes == nil || c.scopes.Tenants == nil {
		c.tenant, _ = handlers.TenantID(ctx)
		c.tenant = strings.TrimSpace(c.tenant)
	}
	return c
}

func rpcErr(code int, message string) *protocol.Error {
	return &protocol.Error{Code: code, Message: message}
}

var (
	errUnauthenticated = rpcErr(protocol.Unauthenticated, "Unauthenticated")
	errForbidden       = rpcErr(protocol.Forbidden, "Forbidden")
	errNoTool          = rpcErr(protocol.MethodNotFound, "Tool not found")
)

func (s *Server) route(ctx context.Context, schemaOnly bool, m protocol.Message) (any, error) {
	c := s.callerOf(ctx)
	switch m.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": negotiateProtocol(m.Params["protocolVersion"]),
			"capabilities": map[string]any{
				"resources": map[string]any{"subscribe": false, "listChanged": false},
				"tools":     map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{"name": s.serverName(), "version": "1"},
		}, nil
	case "notifications/initialized":
		return nil, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		tools := []any{}
		for _, t := range s.tools(schemaOnly, c.scopes) {
			tools = append(tools, t.wire())
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		return s.toolsCall(ctx, schemaOnly, c, m.Params)
	case "resources/list":
		return map[string]any{"resources": s.resources(c.scopes)}, nil
	case "resources/read":
		uri, _ := m.Params["uri"].(string)
		if uri == "" {
			return nil, rpcErr(protocol.InvalidParams, "Invalid params: uri is required")
		}
		return s.readResource(uri, c)
	case "prompts/list":
		return map[string]any{"prompts": []any{}}, nil
	case "prompts/get":
		return nil, rpcErr(protocol.InvalidParams, "Prompt not found")
	}
	return nil, rpcErr(protocol.MethodNotFound, "Method not found")
}

func (s *Server) serverName() string {
	if s.ServerName != "" {
		return s.ServerName
	}
	return "sp-api-go-mcp"
}

// toolResult is the answer of a tool call.
type toolResult struct {
	structured any
	text       any
	isError    bool
	message    string
}

func okResult(structured, text any) *toolResult {
	return &toolResult{structured: structured, text: text}
}

func errResult(message string) *toolResult { return &toolResult{isError: true, message: message} }

// wire is the MCP tools/call result. The text copy is compact JSON of the data:
// data to the model, never prose built from record contents.
func (r *toolResult) wire() map[string]any {
	if r.isError {
		return map[string]any{
			"isError": true,
			"content": []any{map[string]any{"type": "text", "text": r.message}},
		}
	}
	return map[string]any{
		"content":           []any{map[string]any{"type": "text", "text": compactJSON(r.text)}},
		"structuredContent": r.structured,
	}
}

func compactJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "null"
	}
	return strings.TrimRight(buf.String(), "\n")
}

func clip(text string, max int) string {
	r := []rune(text)
	if len(r) <= max {
		return text
	}
	return string(r[:max]) + "..."
}

func (s *Server) toolsCall(ctx context.Context, schemaOnly bool, c caller, params map[string]any) (any, error) {
	name, ok := params["name"].(string)
	if !ok || name == "" || len(name) > maxToolName {
		return nil, rpcErr(protocol.InvalidParams, "Invalid params: name is required")
	}
	var args map[string]any
	switch a := params["arguments"].(type) {
	case nil:
	case map[string]any:
		args = a
	default:
		return nil, rpcErr(protocol.InvalidParams, "Invalid params: arguments must be an object")
	}
	if args == nil {
		args = map[string]any{}
	}
	isWrite := strings.HasPrefix(name, "create_") || strings.HasPrefix(name, "update_") || strings.HasPrefix(name, "delete_") ||
		(!schemaOnly && attachmentTool(name) != nil && attachmentTool(name).writes)
	// A read that runs long is cut off; a write that is half done is not.
	callCtx := ctx
	if !isWrite {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, s.Settings.ToolTimeout)
		defer cancel()
	}
	res, err := s.callTool(callCtx, schemaOnly, c, name, args)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return errResult("The tool call timed out. Narrow the request and try again.").wire(), nil
		}
		return nil, err
	}
	wire := res.wire()
	if b, err := json.Marshal(wire); err != nil || len(b) > s.Settings.MaxResult {
		return errResult("The result is too large (limit " + strconv.Itoa(s.Settings.MaxResult) + " bytes). Narrow it with select, filters or a smaller limit.").wire(), nil
	}
	return wire, nil
}

func (s *Server) callTool(ctx context.Context, schemaOnly bool, c caller, name string, args map[string]any) (*toolResult, error) {
	if !c.scopes.allowsTool(name) {
		return nil, errNoTool
	}
	if name == grantedTenantsName {
		if schemaOnly || c.scopes == nil || c.scopes.Tenants == nil {
			return nil, errNoTool
		}
		if !s.requireScope(c, false) {
			return nil, errForbidden
		}
		return listGrantedTenants(c.scopes.Tenants), nil
	}
	if slices.Contains(schemaToolNames, name) {
		if !s.requireScope(c, false) {
			return nil, errForbidden
		}
		return s.callSchemaTool(name, args, schemaOnly, c.scopes), nil
	}
	if schemaOnly {
		return nil, errNoTool
	}
	if name == readPlanName {
		return s.callReadPlan(ctx, c, args)
	}
	ctx, c, args, terr := s.inTenant(ctx, c, args)
	if terr != nil {
		return nil, terr
	}
	if t := attachmentTool(name); t != nil {
		return s.callAttachmentTool(ctx, c, t, args)
	}
	return s.callDataTool(ctx, c, name, args)
}

// requireScope is the layer-1 scope check: the read or write scope of the key.
func (s *Server) requireScope(c caller, write bool) bool {
	if write {
		return s.Settings.CanWrite(c.scopes)
	}
	return s.Settings.CanRead(c.scopes)
}

// ownerScope is the own-records restriction of the caller on t, or nil.
func (s *Server) ownerScope(ctx context.Context, t *schema.TableSchema) (*crud.OwnerScope, error) {
	owner, restricted, err := s.Gate.OwnScope(ctx, access.RulesFor(t))
	if err != nil || !restricted {
		return nil, err
	}
	column := crud.OwnerColumn(t, s.OwnerColumns)
	if column == "" {
		return nil, nil
	}
	return &crud.OwnerScope{Table: t.Name(), Column: column, Owner: owner}, nil
}

// readGuard authorizes the read of a related table an include touches.
func (s *Server) readGuard(ctx context.Context, t *schema.TableSchema) (*crud.OwnerScope, error) {
	decision, err := s.Gate.Decide(ctx, access.RulesFor(t), access.View)
	if err != nil {
		return nil, err
	}
	switch decision {
	case access.Unauthenticated:
		return nil, errUnauthenticated
	case access.Forbidden:
		return nil, errForbidden
	}
	return s.ownerScope(ctx, t)
}

// decide runs the REST decision for action on t and maps it to the MCP errors.
func (s *Server) decide(ctx context.Context, t *schema.TableSchema, action access.Action) error {
	return s.decideRecord(ctx, t, action, false)
}

func (s *Server) decideRecord(ctx context.Context, t *schema.TableSchema, action access.Action, bounded bool) error {
	decision, err := s.Gate.Decide(ctx, access.RulesFor(t), action)
	if err != nil {
		if !bounded {
			slog.ErrorContext(ctx, "sp-api: mcp authorization failed", "error", err)
		}
		return rpcErr(protocol.InternalError, "Internal error")
	}
	switch decision {
	case access.Unauthenticated:
		return errUnauthenticated
	case access.Forbidden:
		return errForbidden
	}
	return nil
}

// crudCaller is the service caller of an authorized call on t: the tenant and
// actor of the request, own-records scoping and the include guard.
func (s *Server) crudCaller(ctx context.Context, c caller, t *schema.TableSchema) (crud.Caller, error) {
	own, err := s.ownerScope(ctx, t)
	if err != nil {
		return crud.Caller{}, err
	}
	return crud.Caller{TenantID: c.tenant, ActorID: c.actor, Own: own, ReadGuard: s.readGuard}, nil
}

// reservedTable says the name is a route group, not a table (a 404 over REST).
func (s *Server) reservedTable(name string) bool {
	return name == "mcp" || name == "docs" || name == s.RPCPrefix
}

func usableTableName(name string) bool {
	if name == "" || len(name) > 56 {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// nowUTC is the timestamp of the envelopes, on the application's clock.
func nowUTC(ctx context.Context) string {
	return date.Now(ctx).UTC().Format("2006-01-02T15:04:05Z")
}
