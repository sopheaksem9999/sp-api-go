package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
	"github.com/sopheaksem9999/sp-api-go/modules/mcp"
	"github.com/sopheaksem9999/sp-api-go/schema"
	"github.com/sopheaksem9999/sp-api-go/triggers"
)

const strongToken = "tok-ABCDEFGH12345678"

type grants struct{ perms map[string][]string } // user -> permissions

func (g grants) authorizer() access.Authorizer {
	return access.AuthorizerFunc(func(_ context.Context, p access.AuthenticatedPrincipal, c access.Check) (bool, error) {
		for _, held := range g.perms[p.ID()] {
			for _, want := range c.Permissions {
				if held == want {
					return true, nil
				}
			}
		}
		return false, nil
	})
}

// failingTrigger refuses the write after the row is stored (rolling it back).
type failingTrigger struct{ triggers.Base }

func (failingTrigger) AfterCreate(context.Context, triggers.TriggerContext, map[string]any) error {
	return errors.New("boom: select * from secrets")
}

// invoices is a table that needs permissions (not public).
func invoices() *schema.TableSchema {
	return schema.NewTable("invoices").PmsName("invoice").
		Column("number", schema.TypeText).Column("token", schema.TypeText).Hidden("token").
		Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).
		Required("number")
}

func newApp(t *testing.T, env map[string]string, perms map[string][]string) *laraveltest.Client {
	t.Helper()
	return newAppWith(t, env, perms)
}

// recordAccess is the host's record authorizer of the apps a test builds.
var recordAccess func(context.Context, attachments.RecordAccess) bool

func newAppWith(t *testing.T, env map[string]string, perms map[string][]string, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	vars := map[string]string{
		"SP_RECORD_MCP_ENABLED": "true", "SP_MCP_READ_ONLY": "false", "SP_MCP_MODE": "all",
		"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "false", "QUEUE_CONNECTION": "sync",
	}
	maps.Copy(vars, env)
	tables := append(testapp.Tables(), invoices())
	c := testapp.AutoConfigured(t, tables, func(r *spapi.Registry) {
		r.Authorizer(grants{perms}.authorizer())
		r.RecordTrigger("labels", failingTrigger{})
		if recordAccess != nil {
			r.AttachmentRecords(recordAccess)
		}
	}, append([]laraveltest.Option{laraveltest.Env(vars)}, with...)...)
	testapp.CreateTables(t, c)
	ctx := c.Context()
	conn := db.From(ctx)
	id := "integer primary key autoincrement"
	if conn.Dialect() == db.Postgres {
		id = "bigserial primary key"
	}
	if _, err := conn.Exec(ctx, "create table invoices (id "+id+", number text not null, token text, created_at timestamp, updated_at timestamp)"); err != nil {
		t.Fatal(err)
	}
	if vars["SP_LARAVEL_API_AUDIT_LOG_ENABLED"] == "true" {
		testapp.CreateAuditTable(t, c, false)
	}
	return c
}

func as(c *laraveltest.Client, user string) *laraveltest.Client {
	return c.WithContext(func(ctx context.Context) context.Context { return crud.WithActor(ctx, user) })
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Result  map[string]any  `json:"result"`
	Error   *rpcError       `json:"error"`
	Raw     json.RawMessage `json:"-"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func rpc(t *testing.T, c *laraveltest.Client, path, method string, params any) (*rpcResponse, *webtest.Response) {
	t.Helper()
	res := c.PostJSON(path, map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": params})
	var out rpcResponse
	if err := json.Unmarshal([]byte(res.Body), &out); err != nil {
		t.Fatalf("%s %s: not JSON-RPC (HTTP %d): %.300s", path, method, res.Status, res.Body)
	}
	if out.JSONRPC != "2.0" {
		t.Fatalf("%s %s: not a JSON-RPC 2.0 answer (HTTP %d): %.300s", path, method, res.Status, res.Body)
	}
	return &out, res
}

func call(t *testing.T, c *laraveltest.Client, tool string, args any) *rpcResponse {
	t.Helper()
	out, _ := rpc(t, c, "/api/v1/mcp", "tools/call", map[string]any{"name": tool, "arguments": args})
	return out
}

func structured(t *testing.T, r *rpcResponse) map[string]any {
	t.Helper()
	if r.Error != nil || r.Result == nil {
		t.Fatalf("want a result, got %+v", r)
	}
	if r.Result["isError"] == true {
		t.Fatalf("want success, got isError: %v", r.Result["content"])
	}
	sc, _ := r.Result["structuredContent"].(map[string]any)
	return sc
}

func isErrorText(t *testing.T, r *rpcResponse) string {
	t.Helper()
	if r.Error != nil || r.Result == nil || r.Result["isError"] != true {
		t.Fatalf("want an isError result, got %+v", r)
	}
	return r.Result["content"].([]any)[0].(map[string]any)["text"].(string)
}

func wantCode(t *testing.T, r *rpcResponse, code int) {
	t.Helper()
	if r.Error == nil || r.Error.Code != code {
		t.Fatalf("want JSON-RPC error %d, got %+v / %v", code, r.Error, r.Result)
	}
}

func TestMCPEndpointsAreNotFoundUntilEnabled(t *testing.T) {
	c := newApp(t, map[string]string{"SP_RECORD_MCP_ENABLED": "false"}, nil)
	for _, path := range []string{"/api/v1/mcp", "/api/v1/mcp/message", "/api/v1/mcp/schema"} {
		as(c, "1").PostJSON(path, map[string]any{}).AssertNotFound().AssertJSONPath("error_code", float64(10009))
	}
	as(c, "1").Get("/api/v1/mcp/sse").AssertNotFound()
}

func TestSSEIsMethodNotAllowedWithAllowPost(t *testing.T) {
	c := newApp(t, nil, nil)
	as(c, "1").Get("/api/v1/mcp/sse").AssertMethodNotAllowed().AssertHeader("Allow", "POST")
	// Reserved prefix, wrong method: a JSON envelope, never "Dynamic Table [mcp] not found".
	as(c, "1").Get("/api/v1/mcp").AssertMethodNotAllowed().AssertHeader("Allow", "POST").AssertJSONPath("success", false)
	as(c, "1").Get("/api/v1/mcp/message").AssertMethodNotAllowed().AssertHeader("Allow", "POST")
}

func TestInitializeToolsListAndPing(t *testing.T) {
	c := as(newApp(t, nil, nil), "1")
	init, _ := rpc(t, c, "/api/v1/mcp", "initialize", map[string]any{"protocolVersion": "2024-11-05"})
	if init.Result["protocolVersion"] != "2024-11-05" || init.Result["serverInfo"].(map[string]any)["name"] == "" {
		t.Fatalf("%v", init.Result)
	}
	ping, _ := rpc(t, c, "/api/v1/mcp/message", "ping", nil)
	if ping.Error != nil || len(ping.Result) != 0 {
		t.Fatalf("%+v", ping)
	}
	list, _ := rpc(t, c, "/api/v1/mcp", "tools/list", nil)
	names := map[string]bool{}
	for _, tool := range list.Result["tools"].([]any) {
		names[tool.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"sp_api_list_endpoints", "list_accounts", "read_accounts", "create_accounts", "update_accounts", "delete_accounts"} {
		if !names[want] {
			t.Errorf("tools/list lacks %s", want)
		}
	}
	for _, reserved := range []string{"list_mcp", "list_docs", "list_rpc", "list_sp_audit_logs"} {
		if names[reserved] {
			t.Errorf("tools/list has %s", reserved)
		}
	}
	for name := range names {
		if strings.HasPrefix(name, "attachment_") {
			t.Errorf("attachment tools are off by default, saw %s", name)
		}
	}
}

func TestProtocolErrors(t *testing.T) {
	c := as(newApp(t, nil, nil), "1")
	post := func(body string) *webtest.Response {
		return c.PostBody("/api/v1/mcp", "application/json", []byte(body))
	}
	parse := func(res *webtest.Response) *rpcResponse {
		var out rpcResponse
		if err := json.Unmarshal([]byte(res.Body), &out); err != nil {
			t.Fatalf("not JSON-RPC: %v: %s", err, res.Body)
		}
		return &out
	}
	res := post(`{not json`)
	wantCode(t, parse(res), -32700)
	if res.Status != 400 {
		t.Errorf("parse error status = %d", res.Status)
	}
	wantCode(t, parse(post(`{"jsonrpc":"1.0","id":1,"method":"ping"}`)), -32600)
	wantCode(t, parse(post(`[]`)), -32600)
	wantCode(t, parse(post(`{"jsonrpc":"2.0","id":1,"method":"nope/nope"}`)), -32601)
	// A notification gets no answer; a tools/call sent as one must not run.
	n := post(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"create_tags","arguments":{"payload":{"label":"x"}}}}`)
	if n.Status != 202 || n.Body != "" {
		t.Errorf("notification answered: %d %q", n.Status, n.Body)
	}
	as(c, "1").AssertDatabaseMissing("tags", map[string]any{"label": "x"})
	// A batch answers in order and drops notifications.
	b := post(`[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":"b","method":"ping"}]`)
	var batch []rpcResponse
	if err := json.Unmarshal([]byte(b.Body), &batch); err != nil || len(batch) != 2 || batch[1].ID != "b" {
		t.Fatalf("batch: %v %s", err, b.Body)
	}
	// Not JSON content type.
	if r := c.PostBody("/api/v1/mcp", "text/plain", []byte(`{}`)); r.Status != 415 {
		t.Errorf("content type: %d", r.Status)
	}
}

func TestDataServerNeedsACaller(t *testing.T) {
	c := newApp(t, nil, nil)
	res := c.PostJSON("/api/v1/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	res.AssertUnauthorized()
	var out rpcResponse
	if err := json.Unmarshal([]byte(res.Body), &out); err != nil || out.Error == nil || out.Error.Code != -32001 {
		t.Fatalf("%v %s", err, res.Body)
	}
}

func TestDataToolsRunThroughTheRESTPipeline(t *testing.T) {
	c := newApp(t, nil, map[string][]string{"1": {"view:invoice", "create:invoice"}, "2": {"view:invoice", "create:invoice", "update:invoice", "delete:invoice"}})
	reader := as(c, "1")

	// No update/delete permission: Forbidden (-32002), the same decision REST makes.
	wantCode(t, call(t, reader, "update_invoices", map[string]any{"id": 1, "payload": map[string]any{"number": "x"}}), -32002)
	wantCode(t, call(t, as(c, "99"), "list_invoices", map[string]any{}), -32002)

	created := structured(t, call(t, reader, "create_invoices", map[string]any{"payload": map[string]any{"number": "INV-1", "token": "s3cret"}}))
	env := created["response"].(map[string]any)
	data := env["data"].(map[string]any)
	if env["success"] != true || data["number"] != "INV-1" {
		t.Fatalf("%v", created)
	}
	if _, leaked := data["token"]; leaked {
		t.Fatalf("hidden column leaked: %v", data)
	}
	id := data["id"]

	list := structured(t, call(t, reader, "list_invoices", map[string]any{"queryParams": map[string]any{"limit": 5}}))
	rows := list["response"].(map[string]any)["data"].([]any)
	if len(rows) != 1 || strings.Contains(mustJSON(list), "s3cret") {
		t.Fatalf("%v", list)
	}
	one := structured(t, call(t, reader, "read_invoices", map[string]any{"id": id}))
	if one["response"].(map[string]any)["data"].(map[string]any)["number"] != "INV-1" {
		t.Fatalf("%v", one)
	}
	// Unknown argument names are refused by name; identity is never an argument.
	if text := isErrorText(t, call(t, reader, "read_invoices", map[string]any{"id": id, "user_id": 9})); !strings.Contains(text, "Unknown argument") {
		t.Errorf("%q", text)
	}

	writer := as(c, "2")
	upd := structured(t, call(t, writer, "update_invoices", map[string]any{"id": id, "payload": map[string]any{"number": "INV-2"}}))
	if upd["response"].(map[string]any)["data"].(map[string]any)["number"] != "INV-2" {
		t.Fatalf("%v", upd)
	}
	structured(t, call(t, writer, "delete_invoices", map[string]any{"id": id}))
	c.AssertDatabaseCount("invoices", 0)
	// A missing record is a tool error, not a JSON-RPC error.
	if text := isErrorText(t, call(t, writer, "read_invoices", map[string]any{"id": id})); !strings.Contains(text, "404") {
		t.Errorf("%q", text)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestReadOnlyModeAndExposureHideTools(t *testing.T) {
	c := as(newApp(t, map[string]string{"SP_MCP_READ_ONLY": "true"}, nil), "1")
	list, _ := rpc(t, c, "/api/v1/mcp", "tools/list", nil)
	for _, tool := range list.Result["tools"].([]any) {
		name := tool.(map[string]any)["name"].(string)
		if strings.HasPrefix(name, "create_") || strings.HasPrefix(name, "update_") || strings.HasPrefix(name, "delete_") {
			t.Errorf("read-only mode lists %s", name)
		}
	}
	wantCode(t, call(t, c, "create_tags", map[string]any{"payload": map[string]any{"label": "x"}}), -32601)
	c.AssertDatabaseCount("tags", 0)

}

// Its own test: on PostgreSQL two apps of one test share a database and the
// second one's DDL waits for the first one's transaction.
func TestAllowlistModeHidesTablesThatDidNotOptIn(t *testing.T) {
	c2 := as(newApp(t, map[string]string{"SP_MCP_MODE": "allowlist"}, nil), "1")
	wantCode(t, call(t, c2, "list_tags", map[string]any{}), -32601)
}

func TestAllowlistOptInAndMCPActions(t *testing.T) {
	vars := map[string]string{"SP_RECORD_MCP_ENABLED": "true", "SP_MCP_READ_ONLY": "false", "SP_MCP_MODE": "allowlist", "QUEUE_CONNECTION": "sync"}
	tags := schema.NewTable("tags").Public().Column("label", schema.TypeText).Required("label").MCP(true).MCPActions("list", "create")
	c := testapp.AutoConfigured(t, []*schema.TableSchema{tags}, nil, laraveltest.Env(vars))
	testapp.CreateTables(t, c)
	c = as(c, "1")
	structured(t, call(t, c, "list_tags", map[string]any{}))
	structured(t, call(t, c, "create_tags", map[string]any{"payload": map[string]any{"label": "a"}}))
	wantCode(t, call(t, c, "read_tags", map[string]any{"id": 1}), -32601)
	wantCode(t, call(t, c, "delete_tags", map[string]any{"id": 1}), -32601)
}

func TestTheTenantIsTheCallersNeverAnArgument(t *testing.T) {
	c := newApp(t, map[string]string{"SP_ENABLE_TENANT_ID": "true"}, nil)
	ctx := c.Context()
	if _, err := db.From(ctx).Exec(ctx, `insert into notes (tenant_id, body) values (1, 'mine'), (2, 'theirs')`); err != nil {
		t.Fatal(err)
	}
	// No tenant: the data server refuses, as JSON-RPC rather than an envelope.
	wantCode(t, call(t, as(c, "1"), "list_notes", map[string]any{}), -32001)
	mine := as(c, "1").WithHeader("X-Tenant-ID", "1")
	list := structured(t, call(t, mine, "list_notes", map[string]any{}))
	rows := list["response"].(map[string]any)["data"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["body"] != "mine" {
		t.Fatalf("%v", rows)
	}
	// tenantId may only restate the caller's tenant.
	wantCode(t, call(t, mine, "list_notes", map[string]any{"tenantId": "2"}), -32001)
	structured(t, call(t, mine, "list_notes", map[string]any{"tenantId": "1"}))
}

func TestWritesFireSideEffectsOnlyAfterCommit(t *testing.T) {
	c := as(newApp(t, map[string]string{"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "true"}, nil), "1")
	structured(t, call(t, c, "create_tags", map[string]any{"payload": map[string]any{"label": "ok"}}))
	c.AssertDatabaseCount("sp_audit_logs", 1)
	// The trigger on labels fails after the insert: the write rolls back, nothing
	// is audited, and the answer says nothing about the cause.
	text := isErrorText(t, call(t, c, "create_labels", map[string]any{"payload": map[string]any{"name": "x"}}))
	if strings.Contains(text, "secrets") || strings.Contains(text, "boom") || strings.Contains(strings.ToLower(text), "select") {
		t.Errorf("leaks the cause: %q", text)
	}
	c.AssertDatabaseCount("labels", 0)
	c.AssertDatabaseCount("sp_audit_logs", 1)
}

func TestServerErrorsNeverLeakDatabaseDetails(t *testing.T) {
	c := newApp(t, nil, nil)
	ctx := c.Context()
	if _, err := db.From(ctx).Exec(ctx, `drop table tags`); err != nil {
		t.Fatal(err)
	}
	text := isErrorText(t, call(t, as(c, "1"), "list_tags", map[string]any{}))
	for _, leak := range []string{"tags", "no such table", "relation", "SELECT", "select", "sqlite", "pq:"} {
		if strings.Contains(text, leak) {
			t.Errorf("leaks %q: %q", leak, text)
		}
	}
}

func TestOnlyAllowedOriginsMayCall(t *testing.T) {
	c := as(newApp(t, map[string]string{"SP_MCP_ALLOWED_ORIGINS": "https://app.example.com, https://other.example.com/"}, nil), "1")
	body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}
	// No Origin header (a server-side client): allowed.
	c.PostJSON("/api/v1/mcp", body).AssertOK()
	c.WithHeader("Origin", "https://app.example.com").PostJSON("/api/v1/mcp", body).AssertOK()
	c.WithHeader("Origin", "https://other.example.com").PostJSON("/api/v1/mcp", body).AssertOK()
	bad := c.WithHeader("Origin", "https://evil.example.com").PostJSON("/api/v1/mcp", body)
	bad.AssertForbidden()
	if strings.Contains(bad.Body, "evil.example.com") {
		t.Errorf("echoes the origin: %s", bad.Body)
	}
	c.WithHeader("Origin", "null").PostJSON("/api/v1/mcp", body).AssertForbidden()
	c.WithHeader("Origin", "https://app.example.com.evil.com").PostJSON("/api/v1/mcp/message", body).AssertForbidden()
}

func TestRateLimitIsAJSONRPCErrorNotTheRESTEnvelope(t *testing.T) {
	c := newApp(t, map[string]string{"SP_MCP_RATE_LIMIT_PER_MINUTE": "2"}, nil)
	limited := mcp.Principal{RateLimitKey: "key-1", Scopes: []string{"mcp:read", "mcp:write"}}
	k := c.WithContext(func(ctx context.Context) context.Context { return mcp.WithPrincipal(crud.WithActor(ctx, "1"), limited) })
	body := map[string]any{"jsonrpc": "2.0", "id": 9, "method": "ping"}
	k.PostJSON("/api/v1/mcp", body).AssertOK()
	k.PostJSON("/api/v1/mcp/message", body).AssertOK()
	for _, path := range []string{"/api/v1/mcp", "/api/v1/mcp/message"} {
		res := k.PostJSON(path, body)
		res.AssertStatus(429)
		var out rpcResponse
		if err := json.Unmarshal([]byte(res.Body), &out); err != nil || out.Error == nil || out.Error.Code != -32000 || out.JSONRPC != "2.0" {
			t.Fatalf("%s: want JSON-RPC -32000, got %v / %s", path, err, res.Body)
		}
		if strings.Contains(res.Body, "error_code") || strings.Contains(res.Body, `"success"`) {
			t.Errorf("%s: rendered as the REST envelope: %s", path, res.Body)
		}
		if res.Header.Get("Retry-After") == "" {
			t.Errorf("%s: no Retry-After", path)
		}
		if res.Cause != nil {
			t.Errorf("%s: went through the error pipeline: %v", path, res.Cause)
		}
	}
	// Another key is not limited.
	other := c.WithContext(func(ctx context.Context) context.Context {
		return mcp.WithPrincipal(crud.WithActor(ctx, "1"), mcp.Principal{RateLimitKey: "key-2"})
	})
	other.PostJSON("/api/v1/mcp", body).AssertOK()
}

func TestRateLimitRendersOnTheSchemaEndpointToo(t *testing.T) {
	// The package's Errors.Render must leave a JSON-RPC 429 alone on every MCP
	// route, the schema route included.
	c := newApp(t, map[string]string{"SP_API_MCP_ENABLED": "true", "SP_API_MCP_TOKEN": strongToken, "SP_MCP_SCHEMA_FAILURE_LIMIT": "2"}, nil)
	bad := c.WithHeader("Authorization", "Bearer wrong-token-0000000")
	body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}
	bad.PostJSON("/api/v1/mcp/schema", body).AssertUnauthorized()
	bad.PostJSON("/api/v1/mcp/schema", body).AssertUnauthorized()
	res := bad.PostJSON("/api/v1/mcp/schema", body)
	res.AssertStatus(429)
	var out rpcResponse
	if err := json.Unmarshal([]byte(res.Body), &out); err != nil || out.Error == nil || out.Error.Code != -32000 {
		t.Fatalf("%v %s", err, res.Body)
	}
	if res.Header.Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	// Even the right token is locked out while the failures stand.
	c.WithHeader("Authorization", "Bearer "+strongToken).PostJSON("/api/v1/mcp/schema", body).AssertStatus(429)
}

func schemaApp(t *testing.T, extra map[string]string) *laraveltest.Client {
	vars := map[string]string{"SP_API_MCP_ENABLED": "true", "SP_API_MCP_TOKEN": strongToken}
	maps.Copy(vars, extra)
	return newApp(t, vars, nil).WithHeader("Authorization", "Bearer "+strongToken)
}

func TestSchemaEndpointTokenGate(t *testing.T) {
	c := newApp(t, map[string]string{"SP_API_MCP_ENABLED": "true", "SP_API_MCP_TOKEN": strongToken}, nil)
	body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}
	for name, header := range map[string]string{"none": "", "wrong": "Bearer " + strongToken + "x", "basic": "Basic " + strongToken, "empty": "Bearer "} {
		cl := c
		if header != "" {
			cl = c.WithHeader("Authorization", header)
		}
		res := cl.PostJSON("/api/v1/mcp/schema", body)
		res.AssertUnauthorized()
		var out rpcResponse
		if err := json.Unmarshal([]byte(res.Body), &out); err != nil || out.Error == nil || out.Error.Code != -32001 {
			t.Errorf("%s: %v %s", name, err, res.Body)
		}
	}
	// The token is never accepted from the query string.
	c.PostJSON("/api/v1/mcp/schema?token="+strongToken, body).AssertUnauthorized()
	// A caller session is not the schema token: no principal is needed or used.
	list, _ := rpc(t, c.WithHeader("Authorization", "Bearer "+strongToken), "/api/v1/mcp/schema", "tools/list", nil)
	names := map[string]bool{}
	for _, tool := range list.Result["tools"].([]any) {
		names[tool.(map[string]any)["name"].(string)] = true
	}
	if len(names) != 4 || !names["sp_api_list_endpoints"] || !names["sp_api_get_endpoint"] || !names["sp_api_list_permissions"] || !names["sp_api_get_api_guidance"] {
		t.Fatalf("schema server tools = %v", names)
	}
	// No data tool is reachable here.
	wantCode(t, call2(t, c.WithHeader("Authorization", "Bearer "+strongToken), "/api/v1/mcp/schema", "list_tags", map[string]any{}), -32601)
}

func call2(t *testing.T, c *laraveltest.Client, path, tool string, args any) *rpcResponse {
	out, _ := rpc(t, c, path, "tools/call", map[string]any{"name": tool, "arguments": args})
	return out
}

func TestWeakSchemaTokenStopsStartup(t *testing.T) {
	for name, token := range map[string]string{"short": "short-token", "repeated": strings.Repeat("a", 32), "two-chars": strings.Repeat("ab", 20)} {
		_, err := laravel.New(laravel.Options{Packages: []laravel.Package{spapi.New()}, Env: config.NewEnv(map[string]string{"SP_API_MCP_ENABLED": "true", "SP_API_MCP_TOKEN": token})})
		if err == nil || !strings.Contains(err.Error(), "SP_API_MCP_TOKEN") {
			t.Errorf("%s: want a startup error naming SP_API_MCP_TOKEN, got %v", name, err)
		}
	}
}

func TestSchemaToolsDescribeTheAPIWithoutHiddenColumns(t *testing.T) {
	c := schemaApp(t, nil)
	list, _ := rpc(t, c, "/api/v1/mcp/schema", "tools/call", map[string]any{"name": "sp_api_list_endpoints", "arguments": map[string]any{"search": "account"}})
	eps := structured(t, list)["endpoints"].([]any)
	if len(eps) == 0 {
		t.Fatalf("no endpoints for accounts: %v", list.Result)
	}
	for _, e := range eps {
		if !strings.Contains(e.(map[string]any)["table"].(string), "account") {
			t.Errorf("search leaked %v", e)
		}
	}
	ep, _ := rpc(t, c, "/api/v1/mcp/schema", "tools/call", map[string]any{"name": "sp_api_get_endpoint", "arguments": map[string]any{"endpoint": "accounts"}})
	got := structured(t, ep)
	if strings.Contains(mustJSON(got), `"secret"`) {
		t.Errorf("a hidden column is described: %s", mustJSON(got))
	}
	if got["primaryKey"] != "id" || got["fields"] == nil || got["includes"] == nil {
		t.Errorf("%v", got)
	}
	missing, _ := rpc(t, c, "/api/v1/mcp/schema", "tools/call", map[string]any{"name": "sp_api_get_endpoint", "arguments": map[string]any{"endpoint": "nope"}})
	if isErrorText(t, missing) != "Endpoint not found" {
		t.Errorf("%v", missing)
	}
	perms, _ := rpc(t, c, "/api/v1/mcp/schema", "tools/call", map[string]any{"name": "sp_api_list_permissions", "arguments": map[string]any{}})
	if structured(t, perms)["permissions"] == nil {
		t.Errorf("%v", perms.Result)
	}
	guide, _ := rpc(t, c, "/api/v1/mcp/schema", "tools/call", map[string]any{"name": "sp_api_get_api_guidance", "arguments": map[string]any{}})
	structured(t, guide)
}

func TestResourcesExposeTableSchemas(t *testing.T) {
	c := as(newApp(t, nil, nil), "1")
	list, _ := rpc(t, c, "/api/v1/mcp", "resources/list", nil)
	found := false
	for _, r := range list.Result["resources"].([]any) {
		if r.(map[string]any)["uri"] == "schema://accounts" {
			found = true
		}
	}
	if !found {
		t.Fatalf("%v", list.Result)
	}
	read, _ := rpc(t, c, "/api/v1/mcp", "resources/read", map[string]any{"uri": "schema://accounts"})
	text := read.Result["contents"].([]any)[0].(map[string]any)["text"].(string)
	if strings.Contains(text, "secret") {
		t.Errorf("hidden column in the resource: %s", text)
	}
}

// Boot validation of the attachment settings (sp-api-rust tests/mcp_attachments_boot.rs).
func bootError(t *testing.T, env map[string]string) error {
	t.Helper()
	_, err := laravel.New(laravel.Options{Packages: []laravel.Package{spapi.New()}, Env: config.NewEnv(env)})
	return err
}

func TestAttachmentSettingsAreValidatedAtBoot(t *testing.T) {
	if err := bootError(t, map[string]string{"SP_MCP_ATTACHMENTS": "true", "APP_KEY": vectorKey}); err != nil {
		t.Fatalf("defaults must boot: %v", err)
	}
	if err := bootError(t, map[string]string{"SP_MCP_ATTACHMENTS": "false", "SP_ATTACHMENTS_ENABLED": "false", "SP_MCP_ATTACHMENTS_MAX_INLINE_READ_BYTES": "1"}); err != nil {
		t.Fatalf("flag off ignores the settings: %v", err)
	}
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"no module":   {map[string]string{"SP_MCP_ATTACHMENTS": "true", "SP_ATTACHMENTS_ENABLED": "false"}, "SP_MCP_ATTACHMENTS is true, but the attachments module is disabled"},
		"read low":    {map[string]string{"SP_MCP_ATTACHMENTS": "true", "SP_MCP_ATTACHMENTS_MAX_INLINE_READ_BYTES": "1023"}, "SP_MCP_ATTACHMENTS_MAX_INLINE_READ_BYTES"},
		"upload high": {map[string]string{"SP_MCP_ATTACHMENTS": "true", "SP_MCP_ATTACHMENTS_MAX_INLINE_UPLOAD_BYTES": "10485761"}, "SP_MCP_ATTACHMENTS_MAX_INLINE_UPLOAD_BYTES"},
	} {
		env := map[string]string{"APP_KEY": vectorKey}
		maps.Copy(env, tc.env)
		if err := bootError(t, env); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want an error containing %q, got %v", name, tc.want, err)
		}
	}
}

// The framework reads a blank variable as unset (the default applies), so an
// empty scope cannot come from the environment; Validate still refuses one set
// in code.
func TestEmptyAttachmentScopesAreRefused(t *testing.T) {
	good := mcp.ReadSettings(config.NewEnv(map[string]string{"SP_MCP_ATTACHMENTS": "true"}))
	if err := good.Validate(10<<20, true); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*mcp.Settings){
		"attachment read":  func(s *mcp.Settings) { s.Attachments.ReadScope = " " },
		"attachment write": func(s *mcp.Settings) { s.Attachments.WriteScope = "" },
	} {
		s := good
		mutate(&s)
		if err := s.Validate(10<<20, true); err == nil || !strings.Contains(err.Error(), "must not be empty") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAttachmentToolsAreOffByDefault(t *testing.T) {
	c := as(newApp(t, nil, nil), "1")
	list, _ := rpc(t, c, "/api/v1/mcp", "tools/list", nil)
	for _, tool := range list.Result["tools"].([]any) {
		if strings.HasPrefix(tool.(map[string]any)["name"].(string), "attachment_") {
			t.Errorf("registered with the flag off: %v", tool)
		}
	}
	wantCode(t, call(t, c, "attachment_list", map[string]any{}), -32601)
}

func TestAttachmentToolsListWhenEnabled(t *testing.T) {
	c := as(newApp(t, map[string]string{"SP_MCP_ATTACHMENTS": "true", "APP_KEY": vectorKey}, nil), "1")
	list, _ := rpc(t, c, "/api/v1/mcp", "tools/list", nil)
	got := map[string]map[string]any{}
	for _, tool := range list.Result["tools"].([]any) {
		m := tool.(map[string]any)
		got[m["name"].(string)] = m
	}
	for _, name := range []string{"attachment_list", "attachment_get", "attachment_read", "attachment_upload", "attachment_create_upload_url", "attachment_complete_upload", "attachment_folder_list", "attachment_folder_create", "attachment_move", "attachment_delete"} {
		tool, ok := got[name]
		if !ok {
			t.Fatalf("missing %s", name)
		}
		ro := tool["annotations"].(map[string]any)["readOnlyHint"]
		wantRO := name == "attachment_list" || name == "attachment_get" || name == "attachment_read" || name == "attachment_folder_list"
		if ro != wantRO {
			t.Errorf("%s readOnlyHint = %v", name, ro)
		}
	}
}

// stdio: `sp-api:mcp` reads one JSON-RPC message per line and answers on stdout.
func stdioApp(t *testing.T, input string, env map[string]string) *laraveltest.Client {
	t.Helper()
	vars := map[string]string{"SP_RECORD_MCP_ENABLED": "true", "SP_MCP_READ_ONLY": "false", "SP_MCP_MODE": "all", "SP_LARAVEL_API_AUDIT_LOG_ENABLED": "false"}
	maps.Copy(vars, env)
	tables := testapp.Tables()
	c := testapp.AutoConfigured(t, tables, func(r *spapi.Registry) {
		r.Authorizer(access.AllowAll)
		r.MCPStdin(strings.NewReader(input))
	}, laraveltest.Env(vars))
	testapp.CreateTables(t, c)
	return c
}

func TestStdioServesLinesAndWritesToStdout(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		``,
		`{broken`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"create_tags","arguments":{"payload":{"label":"from-stdio"}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_tags","arguments":{}}}`,
	}, "\n") + "\n"
	c := stdioApp(t, input, nil)
	res := c.Command("sp-api:mcp --principal 5").AssertSuccessful()
	lines := strings.Split(strings.TrimRight(res.Stdout, "\n"), "\n")
	if len(lines) != 4 { // initialize, parse error, create, list (the notification gets none)
		t.Fatalf("%d lines: %q", len(lines), res.Stdout)
	}
	var parse rpcResponse
	_ = json.Unmarshal([]byte(lines[1]), &parse)
	wantCode(t, &parse, -32700)
	var list rpcResponse
	_ = json.Unmarshal([]byte(lines[3]), &list)
	rows := structured(t, &list)["response"].(map[string]any)["data"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["label"] != "from-stdio" {
		t.Fatalf("%v", rows)
	}
	c.AssertDatabaseHas("tags", map[string]any{"label": "from-stdio"})
	for _, l := range lines {
		if !json.Valid([]byte(l)) {
			t.Errorf("a line of stdout is not JSON-RPC (diagnostics belong on stderr): %q", l)
		}
	}
}

func TestStdioNeedsAnExplicitPrincipalAndTheFlag(t *testing.T) {
	c := stdioApp(t, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n", nil)
	r := c.Command("sp-api:mcp").AssertExitCode(1)
	if r.Stdout != "" || !strings.Contains(r.Stderr, "--principal") {
		t.Errorf("want nothing on stdout and --principal on stderr, got %q / %q", r.Stdout, r.Stderr)
	}
	c.Command("sp-api:mcp --principal 'a b'").AssertExitCode(1)
}

func TestStdioRefusesWhenTheDataServerIsOff(t *testing.T) {
	off := stdioApp(t, "", map[string]string{"SP_RECORD_MCP_ENABLED": "false"})
	off.Command("sp-api:mcp --principal 1").AssertExitCode(1)
}

func TestStdioSchemaOnlyNeedsNoPrincipal(t *testing.T) {
	// --schema-only needs neither a principal nor a tenant, but the schema flag.
	schemaOn := stdioApp(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n", map[string]string{"SP_API_MCP_ENABLED": "true"})
	res := schemaOn.Command("sp-api:mcp --schema-only").AssertSuccessful()
	if strings.Contains(res.Stdout, "list_tags") || !strings.Contains(res.Stdout, "sp_api_list_endpoints") {
		t.Errorf("%s", res.Stdout)
	}
}

var _ = io.EOF
var _ = envelope.Success

func TestReadPlanUsesGeneratedReadPermissions(t *testing.T) {
	c := newApp(t, map[string]string{
		"SP_MCP_READ_PLAN_ENABLED":   "true",
		"SP_MCP_READ_PLAN_ALLOWLIST": "list_invoices,read_invoices",
	}, map[string][]string{"operator": {"view:invoice", "create:invoice"}})
	caller := as(c, "operator")
	created := structured(t, call(t, caller, "create_invoices", map[string]any{"payload": map[string]any{"number": "example", "token": "hidden"}}))
	if created["response"] == nil {
		t.Fatal("invoice was not created")
	}
	var plan map[string]any
	if err := json.Unmarshal([]byte(`{"version":1,"steps":[
		{"id":"list","tool":"list_invoices","arguments":{"queryParams":{"select":"id"}}},
		{"id":"read","tool":"read_invoices","bindings":[{"target":["id"],"step":"list","path":[0,"id"]}]}
	],"output":{"step":"read","op":"value"}}`), &plan); err != nil {
		t.Fatal(err)
	}
	result := structured(t, call(t, caller, "sp_api_run_plan", plan))
	record, ok := result["value"].(map[string]any)
	if !ok || record["number"] != "example" || record["token"] != nil {
		t.Fatalf("unexpected plan result: %v", result)
	}
	refused := call(t, as(c, "someone-else"), "sp_api_run_plan", plan)
	if message := isErrorText(t, refused); !strings.Contains(message, `"code":"read_failed"`) {
		t.Fatal(message)
	}
}

func TestReadPlanStdioAndSchemaDiscovery(t *testing.T) {
	env := map[string]string{
		"SP_MCP_READ_PLAN_ENABLED":   "true",
		"SP_MCP_READ_PLAN_ALLOWLIST": "list_tags",
		"SP_API_MCP_ENABLED":         "true",
		"SP_API_MCP_TOKEN":           strongToken,
	}
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"sp_api_run_plan","arguments":{"version":1,"steps":[{"id":"tag","tool":"list_tags","arguments":{"queryParams":{}}}],"output":{"step":"tag","op":"count"}}}}` + "\n"
	t.Run("data", func(t *testing.T) {
		out := stdioApp(t, input, env).Command("sp-api:mcp --principal 5").AssertSuccessful()
		var result rpcResponse
		if err := json.Unmarshal([]byte(out.Stdout), &result); err != nil {
			t.Fatal(err)
		}
		if got := structured(t, &result)["value"]; got != float64(0) {
			t.Fatalf("got %v", got)
		}
	})
	// Each subtest rolls back its fixture transaction before the next one
	// attempts to create the same tables on the shared PostgreSQL database.
	t.Run("schema only", func(t *testing.T) {
		out := stdioApp(t, input, env).Command("sp-api:mcp --schema-only").AssertSuccessful()
		var result rpcResponse
		if err := json.Unmarshal([]byte(out.Stdout), &result); err != nil {
			t.Fatal(err)
		}
		wantCode(t, &result, -32601)
	})
}

func TestReadPlanBatchRateChargesTwoReads(t *testing.T) {
	app := newApp(t, map[string]string{
		"SP_MCP_READ_PLAN_ENABLED":     "true",
		"SP_MCP_READ_PLAN_ALLOWLIST":   "list_tags",
		"SP_MCP_RATE_LIMIT_PER_MINUTE": "3",
	}, nil)
	c := app.WithContext(func(ctx context.Context) context.Context {
		return mcp.WithPrincipal(crud.WithActor(ctx, "operator"), mcp.Principal{Scopes: []string{"mcp:read"}, RateLimitKey: "plan-batch"})
	})
	body := `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"sp_api_run_plan","arguments":{"version":1,"steps":[{"id":"first","tool":"list_tags"},{"id":"second","tool":"list_tags"}],"output":{"step":"second","op":"count"}}}}]`
	reply := c.PostJSON("/api/v1/mcp", json.RawMessage(body))
	var batch []rpcResponse
	if err := json.Unmarshal([]byte(reply.Body), &batch); err != nil || len(batch) != 2 {
		t.Fatalf("%v %s", err, reply.Body)
	}
	if structured(t, &batch[1])["value"] != float64(0) {
		t.Fatal(reply.Body)
	}
	_, res := rpc(t, c, "/api/v1/mcp", "ping", nil)
	if res.Status != 429 {
		t.Fatalf("expected exhausted rate budget, got %d", res.Status)
	}
}

// TestReadPlanProtocolBenchmark uses synthetic rows, never a live connection.
func TestReadPlanProtocolBenchmark(t *testing.T) {
	if os.Getenv("SP_TEST_READ_PLAN_BENCHMARK") != "1" {
		t.Skip("set SP_TEST_READ_PLAN_BENCHMARK=1 and run with -v")
	}
	c := as(newApp(t, map[string]string{
		"SP_MCP_READ_PLAN_ENABLED": "true", "SP_MCP_READ_PLAN_ALLOWLIST": "list_invoices,read_invoices",
	}, map[string][]string{"operator": {"view:invoice", "create:invoice"}}), "operator")
	structured(t, call(t, c, "create_invoices", map[string]any{"payload": map[string]any{"number": "sample"}}))
	plan := json.RawMessage(`{"version":1,"steps":[
		{"id":"ids","tool":"list_invoices","arguments":{"queryParams":{"select":"id"}}},
		{"id":"selected","tool":"read_invoices","arguments":{"queryParams":{"select":"number"}},"bindings":[
		  {"target":["id"],"step":"ids","path":[0,"id"]}
		]}],"output":{"step":"selected","op":"value","path":["number"]}}`)
	for _, mode := range []string{"default", "projected", "plan"} {
		for iteration := 0; iteration < 21; iteration++ {
			start := time.Now()
			requests, text := []string{}, []string{}
			send := func(name string, args any) map[string]any {
				raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call",
					"params": map[string]any{"name": name, "arguments": args}})
				if err != nil {
					t.Fatal(err)
				}
				requests = append(requests, string(raw))
				reply := call(t, c, name, args)
				text = append(text, reply.Result["content"].([]any)[0].(map[string]any)["text"].(string))
				return structured(t, reply)
			}
			var value any
			if mode == "plan" {
				value = send("sp_api_run_plan", plan)["value"]
			} else {
				query := map[string]any{}
				if mode == "projected" {
					query["select"] = "id"
				}
				first := send("list_invoices", map[string]any{"queryParams": query})
				id := first["response"].(map[string]any)["data"].([]any)[0].(map[string]any)["id"]
				criteria := map[string]any{}
				if mode == "projected" {
					criteria["select"] = "number"
				}
				second := send("read_invoices", map[string]any{"id": id, "queryParams": criteria})
				value = second["response"].(map[string]any)["data"].(map[string]any)["number"]
			}
			if value != "sample" {
				t.Fatalf("unexpected result %v", value)
			}
			us := time.Since(start).Microseconds()
			if iteration > 0 {
				b, err := json.Marshal(map[string]any{"mode": mode, "us": us, "requests": requests, "text": text})
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("SPAPI_BENCH %s", b)
			}
		}
	}
}

func TestReadPlansKeepTheirTenants(t *testing.T) {
	app := newApp(t, map[string]string{
		"SP_ENABLE_TENANT_ID": "true", "SP_MCP_READ_PLAN_ENABLED": "true",
		"SP_MCP_READ_PLAN_ALLOWLIST": "list_notes,read_notes",
	}, nil)
	ctx := app.Context()
	postgresFixture := db.From(ctx).Dialect() == db.Postgres
	if _, err := db.From(ctx).Exec(ctx, `insert into notes (tenant_id,body) values (1,'mine'),(2,'theirs')`); err != nil {
		t.Fatal(err)
	}
	plan := json.RawMessage(`{"version":1,"steps":[{"id":"ids","tool":"list_notes"},
		{"id":"note","tool":"read_notes","bindings":[{"step":"ids","target":["id"],"path":[0,"id"]}]}],
		"output":{"step":"note","op":"value","path":["body"]}}`)
	for tenant, want := range map[string]string{"1": "mine", "2": "theirs"} {
		c := as(app, tenant).WithHeader("X-Tenant-ID", tenant)
		t.Run(tenant, func(t *testing.T) {
			// RefreshDatabase holds one transaction for this app. PostgreSQL
			// reads open savepoints on it, which independent requests cannot share.
			if !postgresFixture {
				t.Parallel()
			}
			for range 3 {
				got := structured(t, call(t, c, "sp_api_run_plan", plan))["value"]
				if got != want {
					t.Fatalf("tenant %s got %v", tenant, got)
				}
			}
		})
	}
}
