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
// Assignments are matched on model_id alone: model_type, which PHP fills with
// the user model's class name, is not consulted. The tables are not
// tenant-scoped (PHP `permissions.tenant_scoped` is not ported).
type PermissionService struct {
	ttl time.Duration

	mu      sync.Mutex
	now     func() time.Time
	version uint64
	cache   map[string]cacheEntry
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
	if e, ok := s.cache[id]; ok && e.version == s.version && now.Before(e.expires) {
		s.mu.Unlock()
		return e.permissions, nil
	}
	version := s.version
	s.mu.Unlock()

	viaRoles, err := db.Table(TablePermissions).
		Join(TableRolePermissions, TableRolePermissions+".permission_id", "=", TablePermissions+".id").
		Join(TableModelHasRoles, TableModelHasRoles+".role_id", "=", TableRolePermissions+".role_id").
		Where(TableModelHasRoles+".model_id", "=", id).
		Pluck[string](ctx, TablePermissions+".name")
	if err != nil {
		return nil, err
	}
	direct, err := db.Table(TablePermissions).
		Join(TableModelPermissions, TableModelPermissions+".permission_id", "=", TablePermissions+".id").
		Where(TableModelPermissions+".model_id", "=", id).
		Pluck[string](ctx, TablePermissions+".name")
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
		s.cache[id] = cacheEntry{permissions: set, expires: now.Add(s.ttl), version: version}
	}
	s.mu.Unlock()
	return set, nil
}
