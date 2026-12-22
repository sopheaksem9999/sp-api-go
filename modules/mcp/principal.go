package mcp

import (
	"context"
	"slices"
	"strings"
)

// Principal is what an API-key style auth layer knows about the caller that the
// permission pipeline does not: the scopes the key carries and the counter its
// calls are rate limited on (PHP McpPrincipal). The host's auth middleware puts
// it on the request context with WithPrincipal. Without one nothing is
// restricted by scope.
type Principal struct {
	Scopes []string
	// RateLimitKey is the counter calls are limited on; empty falls back to the user.
	RateLimitKey string
	// AllowedTools narrows the caller to named tools: anything else is left out
	// of discovery and answers "Tool not found", and resources and endpoints stop
	// at the tables the data tools name. Nil is no restriction; an empty list
	// allows nothing.
	AllowedTools []string
	// Tenants grants several tenants at once: the tenantId argument picks one per
	// call and the request's tenant is not consulted. Nil leaves the request's
	// tenant in charge; an empty list grants none.
	Tenants []Tenant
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

func (p *Principal) allowsTool(name string) bool {
	return p == nil || p.AllowedTools == nil || slices.Contains(p.AllowedTools, name)
}

// allowsTable says one of the allowed data tools names the table.
func (p *Principal) allowsTable(table string) bool {
	if p == nil || p.AllowedTools == nil {
		return true
	}
	return slices.ContainsFunc(p.AllowedTools, func(name string) bool {
		action, named, _ := strings.Cut(name, "_")
		switch action {
		case "list", "read", "create", "update", "delete":
			return named == table
		}
		return false
	})
}
