package access

import (
	"context"

	"go.laravel.com/auth"
)

// FromAbility adapts a host policy written as a Laravel for Go
// auth.Ability[U] to an Authorizer. load turns the principal into the host's
// user (nil: unknown user, denied); ability builds the policy for a Check:
//
//	access.FromAbility(
//	    func(ctx context.Context, p access.AuthenticatedPrincipal) (*models.User, error) { ... },
//	    func(c access.Check) auth.Ability[models.User] {
//	        return func(_ context.Context, u *models.User) error {
//	            return auth.Allow(u.Can(c.Permissions...))
//	        }
//	    })
//
// A *auth.Denial from the ability is a plain "no"; any other error is returned
// and fails the request with a generic 500.
func FromAbility[U any](load func(ctx context.Context, p AuthenticatedPrincipal) (*U, error), ability func(c Check) auth.Ability[U]) Authorizer {
	return AuthorizerFunc(func(ctx context.Context, p AuthenticatedPrincipal, c Check) (bool, error) {
		user, err := load(ctx, p)
		if err != nil || user == nil {
			return false, err
		}
		return auth.Allows(ctx, user, ability(c))
	})
}
