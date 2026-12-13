package access

import (
	"context"

	"go.laravel.com/auth"
)

// AuthenticatedPrincipal is who is calling, as far as authorization cares: an
// opaque id. The package never imports an auth module: the host (or sp-jwt-go
// through a small adapter in the host) says who the caller is through a
// PrincipalSource, and what that caller may do through an Authorizer.
type AuthenticatedPrincipal interface {
	// ID is the principal's identifier as text; never empty for a principal.
	ID() string
}

type principal string

func (p principal) ID() string { return string(p) }

// NewPrincipal returns a principal with the given id.
func NewPrincipal(id string) AuthenticatedPrincipal { return principal(id) }

// PrincipalSource finds the caller on a request context. A client-supplied
// header is never an identity: the source must read what an auth middleware
// established.
type PrincipalSource interface {
	Principal(ctx context.Context) (AuthenticatedPrincipal, bool)
}

// PrincipalFunc is a PrincipalSource from a function.
type PrincipalFunc func(ctx context.Context) (AuthenticatedPrincipal, bool)

// Principal implements PrincipalSource.
func (f PrincipalFunc) Principal(ctx context.Context) (AuthenticatedPrincipal, bool) { return f(ctx) }

type actorKey struct{}

// WithActor records an authenticated principal id on ctx. An auth middleware of
// the host calls it (crud.WithActor is the same function).
func WithActor(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, actorKey{}, id)
}

// ActorFrom returns the id set by WithActor, or "".
func ActorFrom(ctx context.Context) string {
	id, _ := ctx.Value(actorKey{}).(string)
	return id
}

// ContextPrincipals is the default source: the id a middleware put on the
// context with WithActor.
var ContextPrincipals PrincipalSource = PrincipalFunc(func(ctx context.Context) (AuthenticatedPrincipal, bool) {
	if id := ActorFrom(ctx); id != "" {
		return NewPrincipal(id), true
	}
	return nil, false
})

// FrameworkPrincipals reads the user of Laravel for Go's authentication guard
// (go.laravel.com/auth): its id, or no principal for a guest or a context
// without a guard.
var FrameworkPrincipals PrincipalSource = PrincipalFunc(func(ctx context.Context) (AuthenticatedPrincipal, bool) {
	if id := auth.ID(ctx); id != "" {
		return NewPrincipal(id), true
	}
	return nil, false
})
