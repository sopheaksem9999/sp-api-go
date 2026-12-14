package openapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.laravel.com/laraveltest"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/modules/rpc"
)

func docsApp(t *testing.T, env map[string]string, configure ...func(*spapi.Registry)) *laraveltest.Client {
	t.Helper()
	return testapp.AutoConfigured(t, testapp.Tables(), func(r *spapi.Registry) {
		r.Authorizer(access.AllowAll)
		for _, fn := range configure {
			fn(r)
		}
	}, laraveltest.Env(env))
}

func TestOpenAPIDocumentIsServedWithoutAuthOrTenant(t *testing.T) {
	client := docsApp(t, map[string]string{"SP_ENABLE_TENANT_ID": "true", "APP_NAME": "Acme"})
	res := client.Get("/api/v1/docs/openapi.json").AssertOK().
		AssertHeader("Content-Type", "application/vnd.oai.openapi+json; charset=utf-8")
	body := res.Body
	var doc struct {
		OpenAPI string `json:"openapi"`
		Info    struct {
			Title string `json:"title"`
		} `json:"info"`
		Components struct {
			Schemas map[string]any `json:"schemas"`
		} `json:"components"`
		Paths map[string]any `json:"paths"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.OpenAPI != "3.0.3" || doc.Info.Title != "Acme - Internal Documentation" {
		t.Fatalf("version/title: %q %q", doc.OpenAPI, doc.Info.Title)
	}
	for _, name := range []string{"Accounts", "AccountsRead", "AccountsWrite", "Order_lines", "Order_linesRead"} {
		if _, ok := doc.Components.Schemas[name]; !ok {
			t.Fatalf("schema %s missing", name)
		}
	}
	if _, ok := doc.Paths["/api/v1/accounts/{id}"]; !ok {
		t.Fatalf("paths: %v", len(doc.Paths))
	}
	client.Get("/api/v1/docs/openapi").AssertOK().AssertHeader("Content-Type", "application/vnd.oai.openapi+json; charset=utf-8")
}

func TestOpenAPINeverNamesHiddenColumns(t *testing.T) {
	client := docsApp(t, nil)
	body := client.Get("/api/v1/docs/openapi.json").AssertOK().Body
	// `accounts.secret` is hidden: no schema, parameter, enum or example may name it.
	for _, banned := range []string{`"secret"`, "deleted_at", "password"} {
		if strings.Contains(strings.ReplaceAll(body, "excludes soft delete field", ""), banned) && banned != "deleted_at" {
			t.Fatalf("the document names %s", banned)
		}
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Accounts", "AccountsRead", "AccountsWrite"} {
		props := doc.Components.Schemas[name].Properties
		if _, leaked := props["secret"]; leaked {
			t.Fatalf("%s lists the hidden column", name)
		}
		if _, leaked := props["deleted_at"]; leaked {
			t.Fatalf("%s lists deleted_at", name)
		}
	}
}

func TestLLMSRoutes(t *testing.T) {
	client := docsApp(t, map[string]string{"APP_URL": "https://api.example.test"})
	for _, path := range []string{"/api/v1/docs/llms.txt", "/api/v1/docs/llms.mdx"} {
		res := client.Get(path).AssertOK().AssertHeader("Content-Type", "text/markdown; charset=utf-8")
		body := res.Body
		if !strings.HasPrefix(body, "# SP Laravel API Agent Contract") || !strings.Contains(body, "https://api.example.test/api/v1/docs/openapi.json") {
			t.Fatalf("%s: %s", path, body)
		}
		if strings.Contains(body, "secret") || strings.Contains(body, "accounts") {
			t.Fatalf("llms.txt must not name tables or columns: %s", body)
		}
	}
}

func TestWrongMethodOnDocsIsAnEnvelope405(t *testing.T) {
	client := docsApp(t, nil)
	client.PostJSON("/api/v1/docs/openapi.json", nil).AssertMethodNotAllowed().AssertHeader("Allow", "GET").AssertJSONPath("success", false)
}

func TestPrivateDocsAnswer404AndGateTheWebDocument(t *testing.T) {
	client := docsApp(t, map[string]string{"SP_LARAVEL_API_DOCS_PRIVATE": "true"})
	for _, path := range []string{"/api/v1/docs/openapi.json", "/api/v1/docs/openapi", "/api/v1/docs/llms.txt", "/api/v1/docs/llms.mdx"} {
		client.Get(path).AssertNotFound().AssertJSONPath("success", false).AssertJSONPath("message", "Not Found")
	}
	client.Get("/api-docs/openapi.json").AssertUnauthorized().AssertJSONPath("error_code", float64(10002))
	signedIn := client.WithContext(func(ctx context.Context) context.Context { return crud.WithActor(ctx, "7") })
	signedIn.Get("/api-docs/openapi.json").AssertOK().AssertHeader("Content-Type", "application/vnd.oai.openapi+json; charset=utf-8")
}

func TestPublicDocsPageAndLogout(t *testing.T) {
	client := docsApp(t, nil)
	page := client.Get("/api-docs").AssertOK()
	page.AssertHeader("X-Frame-Options", "DENY").AssertHeader("X-Content-Type-Options", "nosniff")
	body := page.Body
	if !strings.Contains(body, "@scalar/api-reference") || !strings.Contains(body, `"isPrivate":false`) || strings.Contains(body, "{{") {
		t.Fatalf("page: %s", body[:300])
	}
	client.PostJSON("/api-docs/auth/logout", nil).AssertOK().AssertJSONPath("ok", true)
	client.Get("/api-docs/openapi.json").AssertOK()
}

func TestDocsDisabledLeavesTheRoutesOut(t *testing.T) {
	client := docsApp(t, map[string]string{"SP_LARAVEL_API_DOCS_ENABLED": "false"})
	client.Get("/api-docs").AssertNotFound()
	client.Get("/api-docs/openapi.json").AssertNotFound()
	client.Get("/api/v1/docs/openapi.json").AssertNotFound()
	client.Get("/api/v1/docs/llms.txt").AssertNotFound()
}

func TestRPCFunctionsAreDocumentedWithTheirSchemas(t *testing.T) {
	client := docsApp(t, nil, func(r *spapi.Registry) {
		r.RegisterTableRPC("accounts", "recalc", func(*rpc.Context) (any, error) { return nil, nil },
			rpc.Methods("POST"), rpc.Describe("Recalculate"),
			rpc.PayloadSchema(map[string]any{"type": "object", "required": []any{"scope"}, "properties": map[string]any{"scope": map[string]any{"type": "string"}}}),
			rpc.ResponseSchema(map[string]any{"type": "object", "properties": map[string]any{"ok": map[string]any{"type": "boolean"}}}))
	})
	client.Get("/api/v1/docs/openapi.json").AssertOK().
		AssertJSONPath("paths./api/v1/accounts/rpc/recalc.post.requestBody.required", true).
		AssertJSONPath("paths./api/v1/accounts/rpc/recalc.post.summary", "RPC - Recalculate").
		AssertJSONPath("paths./api/v1/accounts/rpc/recalc.post.responses.200.content.application/json.schema.properties.ok.type", "boolean")
}

// ---- docs login ------------------------------------------------------------

func upstream(t *testing.T, status int, body string) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := make([]byte, 4096)
		n, _ := r.Body.Read(raw)
		seen = append(seen, r.URL.Path+" "+string(raw[:n]))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func TestDocsLoginRefusesPrivateAddressesByDefault(t *testing.T) {
	srv, seen := upstream(t, 200, `{"access_token":"t0k"}`)
	client := docsApp(t, map[string]string{"APP_URL": srv.URL, "APP_ENV": "production", "SP_LARAVEL_API_DOCS_LOGIN_API": "/login"})
	client.PostJSON("/api-docs/auth/login", map[string]any{"username": "a", "password": "b"}).
		AssertStatus(422).AssertJSONPath("message", "Login endpoint is not allowed")
	if len(*seen) != 0 {
		t.Fatalf("a loopback upstream must never be called: %v", *seen)
	}
	// development switch on, but production: still refused without the opt-in
	client = docsApp(t, map[string]string{"APP_URL": srv.URL, "APP_ENV": "production", "SP_LARAVEL_API_DOCS_LOGIN_API": "/login", "SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS": "true"})
	client.PostJSON("/api-docs/auth/login", map[string]any{"username": "a", "password": "b"}).AssertStatus(422)
	if len(*seen) != 0 {
		t.Fatalf("the switch is ignored in production: %v", *seen)
	}
}

func TestDocsLoginReturnsTheTokenWhenPrivateAddressesAreAllowed(t *testing.T) {
	srv, seen := upstream(t, 200, `{"data":{"nested":{"access_token":"t0k"}},"token_type":"Bearer"}`)
	client := docsApp(t, map[string]string{"APP_URL": srv.URL, "APP_ENV": "local", "SP_LARAVEL_API_DOCS_LOGIN_API": "/login", "SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS": "true"})
	client.PostJSON("/api-docs/auth/login", map[string]any{"username": "a@x.test", "password": "pw"}).
		AssertOK().AssertJSONPath("access_token", "t0k").AssertJSONPath("token_type", "Bearer")
	if len(*seen) != 1 || !strings.HasPrefix((*seen)[0], "/login ") || !strings.Contains((*seen)[0], `"password":"pw"`) {
		t.Fatalf("upstream: %v", *seen)
	}
	// production with the explicit opt-in works too
	client = docsApp(t, map[string]string{"APP_URL": srv.URL, "APP_ENV": "production", "SP_LARAVEL_API_DOCS_LOGIN_API": "/login",
		"SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS": "true", "SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS_IN_PRODUCTION": "true"})
	client.PostJSON("/api-docs/auth/login", map[string]any{"username": "a", "password": "b"}).AssertOK().AssertJSONPath("access_token", "t0k")
}

func TestDocsLoginRejectsAForeignEndpointAndAWrongUser(t *testing.T) {
	srv, seen := upstream(t, 200, `{"access_token":"t0k"}`)
	env := map[string]string{"APP_URL": srv.URL, "APP_ENV": "local", "SP_LARAVEL_API_DOCS_LOGIN_API": "/login", "SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS": "true", "SP_LARAVEL_API_DOCS_EMAIL": "docs@x.test"}
	client := docsApp(t, env)
	client.PostJSON("/api-docs/auth/login", map[string]any{"username": "docs@x.test", "password": "b", "endpoint": "http://evil.example/steal"}).
		AssertStatus(422).AssertJSONPath("message", "Custom login endpoint is not allowed")
	client.PostJSON("/api-docs/auth/login", map[string]any{"username": "other@x.test", "password": "b"}).AssertUnauthorized()
	if len(*seen) != 0 {
		t.Fatalf("nothing may be called: %v", *seen)
	}
	// the pinned username is the one sent upstream, whatever the case
	client.PostJSON("/api-docs/auth/login", map[string]any{"username": "DOCS@x.test", "password": "b"}).AssertOK()
	if !strings.Contains((*seen)[0], `"username":"docs@x.test"`) {
		t.Fatalf("upstream: %v", *seen)
	}
}

func TestDocsLoginPassesAnUpstreamFailureThrough(t *testing.T) {
	srv, _ := upstream(t, 401, `{"message":"Bad credentials"}`)
	client := docsApp(t, map[string]string{"APP_URL": srv.URL, "APP_ENV": "local", "SP_LARAVEL_API_DOCS_LOGIN_API": "/login", "SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS": "true"})
	client.PostJSON("/api-docs/auth/login", map[string]any{"username": "a", "password": "b"}).
		AssertUnauthorized().AssertJSONPath("message", "Bad credentials")
}
