package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/modules/rpc"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

var userGrants = map[string][]string{
	"1": {"view:post", "create:post", "update:post", "delete:post", "restore:post", "force_delete:post"},
	"2": {"viewOwn:post", "view:post", "create:post", "update:post", "delete:post", "restore:post", "force_delete:post"},
	"3": {"view:post"},
	"4": {"create:post"},
	"5": {},
	"6": {"view:post", "export:post"},
}

func posts() *schema.TableSchema {
	return schema.NewTable("posts").
		Column("title", schema.TypeText).Column("user_id", schema.TypeNumber).
		Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal).Column("deleted_at", schema.TypeTemporal).
		PmsName("post").OwnerColumn("user_id").SoftDeletes(true).Required("title")
}

func news() *schema.TableSchema { // read-public, write needs auth, no pmsName
	return schema.NewTable("news").Column("title", schema.TypeText).AuthRead(false)
}

func secureApp(t *testing.T, extra ...func(*spapi.Registry)) *laraveltest.Client {
	t.Helper()
	tables := []*schema.TableSchema{posts(), news()}
	client := testapp.AutoConfigured(t, tables, func(r *spapi.Registry) {
		r.Authorizer(access.AuthorizerFunc(func(_ context.Context, p access.AuthenticatedPrincipal, c access.Check) (bool, error) {
			if p.ID() == "broken" {
				return false, errors.New(`pq: relation "sp_permissions" does not exist`)
			}
			for _, want := range c.Permissions {
				for _, have := range userGrants[p.ID()] {
					if want == have {
						return true, nil
					}
				}
			}
			return false, nil
		}))
		r.SuperAdmin(func(_ context.Context, p access.AuthenticatedPrincipal) bool { return p.ID() == "root" })
		r.RegisterGlobalRPC("export", func(*rpc.Context) (any, error) { return "csv", nil }, rpc.Public(), rpc.Permissions("export:post"))
		for _, fn := range extra {
			fn(r)
		}
	})
	pg := db.From(client.Context()).Dialect() == db.Postgres
	id, ts := "integer primary key autoincrement", "timestamp"
	if pg {
		id = "bigserial primary key"
	}
	ctx := client.Context()
	for _, ddl := range []string{
		`create table posts (id ` + id + `, title text not null, user_id bigint, created_at ` + ts + `, updated_at ` + ts + `, deleted_at ` + ts + `)`,
		`create unique index posts_title_unique on posts (title)`,
		`create table news (id ` + id + `, title text)`,
	} {
		if _, err := db.From(ctx).Exec(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	return client
}

func seedPost(t *testing.T, client *laraveltest.Client, title string, owner int) {
	t.Helper()
	ctx := client.Context()
	if _, err := db.From(ctx).Exec(ctx, `insert into posts (title, user_id) values (?, ?)`, title, owner); err != nil {
		t.Fatal(err)
	}
}

func postID(t *testing.T, client *laraveltest.Client, title string) int64 {
	t.Helper()
	ctx := client.Context()
	id, err := db.Table("posts").Where("title", "=", title).Value[int64](ctx, "id")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestGuestGets401OnEveryAuthenticatedRoute(t *testing.T) {
	client := secureApp(t)
	seedPost(t, client, "a", 1)
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/v1/posts", ""}, {"GET", "/api/v1/posts/1", ""}, {"POST", "/api/v1/posts", `{"title":"x"}`},
		{"PUT", "/api/v1/posts/1", `{"title":"x"}`}, {"PATCH", "/api/v1/posts/1", `{"title":"x"}`}, {"DELETE", "/api/v1/posts/1", ""},
		{"POST", "/api/v1/posts/1/restore", ""}, {"DELETE", "/api/v1/posts/1/force", ""}, {"DELETE", "/api/v1/posts/1?force=true", ""},
		{"POST", "/api/v1/posts/upsert?match_on=title", `{"title":"x"}`}, {"POST", "/api/v1/posts/bulk", `[]`},
		{"POST", "/api/v1/posts/bulk/create", `[{"title":"x"}]`}, {"POST", "/api/v1/news", `{"title":"x"}`},
	} {
		res := client.Do(request(t, c.method, c.path, c.body))
		res.AssertStatus(401).AssertJSONPath("error_code", float64(10002)).AssertJSONPath("message", "Unauthenticated")
	}
	client.Get("/api/v1/news").AssertOK() // isAuthRead=false
	client.AssertDatabaseCount("posts", 1)
}

func request(t *testing.T, method, path, body string) *http.Request {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func TestAuthenticatedWithoutPermissionGets403(t *testing.T) {
	client := secureApp(t)
	seedPost(t, client, "a", 1)
	u := actingAs(client, "5")
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/v1/posts", ""}, {"GET", "/api/v1/posts/1", ""}, {"POST", "/api/v1/posts", `{"title":"x"}`},
		{"PUT", "/api/v1/posts/1", `{"title":"x"}`}, {"DELETE", "/api/v1/posts/1", ""},
		{"POST", "/api/v1/posts/1/restore", ""}, {"DELETE", "/api/v1/posts/1/force", ""},
		{"POST", "/api/v1/posts/upsert?match_on=title", `{"title":"x"}`}, {"POST", "/api/v1/posts/bulk/delete", `[{"id":1}]`},
	} {
		u.Do(request(t, c.method, c.path, c.body)).AssertStatus(403).
			AssertJSONPath("error_code", float64(10008)).AssertJSONPath("message", "Forbidden")
	}
	client.AssertDatabaseCount("posts", 1)
	client.AssertDatabaseHas("posts", map[string]any{"title": "a"})
}

func TestEachActionNeedsItsOwnPermission(t *testing.T) {
	client := secureApp(t)
	seedPost(t, client, "a", 1)
	actingAs(client, "3").Get("/api/v1/posts").AssertOK().AssertJSONCount("data", 1)
	actingAs(client, "3").PostJSON("/api/v1/posts", map[string]any{"title": "x"}).AssertStatus(403)
	actingAs(client, "4").PostJSON("/api/v1/posts", map[string]any{"title": "x"}).AssertOK()
	actingAs(client, "4").Get("/api/v1/posts").AssertStatus(403)
	// upsert needs create AND update
	actingAs(client, "4").PostJSON("/api/v1/posts/upsert?match_on=title", map[string]any{"title": "y"}).AssertStatus(403)
	actingAs(client, "1").PostJSON("/api/v1/posts/upsert?match_on=title", map[string]any{"title": "y"}).AssertOK()
	// mixed bulk needs create, update and delete
	actingAs(client, "4").PostJSON("/api/v1/posts/bulk", []map[string]any{{"title": "z"}}).AssertStatus(403)
	actingAs(client, "1").PostJSON("/api/v1/posts/bulk", []map[string]any{{"title": "z", "operation": "create"}}).AssertOK()
	// typed bulk needs its own action
	actingAs(client, "3").PostJSON("/api/v1/posts/bulk/create", []map[string]any{{"title": "q"}}).AssertStatus(403)
	actingAs(client, "4").PostJSON("/api/v1/posts/bulk/create", []map[string]any{{"title": "q"}}).AssertOK()
	// delete, restore, force are independent permissions
	id := postID(t, client, "a")
	only := func(perm string) *laraveltest.Client {
		userGrants["only-"+perm] = []string{perm}
		return actingAs(client, "only-"+perm)
	}
	defer func() {
		for k := range userGrants {
			if strings.HasPrefix(k, "only-") {
				delete(userGrants, k)
			}
		}
	}()
	url := fmt.Sprintf("/api/v1/posts/%d", id)
	only("update:post").Delete(url).AssertStatus(403)
	only("delete:post").Delete(url).AssertOK()
	only("delete:post").PostJSON(url+"/restore", nil).AssertStatus(403)
	only("restore:post").PostJSON(url+"/restore", nil).AssertOK()
	only("delete:post").Delete(url + "/force").AssertStatus(403)
	only("delete:post").Delete(url + "?force=true").AssertStatus(403)
	only("force_delete:post").Delete(url + "/force").AssertOK()
	client.AssertDatabaseMissing("posts", map[string]any{"title": "a"})
}

func TestSuperAdminPassesEveryPermissionCheck(t *testing.T) {
	client := secureApp(t)
	seedPost(t, client, "a", 1)
	root := actingAs(client, "root")
	root.Get("/api/v1/posts").AssertOK().AssertJSONCount("data", 1)
	root.PostJSON("/api/v1/posts", map[string]any{"title": "x"}).AssertOK()
}

func TestAuthorizerFailureIsAGeneric500(t *testing.T) {
	client := secureApp(t)
	res := actingAs(client, "broken").Get("/api/v1/posts").AssertStatus(500)
	body := res.Body
	for _, leak := range []string{"sp_permissions", "pq:", "does not exist", ".go"} {
		if strings.Contains(body, leak) {
			t.Fatalf("500 leaks %q: %s", leak, body)
		}
	}
	res.AssertJSONPath("error_code", float64(10010))
}

func TestViewOwnScopesListShowUpdateAndDelete(t *testing.T) {
	client := secureApp(t)
	seedPost(t, client, "mine", 2)
	seedPost(t, client, "theirs", 3)
	mine, theirs := postID(t, client, "mine"), postID(t, client, "theirs")
	u := actingAs(client, "2")

	u.Get("/api/v1/posts").AssertOK().AssertJSONCount("data", 1).AssertJSONPath("data.0.title", "mine")
	u.Get("/api/v1/posts?title=eq.theirs").AssertOK().AssertJSONCount("data", 0)
	u.Get(fmt.Sprintf("/api/v1/posts/%d", mine)).AssertOK()

	missing := u.Get("/api/v1/posts/987654").AssertNotFound()
	foreign := u.Get(fmt.Sprintf("/api/v1/posts/%d", theirs)).AssertNotFound()
	if missing.Body == "" || normalize(missing.Body) != normalize(foreign.Body) {
		t.Fatalf("a foreign row must look exactly like a missing one:\n%s\n%s", foreign.Body, missing.Body)
	}

	u.PatchJSON(fmt.Sprintf("/api/v1/posts/%d", theirs), map[string]any{"title": "hacked"}).AssertNotFound()
	u.Delete(fmt.Sprintf("/api/v1/posts/%d", theirs)).AssertNotFound()
	u.Delete(fmt.Sprintf("/api/v1/posts/%d/force", theirs)).AssertNotFound()
	client.AssertDatabaseHas("posts", map[string]any{"title": "theirs"})
	u.PatchJSON(fmt.Sprintf("/api/v1/posts/%d", mine), map[string]any{"title": "mine2"}).AssertOK()
	u.Delete(fmt.Sprintf("/api/v1/posts/%d", mine)).AssertOK()
}

func normalize(body string) string {
	// request ids and timestamps differ between calls
	var v map[string]any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		return body
	}
	delete(v, "meta")
	out, _ := json.Marshal(v)
	return string(out)
}

func TestViewOwnRestoreAndBulkStayInsideTheOwnRows(t *testing.T) {
	client := secureApp(t)
	seedPost(t, client, "mine", 2)
	seedPost(t, client, "theirs", 3)
	mine, theirs := postID(t, client, "mine"), postID(t, client, "theirs")
	for _, id := range []int64{mine, theirs} {
		client.Delete(fmt.Sprintf("/api/v1/posts/%d", id)).AssertStatus(401)
	}
	root := actingAs(client, "root")
	root.Delete(fmt.Sprintf("/api/v1/posts/%d", theirs)).AssertOK()
	u := actingAs(client, "2")
	u.PostJSON(fmt.Sprintf("/api/v1/posts/%d/restore", theirs), nil).AssertNotFound()
	ctx := client.Context()
	n, err := db.Table("posts").WhereNotNull("deleted_at").Count(ctx)
	if err != nil || n != 1 {
		t.Fatalf("the foreign row must stay deleted: %d %v", n, err)
	}
}

func TestViewOwnBulkUpdateAndDeleteSkipOrRefuseForeignRows(t *testing.T) {
	client := secureApp(t)
	seedPost(t, client, "mine", 2)
	seedPost(t, client, "theirs", 3)
	mine, theirs := postID(t, client, "mine"), postID(t, client, "theirs")
	u := actingAs(client, "2")
	u.PostJSON("/api/v1/posts/bulk/update", []map[string]any{{"id": theirs, "title": "x"}}).AssertUnprocessable()
	u.PostJSON("/api/v1/posts/bulk/delete", []map[string]any{{"id": theirs}}).AssertOK()
	if n, _ := db.Table("posts").WhereNotNull("deleted_at").Count(client.Context()); n != 0 {
		t.Fatalf("a foreign row must not be deleted by bulk, %d deleted", n)
	}
	u.PostJSON("/api/v1/posts/bulk/update", []map[string]any{{"id": mine, "title": "mine2"}}).AssertOK()
}

func TestViewOwnUpsertCannotOverwriteAForeignRow(t *testing.T) {
	client := secureApp(t)
	seedPost(t, client, "mine", 2)
	seedPost(t, client, "theirs", 3)
	u := actingAs(client, "2")
	u.PostJSON("/api/v1/posts/upsert?match_on=title", map[string]any{"title": "theirs", "user_id": 2}).AssertStatus(403).
		AssertJSONPath("error_code", float64(10008))
	client.AssertDatabaseHas("posts", map[string]any{"title": "theirs", "user_id": float64(3)})
	u.PostJSON("/api/v1/posts/upsert?match_on=title", map[string]any{"title": "mine", "user_id": 2}).AssertOK()
	// a foreign row named by primary key is refused too, even with another match key
	theirs := postID(t, client, "theirs")
	u.PostJSON("/api/v1/posts/upsert?match_on=title", map[string]any{"id": theirs, "title": "fresh", "user_id": 2}).AssertStatus(403)
	// bulk upsert is refused the same way
	u.PostJSON("/api/v1/posts/bulk/upsert?match_on=title", []map[string]any{{"title": "theirs", "user_id": 2}}).AssertStatus(403)
}

func TestViewOwnDoesNotRestrictCreateOrUsersWithoutIt(t *testing.T) {
	client := secureApp(t)
	seedPost(t, client, "theirs", 3)
	actingAs(client, "2").PostJSON("/api/v1/posts", map[string]any{"title": "for-someone-else", "user_id": 9}).AssertOK().
		AssertJSONPath("data.user_id", float64(9))
	actingAs(client, "1").Get("/api/v1/posts").AssertOK().AssertJSONCount("data", 2)
	actingAs(client, "root").Get("/api/v1/posts").AssertOK().AssertJSONCount("data", 2)
	actingAs(client, "2").Get("/api/v1/posts").AssertOK().AssertJSONCount("data", 0)
}

func TestOwnerColumnFallsBackToUserstampColumns(t *testing.T) {
	tbl := schema.NewTable("notes2").Column("body", schema.TypeText).Column("created_by", schema.TypeNumber).PmsName("note")
	client := testapp.AutoConfigured(t, []*schema.TableSchema{tbl}, func(r *spapi.Registry) {
		r.Authorizer(access.AuthorizerFunc(func(_ context.Context, _ access.AuthenticatedPrincipal, c access.Check) (bool, error) {
			return true, nil
		}))
	})
	ctx := client.Context()
	id := "integer primary key autoincrement"
	if db.From(ctx).Dialect() == db.Postgres {
		id = "bigserial primary key"
	}
	if _, err := db.From(ctx).Exec(ctx, `create table notes2 (id `+id+`, body text, created_by bigint)`); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		body  string
		owner int
	}{{"a", 2}, {"b", 3}} {
		if _, err := db.From(ctx).Exec(ctx, `insert into notes2 (body, created_by) values (?, ?)`, row.body, row.owner); err != nil {
			t.Fatal(err)
		}
	}
	// the authorizer grants everything, including viewOwn: the user is restricted to created_by = 2
	actingAs(client, "2").Get("/api/v1/notes2").AssertOK().AssertJSONCount("data", 1).AssertJSONPath("data.0.body", "a")
}

func TestRPCPermissionsGoThroughTheAuthorizer(t *testing.T) {
	client := secureApp(t)
	client.Get("/api/v1/rpc/export").AssertStatus(401)
	actingAs(client, "3").Get("/api/v1/rpc/export").AssertStatus(403).AssertJSONPath("error_code", float64(10008))
	actingAs(client, "6").Get("/api/v1/rpc/export").AssertOK().AssertJSONPath("data", "csv")
	actingAs(client, "root").Get("/api/v1/rpc/export").AssertOK()
}

func TestExplicitAuthorizeRPCHookWinsOverTheAuthorizer(t *testing.T) {
	client := secureApp(t, func(r *spapi.Registry) {
		r.AuthorizeRPC(func(_ context.Context, actor string, _ []string) bool { return actor == "3" })
	})
	actingAs(client, "3").Get("/api/v1/rpc/export").AssertOK()
	actingAs(client, "6").Get("/api/v1/rpc/export").AssertStatus(403)
}
