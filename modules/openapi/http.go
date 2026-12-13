package openapi

import (
	_ "embed"
	"encoding/json"
	"html"
	"net/http"
	"strings"

	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// Content types of the docs responses (PHP).
const (
	OpenAPIContentType = "application/vnd.oai.openapi+json; charset=utf-8"
	LLMSContentType    = "text/markdown; charset=utf-8"
)

//go:embed page.html
var pageTemplate string

// Docs serves the documentation routes.
type Docs struct {
	// Source builds what the document is generated from; it runs per request so
	// the server URL can follow the request when none is configured.
	Source func(r *web.Request) Source
	// Private (SP_LARAVEL_API_DOCS_PRIVATE): the `/docs/*` routes answer 404 and
	// `/api-docs/openapi.json` needs a signed-in caller.
	Private bool
	// Authenticated reports whether the host's auth identified the caller.
	Authenticated func(r *web.Request) bool
	// Login is the helper behind `/api-docs/auth/login`.
	Login Login
}

func jsonStatus(status int, body any) *web.Response {
	return web.JSON(body).WithStatus(status).WithHeader("Cache-Control", "no-store").WithHeader("X-Content-Type-Options", "nosniff")
}

func (d Docs) notFound() *web.Response {
	return jsonStatus(http.StatusNotFound, map[string]any{"success": false, "message": "Not Found"})
}

func (d Docs) document(r *web.Request) *web.Response {
	body, err := json.Marshal(Generate(d.Source(r)))
	if err != nil {
		return jsonStatus(http.StatusInternalServerError, map[string]any{
			"error": "Failed to generate OpenAPI specification", "message": "The document could not be encoded."})
	}
	res := web.JSON(json.RawMessage(body)).WithHeader("Content-Type", OpenAPIContentType).WithHeader("X-Content-Type-Options", "nosniff")
	return res
}

func (d Docs) apiOpenAPI(r *web.Request) *web.Response {
	if d.Private {
		return d.notFound()
	}
	return d.document(r)
}

func (d Docs) apiLLMS(r *web.Request) *web.Response {
	if d.Private {
		return d.notFound()
	}
	return web.Text(LLMS(d.Source(r))).WithHeader("Content-Type", LLMSContentType).WithHeader("X-Content-Type-Options", "nosniff")
}

// APIRoutes mounts `/docs/*` under the API prefix.
func (d Docs) APIRoutes(api *routing.Router) {
	for _, p := range []string{"/docs/openapi", "/docs/openapi.json"} {
		api.Get(p, d.apiOpenAPI)
	}
	for _, p := range []string{"/docs/llms.txt", "/docs/llms.mdx"} {
		api.Get(p, d.apiLLMS)
	}
}

// WebRoutes mounts `/api-docs`, its login helper and its document, outside the
// API prefix (PHP routes/web.php).
func (d Docs) WebRoutes(route *routing.Router) {
	route.Get("/api-docs", d.page)
	route.Get("/api-docs/openapi.json", func(r *web.Request) *web.Response {
		if d.Private && (d.Authenticated == nil || !d.Authenticated(r)) {
			return jsonStatus(http.StatusUnauthorized, map[string]any{"success": false, "message": "Unauthorized", "error_code": 10002})
		}
		res := d.document(r)
		if d.Private {
			res = res.WithHeader("Cache-Control", "no-store")
		}
		return res
	})
	route.Post("/api-docs/auth/login", d.Login.Handle)
	route.Post("/api-docs/auth/logout", func(*web.Request) *web.Response {
		return jsonStatus(http.StatusOK, map[string]any{"ok": true})
	})
}

func (d Docs) page(r *web.Request) *web.Response {
	set := d.Source(r).Settings.withDefaults()
	settings, _ := json.Marshal(map[string]any{
		"isPrivate": d.Private, "accessTokenKey": d.Login.tokenKey(),
		"specUrl": "/api-docs/openapi.json", "loginUrl": "/api-docs/auth/login",
		"logoutUrl": "/api-docs/auth/logout", "pageUrl": "/api-docs",
	})
	// json.Marshal escapes <, > and & as \u00XX, so the value cannot close the
	// script element.
	body := strings.NewReplacer("{{TITLE}}", html.EscapeString(set.AppName), "{{SETTINGS}}", string(settings)).Replace(pageTemplate)
	return web.HTML(body).
		WithHeader("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline' https://cdn.jsdelivr.net; "+
			"style-src 'self' 'unsafe-inline' https://cdn.jsdelivr.net https://fonts.googleapis.com; "+
			"font-src 'self' data: https://cdn.jsdelivr.net https://fonts.gstatic.com; img-src 'self' data: https:; "+
			"connect-src 'self' http: https:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'").
		WithHeader("X-Content-Type-Options", "nosniff").WithHeader("X-Frame-Options", "DENY").
		WithHeader("Referrer-Policy", "no-referrer").WithHeader("Cache-Control", "no-store")
}
