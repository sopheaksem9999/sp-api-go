package access

import (
	"context"

	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Action is what a caller wants to do to a table.
type Action string

const (
	// View is a list or a show (PHP `read`).
	View Action = "read"
	// ViewOwn is the own-records question (`viewOwn:{pmsName}`). It is distinct
	// from View so an Authorizer cannot mistake it for the read check. A grant
	// narrows access: the holder only sees the rows they own.
	ViewOwn     Action = "view_own"
	Create      Action = "create"
	Update      Action = "update"
	Delete      Action = "delete"
	Restore     Action = "restore"
	ForceDelete Action = "force_delete"
	// Execute is running an RPC function that names permissions.
	Execute Action = "execute"
)

// Verb is the permission verb: `read` is `view`.
func (a Action) Verb() string {
	if a == View {
		return "view"
	}
	return string(a)
}

// IsRead reports whether `isAuthRead` (rather than `isAuthWrite`) governs it.
func (a Action) IsRead() bool { return a == View || a == ViewOwn }

// Decision is the outcome of an authorization (PHP PermissionUtils::DECISION_*).
type Decision int

const (
	Allowed Decision = iota
	// Unauthenticated maps to 401 / 10002.
	Unauthenticated
	// Forbidden maps to 403 / 10008.
	Forbidden
)

func (d Decision) String() string {
	switch d {
	case Allowed:
		return "allowed"
	case Unauthenticated:
		return "unauthenticated"
	}
	return "forbidden"
}

// Check is the question put to an Authorizer: does the principal hold any one
// of Permissions (for Action on Table)?
type Check struct {
	Table       string
	Action      Action
	Permissions []string
}

// Authorizer decides whether a principal holds any of the permissions of a
// Check (PHP `record.authorization` / Laravel's Gate). It is the one seam a
// host implements, directly, from a go.laravel.com/auth.Ability (FromAbility)
// or with the built-in PermissionService. A returned error fails the request
// with a generic 500: authorization fails closed.
type Authorizer interface {
	Allows(ctx context.Context, p AuthenticatedPrincipal, c Check) (bool, error)
}

// AuthorizerFunc is an Authorizer from a function.
type AuthorizerFunc func(ctx context.Context, p AuthenticatedPrincipal, c Check) (bool, error)

// Allows implements Authorizer.
func (f AuthorizerFunc) Allows(ctx context.Context, p AuthenticatedPrincipal, c Check) (bool, error) {
	return f(ctx, p, c)
}

// AllowAll grants every permission to every principal. For tests and local
// harnesses only: never wire it into a production application.
var AllowAll Authorizer = AuthorizerFunc(func(context.Context, AuthenticatedPrincipal, Check) (bool, error) { return true, nil })

// TableRules is what the decision needs to know about a table.
type TableRules struct {
	Table string
	// PmsNames are the permission resource names; none means authentication is
	// all the table needs.
	PmsNames []string
	// Permissions overrides the permissions of an action.
	Permissions map[Action][]string
	// AuthRead and AuthWrite are the schema flags: false makes the action public.
	AuthRead, AuthWrite bool
}

// RulesFor reads the rules of a table schema.
func RulesFor(t *schema.TableSchema) TableRules {
	r := TableRules{Table: t.Name(), PmsNames: t.PmsNames(), AuthRead: t.RequiresAuthRead(), AuthWrite: t.RequiresAuthWrite()}
	for _, a := range []Action{View, Create, Update, Delete, Restore, ForceDelete} {
		if names, ok := t.PermissionOverride(string(a)); ok && len(names) > 0 {
			if r.Permissions == nil {
				r.Permissions = map[Action][]string{}
			}
			r.Permissions[a] = names
		}
	}
	return r
}

// Gate is the authorization pipeline (PHP PermissionUtils::actionDecision).
// The zero value denies every permissioned action: it has no Authorizer.
type Gate struct {
	// Principals finds the caller; nil reads ContextPrincipals.
	Principals PrincipalSource
	// Authorizer answers permission questions; nil denies.
	Authorizer Authorizer
	// SuperAdmin identifies callers that bypass permissions and own-records
	// scoping (PHP `permissions.super_admin_callback`).
	SuperAdmin func(ctx context.Context, p AuthenticatedPrincipal) bool
	// Separator joins verb and resource (`view:invoice`); default ":".
	Separator string
	// OwnPrefix is the own-records permission prefix; default "viewOwn".
	OwnPrefix string
	// NoOwnRecords turns own-records scoping off (PHP prefix '').
	NoOwnRecords bool
}

func (g *Gate) separator() string {
	if g.Separator == "" {
		return ":"
	}
	return g.Separator
}

func (g *Gate) ownPrefix() string {
	if g.OwnPrefix == "" {
		return "viewOwn"
	}
	return g.OwnPrefix
}

// Principal returns the authenticated caller of ctx.
func (g *Gate) Principal(ctx context.Context) (AuthenticatedPrincipal, bool) {
	src := g.Principals
	if src == nil {
		src = ContextPrincipals
	}
	p, ok := src.Principal(ctx)
	if !ok || p == nil || p.ID() == "" {
		return nil, false
	}
	return p, true
}

func (g *Gate) isSuper(ctx context.Context, p AuthenticatedPrincipal) bool {
	return g.SuperAdmin != nil && g.SuperAdmin(ctx, p)
}

// Decide runs the pipeline for one action on a table:
//
//  1. `AuthRead` / `AuthWrite` off: the action is public, allowed to anyone;
//  2. no principal: Unauthenticated;
//  3. the permissions of the action (the table's override, else
//     `{verb}{separator}{pmsName}` for each name); a table without any needs
//     only authentication; a super admin is allowed;
//  4. otherwise the Authorizer decides whether the principal holds any of them;
//     none (or no Authorizer) is Forbidden.
//
// An Authorizer error is returned as the error, never as an allow.
func (g *Gate) Decide(ctx context.Context, r TableRules, a Action) (Decision, error) {
	if (a.IsRead() && !r.AuthRead) || (!a.IsRead() && !r.AuthWrite) {
		return Allowed, nil
	}
	p, ok := g.Principal(ctx)
	if !ok {
		return Unauthenticated, nil
	}
	perms := g.permissions(r, a)
	if len(perms) == 0 {
		return Allowed, nil
	}
	if g.isSuper(ctx, p) {
		return Allowed, nil
	}
	held, err := g.HasAny(ctx, p, perms, r.Table, a)
	if err != nil {
		return Forbidden, err
	}
	if held {
		return Allowed, nil
	}
	return Forbidden, nil
}

// permissions is the permission names an action needs; empty means none.
func (g *Gate) permissions(r TableRules, a Action) []string {
	if names := r.Permissions[a]; len(names) > 0 {
		return names
	}
	out := make([]string, 0, len(r.PmsNames))
	for _, name := range r.PmsNames {
		out = append(out, a.Verb()+g.separator()+name)
	}
	return out
}

// HasAny asks the Authorizer whether p holds any of permissions. No Authorizer
// or no permission is false.
func (g *Gate) HasAny(ctx context.Context, p AuthenticatedPrincipal, permissions []string, table string, a Action) (bool, error) {
	if g.Authorizer == nil || len(permissions) == 0 {
		return false, nil
	}
	return g.Authorizer.Allows(ctx, p, Check{Table: table, Action: a, Permissions: permissions})
}

// OwnScope reports whether the caller is restricted to the rows they own on the
// table, and if so which owner id. It is restricted when the table has a
// pmsName, a principal is signed in, that principal is not a super admin and
// holds `{OwnPrefix}{separator}{pmsName}` for any name. It only ever narrows.
func (g *Gate) OwnScope(ctx context.Context, r TableRules) (owner string, restricted bool, err error) {
	if g.NoOwnRecords || len(r.PmsNames) == 0 {
		return "", false, nil
	}
	p, ok := g.Principal(ctx)
	if !ok || g.isSuper(ctx, p) {
		return "", false, nil
	}
	var perms []string
	for _, name := range r.PmsNames {
		perms = append(perms, g.ownPrefix()+g.separator()+name)
	}
	held, err := g.HasAny(ctx, p, perms, r.Table, ViewOwn)
	if err != nil || !held {
		return "", false, err
	}
	return p.ID(), true, nil
}

// Permissions returns the permission names Decide would ask for (for
// documentation and error messages).
func (g *Gate) Permissions(r TableRules, a Action) []string {
	return append([]string(nil), g.permissions(r, a)...)
}
