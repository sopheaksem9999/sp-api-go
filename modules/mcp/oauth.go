package mcp

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/modules/mcp/protocol"
)

// The MCP data endpoints as an OAuth 2.1 protected resource: what RFC 9728
// metadata says and what the RFC 6750 challenges carry. Off until one of the
// resource, the authorization servers or the metadata URL is set. Independent of
// the authorization server in use.

// ResourceMetadataPath is the well-known path of the metadata (RFC 9728).
const ResourceMetadataPath = "/.well-known/oauth-protected-resource"

// OAuthSettings describe the data endpoints as a protected resource.
type OAuthSettings struct {
	Resource             string   // SP_MCP_OAUTH_RESOURCE
	AuthorizationServers []string // SP_MCP_OAUTH_AUTHORIZATION_SERVERS, comma separated
	ScopesSupported      []string // SP_MCP_OAUTH_SCOPES_SUPPORTED, comma separated
	ResourceMetadataURL  string   // SP_MCP_OAUTH_RESOURCE_METADATA_URL
}

// Enabled says discovery and the challenges are configured.
func (o OAuthSettings) Enabled() bool {
	return o.Resource != "" || len(o.AuthorizationServers) > 0 || o.ResourceMetadataURL != ""
}

// MetadataURL is the configured URL, else the well-known path on the resource's
// origin, or "".
func (o OAuthSettings) MetadataURL() string {
	if o.ResourceMetadataURL != "" {
		return o.ResourceMetadataURL
	}
	u, err := url.Parse(o.Resource)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + ResourceMetadataPath + strings.TrimRight(u.EscapedPath(), "/")
}

var headerQuotes = strings.NewReplacer(`"`, "", "\r", "", "\n", "", `\`, "")

// unauthenticatedChallenge is the WWW-Authenticate value of a 401. scope is left
// out when no scope is configured, so it agrees with scopes_supported.
func (o OAuthSettings) unauthenticatedChallenge() string {
	metadata := o.MetadataURL()
	if metadata == "" {
		return "Bearer"
	}
	challenge := `Bearer resource_metadata="` + headerQuotes.Replace(metadata) + `"`
	if len(o.ScopesSupported) > 0 {
		challenge += `, scope="` + headerQuotes.Replace(strings.Join(o.ScopesSupported, " ")) + `"`
	}
	return challenge
}

// insufficientScopeChallenge is the WWW-Authenticate value of a 403 for a
// missing scope.
func (o OAuthSettings) insufficientScopeChallenge(scope string) string {
	return `Bearer error="insufficient_scope", scope="` + headerQuotes.Replace(scope) +
		`", resource_metadata="` + headerQuotes.Replace(o.MetadataURL()) + `"`
}

// MetadataHandler serves the RFC 9728 document.
func (s *Server) MetadataHandler() http.Handler {
	o := s.Settings.OAuth
	doc := map[string]any{
		"authorization_servers":    append([]string{}, o.AuthorizationServers...),
		"scopes_supported":         append([]string{}, o.ScopesSupported...),
		"bearer_methods_supported": []string{"header"},
	}
	if o.Resource != "" {
		doc["resource"] = o.Resource
	}
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = json.NewEncoder(w).Encode(doc)
	})
}

// ChallengeMiddleware puts the challenge on a 401 a host's own middleware
// answers for one of paths, before the MCP handler could. The handler sets the
// header on its own refusals: its response is written directly and is not seen
// here.
func (s *Server) ChallengeMiddleware(paths ...string) web.Middleware {
	return web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		res := next(r)
		if res.Status != http.StatusUnauthorized {
			return res
		}
		for _, path := range paths {
			if r.URL.Path == path {
				if res.Header == nil {
					res.Header = http.Header{}
				}
				res.Header.Set("WWW-Authenticate", s.Settings.OAuth.unauthenticatedChallenge())
				break
			}
		}
		return res
	})
}

// refuseMissingScope answers 403 for a key with neither the read nor the write
// scope, naming the scope to ask for. The tools refuse such a key anyway; this
// tells an OAuth client what is missing.
func (s *Server) refuseMissingScope(w http.ResponseWriter, r *http.Request) bool {
	if s.Settings.OAuth.MetadataURL() == "" || s.Settings.CanRead(PrincipalFrom(r.Context())) {
		return false
	}
	w.Header().Set("WWW-Authenticate", s.Settings.OAuth.insufficientScopeChallenge(s.Settings.ScopeRead))
	writeRPC(w, http.StatusForbidden, protocol.Forbidden, "Forbidden")
	return true
}
