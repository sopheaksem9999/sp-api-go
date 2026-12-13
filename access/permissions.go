package access

import (
	"context"
	"sync"
	"time"

	"go.laravel.com/db"
)

// The built-in permission tables, PHP-compatible (migration
// 2026_05_13_000000_create_sp_permissions_tables).
const (
	TablePermissions      = "sp_permissions"
	TableRoles            = "sp_roles"
	TableRolePermissions  = "sp_role_permissions"
	TableModelHasRoles    = "sp_model_has_roles"
	TableModelPermissions = "sp_model_permissions"
)

// DefaultCacheTTL is PHP `permissions.cache_ttl`.
const DefaultCacheTTL = time.Hour

// IsPermissionTable reports whether a write to table can change what a
// principal may do: the package flushes the permission cache after such a
// write commits (PHP forgetAllCachedPermissions on role and permission saves).
func IsPermissionTable(table string) bool {
	switch table {
	case TablePermissions, TableRoles, TableRolePermissions, TableModelHasRoles, TableModelPermissions:
		return true
	}
	return false
}

// PermissionService is the built-in Authorizer: a principal holds the
// permissions granted through its roles (sp_model_has_roles, sp_role_permissions)
// and directly (sp_model_permissions). Answers are cached per principal until
// the TTL passes or Flush is called; the package calls Flush after a committed
// write to any of the permission tables.
//
// Assignments are matched on model_id alone unless PermissionOptions.ModelType
// is set (PHP fills model_type with the user model's class name). The tables are
// not tenant-scoped unless PermissionOptions.TenantScoped is set.
type PermissionService struct {
	ttl  time.Duration
	opts PermissionOptions

	mu      sync.Mutex
	now     func() time.Time
	version uint64
	cache   map[string]cacheEntry
}

// PermissionOptions are the PHP rules a Go deployment can opt in to.
type PermissionOptions struct {
	// ModelType, when set, restricts both assignment tables to rows with this
	// model_type (PHP matches the user model's class name, for example
	// `App\Models\User`). Empty matches on model_id alone.
	ModelType string
	// TenantScoped is PHP `permissions.tenant_scoped`: when the request's tenant
	// is known, a principal's direct permissions (sp_model_permissions) count only
	// when the pivot's TenantColumn equals it. PHP's role query has no tenant
	// clause (PermissionRegistrar::resolveUserPermissions), so role assignments
	// are never filtered. Answers are cached per tenant.
	TenantScoped bool
	TenantColumn string
	// Tenant reads the request's tenant from the context ("" = unknown, no filter).
	Tenant func(ctx context.Context) string
}

// Configure sets the PHP-parity options. Call it before serving requests.
func (s *PermissionService) Configure(o PermissionOptions) {
	if o.TenantColumn == "" {
		o.TenantColumn = "tenant_id"
	}
	s.mu.Lock()
	s.opts = o
	s.version++
	s.cache = map[string]cacheEntry{}
	s.mu.Unlock()
}

type cacheEntry struct {
	permissions map[string]struct{}
	expires     time.Time
	version     uint64
}

// NewPermissionService returns a service caching answers for ttl (zero: DefaultCacheTTL).
func NewPermissionService(ttl time.Duration) *PermissionService {
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	return &PermissionService{ttl: ttl, now: time.Now, cache: map[string]cacheEntry{}}
}

// SetClock replaces the clock the TTL is measured on (tests).
func (s *PermissionService) SetClock(now func() time.Time) {
	s.mu.Lock()
	s.now = now
	s.mu.Unlock()
}

// Flush forgets every cached answer.
func (s *PermissionService) Flush() {
	s.mu.Lock()
	s.version++
	s.cache = map[string]cacheEntry{}
	s.mu.Unlock()
}

// Allows implements Authorizer: true when the principal holds any permission of c.
func (s *PermissionService) Allows(ctx context.Context, p AuthenticatedPrincipal, c Check) (bool, error) {
	held, err := s.PermissionsOf(ctx, p.ID())
	if err != nil {
		return false, err
	}
	for _, name := range c.Permissions {
		if _, ok := held[name]; ok {
			return true, nil
		}
	}
	return false, nil
}

// PermissionsOf returns the names of the permissions a principal holds.
func (s *PermissionService) PermissionsOf(ctx context.Context, id string) (map[string]struct{}, error) {
	s.mu.Lock()
	now := s.now()
	opts := s.opts
	tenant, key := "", id
	if opts.TenantScoped && opts.Tenant != nil {
		if tenant = opts.Tenant(ctx); tenant != "" {
			key = id + "\x00" + tenant
		}
	}
	if e, ok := s.cache[key]; ok && e.version == s.version && now.Before(e.expires) {
		s.mu.Unlock()
		return e.permissions, nil
	}
	version := s.version
	s.mu.Unlock()

	roles := db.Table(TablePermissions).
		Join(TableRolePermissions, TableRolePermissions+".permission_id", "=", TablePermissions+".id").
		Join(TableModelHasRoles, TableModelHasRoles+".role_id", "=", TableRolePermissions+".role_id").
		Where(TableModelHasRoles+".model_id", "=", id)
	directQuery := db.Table(TablePermissions).
		Join(TableModelPermissions, TableModelPermissions+".permission_id", "=", TablePermissions+".id").
		Where(TableModelPermissions+".model_id", "=", id)
	if opts.ModelType != "" {
		roles = roles.Where(TableModelHasRoles+".model_type", "=", opts.ModelType)
		directQuery = directQuery.Where(TableModelPermissions+".model_type", "=", opts.ModelType)
	}
	if tenant != "" {
		directQuery = directQuery.Where(TableModelPermissions+"."+opts.TenantColumn, "=", tenant)
	}
	viaRoles, err := roles.Pluck[string](ctx, TablePermissions+".name")
	if err != nil {
		return nil, err
	}
	direct, err := directQuery.Pluck[string](ctx, TablePermissions+".name")
	if err != nil {
		return nil, err
	}
	set := make(map[string]struct{}, len(viaRoles)+len(direct))
	for _, name := range append(viaRoles, direct...) {
		set[name] = struct{}{}
	}

	s.mu.Lock()
	// A flush while the rows were being read must not be undone by storing them.
	if s.version == version {
		s.cache[key] = cacheEntry{permissions: set, expires: now.Add(s.ttl), version: version}
	}
	s.mu.Unlock()
	return set, nil
}
