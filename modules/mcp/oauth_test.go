package mcp_test

import (
	"encoding/json"
	"testing"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/modules/mcp"
)

const wellKnown = "/.well-known/oauth-protected-resource"

var oauthEnv = map[string]string{
	"SP_MCP_OAUTH_RESOURCE":              "https://api.example.com/api/v1/mcp",
	"SP_MCP_OAUTH_AUTHORIZATION_SERVERS": "https://auth.example.com, https://auth2.example.com",
	"SP_MCP_OAUTH_SCOPES_SUPPORTED":      "mcp:read,mcp:write",
}

const oauthChallenge = `Bearer resource_metadata="https://api.example.com/.well-known/oauth-protected-resource/api/v1/mcp", scope="mcp:read mcp:write"`

var ping = map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}

func TestProtectedResourceMetadata(t *testing.T) {
	c := newApp(t, oauthEnv, nil)
	for _, path := range []string{wellKnown, wellKnown + "/api/v1/mcp"} {
		res := c.Get(path)
		res.AssertOK().AssertHeader("Cache-Control", "no-store")
		var got map[string]any
		if err := json.Unmarshal([]byte(res.Body), &got); err != nil {
			t.Fatalf("%s: %v %s", path, err, res.Body)
		}
		want := `{"authorization_servers":["https://auth.example.com","https://auth2.example.com"],"bearer_methods_supported":["header"],"resource":"https://api.example.com/api/v1/mcp","scopes_supported":["mcp:read","mcp:write"]}`
		if mustJSON(got) != want {
			t.Errorf("%s: %s", path, mustJSON(got))
		}
	}
}

// Its own test: on PostgreSQL a second app of one test waits for the first one's transaction.
func TestWithoutOAuthThereIsNoMetadata(t *testing.T) {
	newApp(t, nil, nil).Get(wellKnown).AssertNotFound()
}

func TestOAuthChallenges(t *testing.T) {
	app := newApp(t, oauthEnv, nil)
	for _, path := range []string{"/api/v1/mcp", "/api/v1/mcp/message"} {
		app.PostJSON(path, ping).AssertUnauthorized().AssertHeader("WWW-Authenticate", oauthChallenge)
	}

	// A principal with neither scope is told which to ask for.
	res := withPrincipal(app, mcp.Principal{Scopes: []string{"other"}}).PostJSON("/api/v1/mcp", ping)
	res.AssertStatus(403).AssertHeader("WWW-Authenticate",
		`Bearer error="insufficient_scope", scope="mcp:read", resource_metadata="https://api.example.com/.well-known/oauth-protected-resource/api/v1/mcp"`)
	var out rpcResponse
	if err := json.Unmarshal([]byte(res.Body), &out); err != nil {
		t.Fatal(err)
	}
	wantCode(t, &out, -32002)
	withPrincipal(app, mcp.Principal{Scopes: []string{"mcp:write"}}).PostJSON("/api/v1/mcp", ping).AssertOK()
}

func TestWithoutScopesTheChallengeNamesNone(t *testing.T) {
	c := newApp(t, map[string]string{"SP_MCP_OAUTH_RESOURCE_METADATA_URL": "https://api.example.com/meta"}, nil)
	c.PostJSON("/api/v1/mcp", ping).AssertUnauthorized().AssertHeader("WWW-Authenticate", `Bearer resource_metadata="https://api.example.com/meta"`)
}

func TestWithoutOAuthTheChallengeIsPlain(t *testing.T) {
	app := newApp(t, nil, nil)
	app.PostJSON("/api/v1/mcp", ping).AssertUnauthorized().AssertHeader("WWW-Authenticate", "Bearer")
	withPrincipal(app, mcp.Principal{Scopes: []string{"other"}}).PostJSON("/api/v1/mcp", ping).AssertOK()
}

// refuseAll is a host auth middleware that rejects before the MCP handler runs.
type refuseAll struct{}

func (refuseAll) Handle(*web.Request, web.Next) *web.Response {
	return &web.Response{Status: 401}
}

func TestAHostMiddlewares401CarriesTheChallenge(t *testing.T) {
	c := newAppWith(t, oauthEnv, nil, laraveltest.OptionFunc(func(_ testing.TB, o *laravel.Options) {
		o.Middleware = func(m *laravel.Middleware, _ *config.Config) { m.Global.Append(refuseAll{}) }
	}))
	c.PostJSON("/api/v1/mcp", ping).AssertUnauthorized().AssertHeader("WWW-Authenticate", oauthChallenge)
	if got := c.Get("/api/v1/tags").Header.Get("WWW-Authenticate"); got != "" {
		t.Errorf("a route outside MCP is challenged: %q", got)
	}
}

func TestInitializeNegotiatesTheProtocolVersion(t *testing.T) {
	c := as(newApp(t, nil, nil), "1")
	for requested, want := range map[string]string{
		"": "2024-11-05", "2024-11-05": "2024-11-05", "2025-03-26": "2025-03-26",
		"2025-06-18": "2025-06-18", "2025-11-25": "2025-11-25", "1999-01-01": "2025-11-25",
	} {
		params := map[string]any{}
		if requested != "" {
			params["protocolVersion"] = requested
		}
		r, _ := rpc(t, c, "/api/v1/mcp", "initialize", params)
		if r.Result["protocolVersion"] != want {
			t.Errorf("%q: %v", requested, r.Result["protocolVersion"])
		}
	}
	res := c.PostJSON("/api/v1/mcp", map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	res.AssertStatus(202)
}
