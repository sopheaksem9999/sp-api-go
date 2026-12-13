package access_test

import (
	"context"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	spapi "github.com/sopheak/sp-api-go"
	"github.com/sopheak/sp-api-go/access"
	"github.com/sopheak/sp-api-go/internal/testapp"
	"github.com/sopheak/sp-api-go/schema"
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
