package mcp_test

import (
	"context"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/modules/mcp"
)

func withPrincipal(c *laraveltest.Client, p mcp.Principal) *laraveltest.Client {
	return c.WithContext(func(ctx context.Context) context.Context {
		return mcp.WithPrincipal(crud.WithActor(ctx, "1"), p)
	})
}

var bothScopes = []string{"mcp:read", "mcp:write"}

func toolNames(t *testing.T, c *laraveltest.Client) map[string]map[string]any {
	t.Helper()
	list, _ := rpc(t, c, "/api/v1/mcp", "tools/list", nil)
	out := map[string]map[string]any{}
	for _, tool := range list.Result["tools"].([]any) {
		m := tool.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

func TestAToolAllowlistNarrowsDiscoveryAndExecution(t *testing.T) {
	app := newApp(t, nil, nil)
	c := withPrincipal(app, mcp.Principal{Scopes: bothScopes, AllowedTools: []string{
		"list_tags", "sp_api_list_endpoints", "sp_api_get_endpoint", "sp_api_list_permissions",
	}})

	names := toolNames(t, c)
	if len(names) != 4 || names["list_tags"] == nil {
		t.Fatalf("tools = %v", names)
	}
	structured(t, call(t, c, "list_tags", map[string]any{}))
	wantCode(t, call(t, c, "create_tags", map[string]any{"payload": map[string]any{"label": "x"}}), -32601)
	wantCode(t, call(t, c, "sp_api_get_api_guidance", map[string]any{}), -32601)
	app.AssertDatabaseCount("tags", 0)

	// Discovery stops at the tables the allowed data tools name.
	for _, e := range structured(t, call(t, c, "sp_api_list_endpoints", map[string]any{}))["endpoints"].([]any) {
		if table := e.(map[string]any)["table"]; table != "tags" {
			t.Errorf("endpoint of %v is listed", table)
		}
	}
	if got := isErrorText(t, call(t, c, "sp_api_get_endpoint", map[string]any{"endpoint": "accounts"})); got != "Endpoint not found" {
		t.Errorf("accounts: %q", got)
	}
	res, _ := rpc(t, c, "/api/v1/mcp", "resources/list", nil)
	if list := res.Result["resources"].([]any); len(list) != 1 || list[0].(map[string]any)["uri"] != "schema://tags" {
		t.Errorf("resources = %v", list)
	}
	read, _ := rpc(t, c, "/api/v1/mcp", "resources/read", map[string]any{"uri": "schema://accounts"})
	if read.Error == nil {
		t.Errorf("accounts schema was read: %v", read.Result)
	}
}

func TestAnEmptyToolAllowlistAllowsNothing(t *testing.T) {
	c := withPrincipal(newApp(t, nil, nil), mcp.Principal{Scopes: bothScopes, AllowedTools: []string{}})
	if names := toolNames(t, c); len(names) != 0 {
		t.Errorf("tools = %v", names)
	}
	wantCode(t, call(t, c, "list_tags", map[string]any{}), -32601)
	res, _ := rpc(t, c, "/api/v1/mcp", "resources/list", nil)
	if list := res.Result["resources"].([]any); len(list) != 0 {
		t.Errorf("resources = %v", list)
	}
}

func tenantSetApp(t *testing.T, env map[string]string) *laraveltest.Client {
	t.Helper()
	vars := map[string]string{"SP_ENABLE_TENANT_ID": "true"}
	for k, v := range env {
		vars[k] = v
	}
	c := newApp(t, vars, nil)
	ctx := c.Context()
	if _, err := db.From(ctx).Exec(ctx, `insert into notes (tenant_id, body) values (1, 'north'), (2, 'south'), (3, 'other')`); err != nil {
		t.Fatal(err)
	}
	return c
}

var twoTenants = []mcp.Tenant{{ID: "1", Name: "North", Aliases: []string{"NTH"}}, {ID: "2", Name: "South"}}

func bodies(t *testing.T, r *rpcResponse) string {
	t.Helper()
	var out []string
	for _, row := range structured(t, r)["response"].(map[string]any)["data"].([]any) {
		out = append(out, row.(map[string]any)["body"].(string))
	}
	return strings.Join(out, ",")
}

func TestAGrantedTenantIsPickedPerCall(t *testing.T) {
	// The request's own tenant header neither picks nor widens the set.
	c := withPrincipal(tenantSetApp(t, nil), mcp.Principal{Scopes: bothScopes, Tenants: twoTenants}).WithHeader("X-Tenant-ID", "3")

	for claim, want := range map[string]string{"1": "north", "2": "south", "nth": "north", "SOUTH": "south"} {
		if got := bodies(t, call(t, c, "list_notes", map[string]any{"tenantId": claim})); got != want {
			t.Errorf("%s: %q", claim, got)
		}
	}
	for _, args := range []map[string]any{{}, {"tenantId": "3"}, {"tenantId": map[string]any{"id": "1"}}} {
		r := call(t, c, "list_notes", args)
		wantCode(t, r, -32001)
	}
	r := call(t, c, "list_notes", map[string]any{})
	if !strings.Contains(r.Error.Message, "North (id: 1, NTH)") || !strings.Contains(r.Error.Message, "South (id: 2)") {
		t.Errorf("message = %q", r.Error.Message)
	}

	// A write lands in the picked tenant.
	structured(t, call(t, c, "create_notes", map[string]any{"tenantId": "South", "payload": map[string]any{"body": "added"}}))
	if got := bodies(t, call(t, c, "list_notes", map[string]any{"tenantId": "2"})); got != "south,added" && got != "added,south" {
		t.Errorf("south = %q", got)
	}
}

func TestOneOrNoGrantedTenant(t *testing.T) {
	app := tenantSetApp(t, nil)
	one := withPrincipal(app, mcp.Principal{Scopes: bothScopes, Tenants: twoTenants[1:]})
	if got := bodies(t, call(t, one, "list_notes", map[string]any{})); got != "south" {
		t.Errorf("one: %q", got)
	}
	none := withPrincipal(app, mcp.Principal{Scopes: bothScopes, Tenants: []mcp.Tenant{}}).WithHeader("X-Tenant-ID", "1")
	wantCode(t, call(t, none, "list_notes", map[string]any{}), -32001)
	wantCode(t, call(t, none, "list_notes", map[string]any{"tenantId": "1"}), -32001)
}

func TestTheGrantedTenantsToolAndSchemas(t *testing.T) {
	app := tenantSetApp(t, nil)
	c := withPrincipal(app, mcp.Principal{Scopes: bothScopes, Tenants: twoTenants})

	names := toolNames(t, c)
	if names["sp_api_list_granted_tenants"] == nil {
		t.Fatal("the tenants tool is not listed")
	}
	schema := mustJSON(names["list_notes"]["inputSchema"])
	if !strings.Contains(schema, "sp_api_list_granted_tenants") || !strings.Contains(schema, "Required: several") {
		t.Errorf("list_notes schema = %s", schema)
	}
	if strings.Contains(mustJSON(names["sp_api_get_endpoint"]["inputSchema"]), "tenantId") {
		t.Error("a schema tool takes tenantId")
	}
	got := mustJSON(structured(t, call(t, c, "sp_api_list_granted_tenants", map[string]any{})))
	want := `{"tenants":[{"aliases":["NTH"],"id":"1","name":"North"},{"aliases":[],"id":"2","name":"South"}]}`
	if got != want {
		t.Errorf("tenants = %s", got)
	}

	// Without a set there is no such tool.
	plain := withPrincipal(app, mcp.Principal{Scopes: bothScopes})
	if toolNames(t, plain)["sp_api_list_granted_tenants"] != nil {
		t.Error("listed without a set")
	}
	wantCode(t, call(t, plain, "sp_api_list_granted_tenants", map[string]any{}), -32601)
}

func TestAReadPlanRunsInOneGrantedTenantAndRespectsTheAllowlist(t *testing.T) {
	app := tenantSetApp(t, map[string]string{"SP_MCP_READ_PLAN_ENABLED": "true", "SP_MCP_READ_PLAN_ALLOWLIST": "list_notes,list_tags"})
	plan := func(tool, tenant string) map[string]any {
		args := map[string]any{"version": 1, "steps": []any{map[string]any{"id": "a", "tool": tool}},
			"output": map[string]any{"step": "a", "op": "count"}}
		if tenant != "" {
			args["tenantId"] = tenant
		}
		return args
	}
	c := withPrincipal(app, mcp.Principal{Scopes: bothScopes, Tenants: twoTenants})
	out := structured(t, call(t, c, "sp_api_run_plan", plan("list_notes", "South")))
	if mustJSON(out["value"]) != "1" {
		t.Errorf("%s", mustJSON(out))
	}
	wantCode(t, call(t, c, "sp_api_run_plan", plan("list_notes", "")), -32001)

	// A step may only use a tool the caller has.
	narrow := withPrincipal(app, mcp.Principal{Scopes: bothScopes, Tenants: twoTenants, AllowedTools: []string{"sp_api_run_plan", "list_tags"}})
	wantCode(t, call(t, narrow, "sp_api_run_plan", plan("list_notes", "1")), -32602)
	structured(t, call(t, narrow, "sp_api_run_plan", plan("list_tags", "1")))
}
