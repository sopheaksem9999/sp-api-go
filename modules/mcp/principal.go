package mcp

import "context"

// Principal is what an API-key style auth layer knows about the caller that the
// permission pipeline does not: the scopes the key carries and the counter its
// calls are rate limited on (PHP McpPrincipal). The host's auth middleware puts
// it on the request context with WithPrincipal. Without one nothing is
// restricted by scope.
type Principal struct {
	Scopes []string
	// RateLimitKey is the counter calls are limited on; empty falls back to the user.
	RateLimitKey string
}

type principalKey struct{}

// WithPrincipal records the MCP principal on ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, &p)
}

// PrincipalFrom returns the principal set by WithPrincipal, or nil.
func PrincipalFrom(ctx context.Context) *Principal {
	p, _ := ctx.Value(principalKey{}).(*Principal)
	return p
}

func (p *Principal) hasScope(scope string) bool {
	if p == nil {
		return false
	}
	for _, s := range p.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}
