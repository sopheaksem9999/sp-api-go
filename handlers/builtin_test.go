package handlers_test

import (
	"testing"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
)

// The permissions module serves sp_permissions and sp_roles over the CRUD
// routes: roles are full CRUD, permissions are read and update only, and a role
// takes its permissions through the `permissions` relation.
func TestBuiltinPermissionTablesAreServedOverCRUD(t *testing.T) {
	client := testapp.AutoConfigured(t, nil, func(r *spapi.Registry) {
		r.BuiltinPermissions()
		r.Authorizer(access.AllowAll)
	})
	testapp.CreatePermissionTables(t, client)
	client = actingAs(client, "1")

	perm := create(t, client, "sp_roles", map[string]any{"name": "editors"}) // roles: create
	if perm["name"] != "editors" {
		t.Fatalf("unexpected role %v", perm)
	}
	// permissions cannot be created or deleted through the API
	client.PostJSON("/api/v1/sp_permissions", map[string]any{"name": "x:y", "guard_name": "api"}).AssertStatus(403)
	client.Get("/api/v1/sp_permissions").AssertOK()
	client.Get("/api/v1/sp_roles").AssertOK().AssertJSONCount("data", 1)
}
