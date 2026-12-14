package access_test

import (
	"context"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

func permissionApp(t *testing.T) *laraveltest.Client {
	t.Helper()
	pivot := func(name, fk string) *schema.TableSchema {
		return schema.NewTable(name).Column("model_type", schema.TypeText).Column("model_id", schema.TypeText).
			Column(fk, schema.TypeNumber).Public()
	}
	tables := []*schema.TableSchema{pivot("sp_model_permissions", "permission_id"), pivot("sp_model_has_roles", "role_id")}
	client := testapp.AutoConfigured(t, tables, func(r *spapi.Registry) { r.BuiltinPermissions() })
	testapp.CreatePermissionTables(t, client)
	return client
}

func exec(t *testing.T, ctx context.Context, sql string, args ...any) {
	t.Helper()
	if _, err := db.From(ctx).Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

func seedPermissions(t *testing.T, ctx context.Context) {
	exec(t, ctx, `insert into sp_permissions (id, name, guard_name) values (1, 'view:post', 'api'), (2, 'create:post', 'api'), (3, 'update:post', 'api')`)
	exec(t, ctx, `insert into sp_roles (id, name, "key", guard_name) values (10, 'Editor', 'editor', 'api')`)
	exec(t, ctx, `insert into sp_role_permissions (role_id, permission_id) values (10, 1), (10, 2)`)
	exec(t, ctx, `insert into sp_model_has_roles (model_type, model_id, role_id) values ('user', '7', 10)`)
	exec(t, ctx, `insert into sp_model_permissions (model_type, model_id, permission_id) values ('user', '8', 3)`)
}

func can(t *testing.T, svc *access.PermissionService, ctx context.Context, id, permission string) bool {
	t.Helper()
	ok, err := svc.Allows(ctx, access.NewPrincipal(id), access.Check{Permissions: []string{permission}})
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestPermissionServiceGrantsThroughRolesAndDirectly(t *testing.T) {
	client := permissionApp(t)
	ctx := client.Context()
	seedPermissions(t, ctx)
	svc := spapi.From(ctx).Permissions()
	if !can(t, svc, ctx, "7", "view:post") || !can(t, svc, ctx, "7", "create:post") {
		t.Fatal("role permissions must be granted")
	}
	if can(t, svc, ctx, "7", "update:post") {
		t.Fatal("a permission outside the role must not be granted")
	}
	if !can(t, svc, ctx, "8", "update:post") || can(t, svc, ctx, "8", "view:post") {
		t.Fatal("direct permissions must be granted, and only those")
	}
	if can(t, svc, ctx, "999", "view:post") {
		t.Fatal("a principal without grants has no permission")
	}
}

func TestPermissionCacheServesUntilFlushed(t *testing.T) {
	client := permissionApp(t)
	ctx := client.Context()
	seedPermissions(t, ctx)
	svc := spapi.From(ctx).Permissions()
	if can(t, svc, ctx, "8", "view:post") {
		t.Fatal("precondition")
	}
	exec(t, ctx, `insert into sp_model_permissions (model_type, model_id, permission_id) values ('user', '8', 1)`)
	if can(t, svc, ctx, "8", "view:post") {
		t.Fatal("the cached answer must be served until a flush")
	}
	svc.Flush()
	if !can(t, svc, ctx, "8", "view:post") {
		t.Fatal("after Flush the new grant must be visible")
	}
}

func TestCacheExpiresAfterTheTTL(t *testing.T) {
	client := permissionApp(t)
	ctx := client.Context()
	seedPermissions(t, ctx)
	now := time.Now()
	svc := access.NewPermissionService(time.Minute)
	svc.SetClock(func() time.Time { return now })
	if can(t, svc, ctx, "8", "view:post") {
		t.Fatal("precondition")
	}
	exec(t, ctx, `insert into sp_model_permissions (model_type, model_id, permission_id) values ('user', '8', 1)`)
	now = now.Add(2 * time.Minute)
	if !can(t, svc, ctx, "8", "view:post") {
		t.Fatal("an expired entry must be reloaded")
	}
}

func TestCommittedWriteToAPermissionTableFlushesTheCache(t *testing.T) {
	client := permissionApp(t)
	ctx := client.Context()
	seedPermissions(t, ctx)
	svc := spapi.From(ctx).Permissions()
	if can(t, svc, ctx, "8", "view:post") {
		t.Fatal("precondition")
	}
	client.PostJSON("/api/v1/sp_model_permissions", map[string]any{"model_type": "user", "model_id": "8", "permission_id": 1}).AssertOK()
	if !can(t, svc, ctx, "8", "view:post") {
		t.Fatal("a committed write through the API must flush the permission cache")
	}
}

func TestRolledBackWriteDoesNotFlushTheCache(t *testing.T) {
	client := permissionApp(t)
	ctx := client.Context()
	seedPermissions(t, ctx)
	svc := spapi.From(ctx).Permissions()
	can(t, svc, ctx, "8", "view:post") // load the cache
	exec(t, ctx, `insert into sp_model_permissions (model_type, model_id, permission_id) values ('user', '8', 1)`)
	// A host transaction that rolls back after the package write inside it.
	_ = db.Transaction(ctx, func(ctx context.Context) error {
		t := spapi.From(ctx).Tables()
		table, _ := t.Get("sp_model_permissions")
		_, _ = spapi.From(ctx).Records().Create(ctx, table, crudCaller(), map[string]any{"model_type": "user", "model_id": "9", "permission_id": 2})
		return context.Canceled
	})
	if can(t, svc, ctx, "8", "view:post") {
		t.Fatal("a rolled-back write must not flush: the stale cached answer is still served")
	}
}

// PHP matches assignments on the user model's class (`model_type`) and, with
// `permissions.tenant_scoped`, filters the user's direct permissions by the
// pivot tenant when a tenant is known (HasRoles::applyTenantScope); the roles
// query of PermissionRegistrar::resolveUserPermissions has no tenant clause.
// Go matches on model_id alone by default; SP_PERMISSIONS_MODEL_TYPE and
// SP_PERMISSION_TENANT_SCOPED opt in to the PHP rules.
func TestPermissionServiceModelType(t *testing.T) {
	client := permissionApp(t)
	ctx := client.Context()
	seedPermissions(t, ctx)
	exec(t, ctx, `insert into sp_model_has_roles (model_type, model_id, role_id) values ('App\Models\Admin', '7', 10), ('App\Models\Admin', '9', 10)`)
	exec(t, ctx, `update sp_model_has_roles set model_type = 'App\Models\User' where model_type = 'user'`)
	loose := access.NewPermissionService(time.Minute)
	if !can(t, loose, ctx, "9", "view:post") {
		t.Fatal("without a model type, id alone matches (the default)")
	}
	strict := access.NewPermissionService(time.Minute)
	strict.Configure(access.PermissionOptions{ModelType: `App\Models\User`})
	if !can(t, strict, ctx, "7", "view:post") {
		t.Fatal("a user of the configured model type keeps the role")
	}
	if can(t, strict, ctx, "9", "view:post") {
		t.Fatal("an assignment of another model type must not grant")
	}
}

func TestPermissionServiceTenantScopedDirectPermissions(t *testing.T) {
	client := permissionApp(t)
	ctx := client.Context()
	seedPermissions(t, ctx)
	exec(t, ctx, `delete from sp_model_permissions`)
	exec(t, ctx, `insert into sp_model_permissions (model_type, model_id, permission_id, tenant_id) values ('user', '8', 3, '1'), ('user', '8', 1, '2'), ('user', '8', 2, null)`)
	exec(t, ctx, `update sp_model_has_roles set tenant_id = '2' where model_id = '7'`)
	var tenant string
	svc := access.NewPermissionService(time.Minute)
	svc.Configure(access.PermissionOptions{TenantScoped: true, TenantColumn: "tenant_id", Tenant: func(context.Context) string { return tenant }})

	tenant = "1"
	if !can(t, svc, ctx, "8", "update:post") || can(t, svc, ctx, "8", "view:post") || can(t, svc, ctx, "8", "create:post") {
		t.Fatal("tenant 1 holds only its own direct assignment")
	}
	tenant = "2"
	if can(t, svc, ctx, "8", "update:post") || !can(t, svc, ctx, "8", "view:post") {
		t.Fatal("tenant 2 holds only its own direct assignment, and the cache is per tenant")
	}
	// the roles query has no tenant clause in PHP: the role of tenant 2 still grants under tenant 1
	tenant = "1"
	if !can(t, svc, ctx, "7", "view:post") {
		t.Fatal("role assignments are not filtered by tenant (PHP)")
	}
	// no tenant known: no filter
	tenant = ""
	if !can(t, svc, ctx, "8", "update:post") || !can(t, svc, ctx, "8", "view:post") {
		t.Fatal("without a tenant nothing is filtered")
	}
	// off by default
	plain := access.NewPermissionService(time.Minute)
	tenant = "1"
	if !can(t, plain, ctx, "8", "view:post") {
		t.Fatal("tenant scoping is off unless configured")
	}
}

func TestPermissionOptionsComeFromTheEnvironment(t *testing.T) {
	pivot := func(name, fk string) *schema.TableSchema {
		return schema.NewTable(name).Column("model_type", schema.TypeText).Column("model_id", schema.TypeText).
			Column(fk, schema.TypeNumber).Public()
	}
	tables := []*schema.TableSchema{pivot("sp_model_permissions", "permission_id"), pivot("sp_model_has_roles", "role_id")}
	client := testapp.AutoConfigured(t, tables, func(r *spapi.Registry) { r.BuiltinPermissions() },
		laraveltest.Env(map[string]string{"SP_PERMISSIONS_MODEL_TYPE": "App\\Models\\User"}))
	testapp.CreatePermissionTables(t, client)
	ctx := client.Context()
	seedPermissions(t, ctx)
	exec(t, ctx, `update sp_model_has_roles set model_type = 'App\Models\User' where model_id = '7'`)
	exec(t, ctx, `insert into sp_model_has_roles (model_type, model_id, role_id) values ('other', '9', 10)`)
	svc := spapi.From(ctx).Permissions()
	if !can(t, svc, ctx, "7", "view:post") || can(t, svc, ctx, "9", "view:post") {
		t.Fatal("SP_PERMISSIONS_MODEL_TYPE must restrict the built-in service to that model type")
	}
}
