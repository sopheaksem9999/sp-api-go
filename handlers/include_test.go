package handlers_test

import (
	"context"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

func includeTables() []*schema.TableSchema {
	return []*schema.TableSchema{
		schema.NewTable("authors").Public().Column("name", schema.TypeText).Column("ssn", schema.TypeText).Hidden("ssn").
			Column("tenant_id", schema.TypeNumber).TenantColumn("tenant_id").
			Relation(schema.HasMany("articles", "articles", "author_id")).
			Relation(schema.HasOne("profile", "profiles", "author_id")),
		schema.NewTable("profiles").Public().Column("author_id", schema.TypeNumber).Column("bio", schema.TypeText).
			Column("tenant_id", schema.TypeNumber).TenantColumn("tenant_id").
			Column("internal_note", schema.TypeText).Hidden("internal_note"),
		schema.NewTable("articles").PmsName("article").OwnerColumn("created_by").
			Column("author_id", schema.TypeNumber).Column("title", schema.TypeText).Column("created_by", schema.TypeNumber).
			Column("tenant_id", schema.TypeNumber).TenantColumn("tenant_id").
			Column("deleted_at", schema.TypeTemporal).SoftDeletes(true).
			Relation(schema.BelongsTo("author", "authors", "author_id")).
			Relation(schema.BelongsToMany("topics", "topics", "article_topics", "article_id", "topic_id")).
			Relation(schema.HasMany("notes", "article_notes", "article_id")),
		schema.NewTable("topics").Public().Column("label", schema.TypeText).Column("hidden_flag", schema.TypeText).Hidden("hidden_flag").
			Relation(schema.BelongsToMany("articles", "articles", "article_topics", "topic_id", "article_id")),
		schema.NewTable("article_notes").Public().Column("article_id", schema.TypeNumber).Column("body", schema.TypeText),
	}
}

func includeApp(t *testing.T, grants map[string][]string, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	client := testapp.AutoConfigured(t, includeTables(), func(r *spapi.Registry) {
		r.Authorizer(access.AuthorizerFunc(func(_ context.Context, p access.AuthenticatedPrincipal, c access.Check) (bool, error) {
			for _, want := range c.Permissions {
				for _, have := range grants[p.ID()] {
					if want == have {
						return true, nil
					}
				}
			}
			return false, nil
		}))
	}, with...)
	ctx := client.Context()
	id, ts := "integer primary key autoincrement", "timestamp"
	if db.From(ctx).Dialect() == db.Postgres {
		id = "bigserial primary key"
	}
	for _, ddl := range []string{
		`create table authors (id ` + id + `, name text, ssn text, tenant_id bigint)`,
		`create table profiles (id ` + id + `, author_id bigint, bio text, tenant_id bigint, internal_note text)`,
		`create table articles (id ` + id + `, author_id bigint, title text, created_by bigint, tenant_id bigint, deleted_at ` + ts + `)`,
		`create table topics (id ` + id + `, label text, hidden_flag text)`,
		`create table article_topics (article_id bigint, topic_id bigint)`,
		`create table article_notes (id ` + id + `, article_id bigint, body text)`,
	} {
		if _, err := db.From(ctx).Exec(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	for _, ddl := range []string{
		`insert into authors (id, name, ssn, tenant_id) values (1, 'Ada', '111', 1), (2, 'Bob', '222', 2)`,
		`insert into profiles (id, author_id, bio, tenant_id, internal_note) values (1, 1, 'maths', 1, 'x'), (2, 2, 'ops', 2, 'y')`,
		`insert into articles (id, author_id, title, created_by, tenant_id, deleted_at) values
			(1, 1, 'Engines', 7, 1, null), (2, 1, 'Loops', 8, 1, null), (3, 1, 'Gone', 7, 1, '2026-01-01 00:00:00'), (4, 2, 'Other tenant', 7, 2, null)`,
		`insert into topics (id, label, hidden_flag) values (1, 'math', 'a'), (2, 'code', 'b')`,
		`insert into article_topics (article_id, topic_id) values (1, 1), (1, 2), (2, 2)`,
		`insert into article_notes (id, article_id, body) values (1, 1, 'n1'), (2, 1, 'n2')`,
	} {
		if _, err := db.From(ctx).Exec(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	return client
}

var allGrants = map[string][]string{"1": {"view:article"}, "9": {"viewOwn:article", "view:article"}, "5": {}}

func TestIncludesAllRelationKinds(t *testing.T) {
	client := actingAs(includeApp(t, allGrants), "1")

	res := client.Get("/api/v1/articles/1?with=author(name),topics(label),notes(*)").AssertOK()
	res.AssertJSONPath("data.author.name", "Ada").
		AssertJSONCount("data.topics", 2).
		AssertJSONCount("data.notes", 2).
		AssertJSONMissingPath("data.author.ssn").
		AssertJSONMissingPath("data.topics.0.hidden_flag").
		AssertJSONMissingPath("data.author.id")

	// hasOne + hasMany from the parent side
	client.Get("/api/v1/authors/1?select=name,profile(bio),articles(title)").AssertOK().
		AssertJSONPath("data.profile.bio", "maths").
		AssertJSONMissingPath("data.profile.internal_note").
		AssertJSONMissingPath("data.ssn").
		AssertJSONCount("data.articles", 2) // the soft-deleted one is excluded
}

func TestIncludeOnListAndNested(t *testing.T) {
	client := actingAs(includeApp(t, allGrants), "1")
	res := client.Get("/api/v1/authors?with=articles(title,topics(label))&sortby=id&order=asc").AssertOK()
	res.AssertJSONPath("data.0.name", "Ada").
		AssertJSONCount("data.0.articles", 2)
	body := res.JSON[struct {
		Data []map[string]any `json:"data"`
	}]()
	first := body.Data[0]["articles"].([]any)[0].(map[string]any)
	if first["title"] != "Engines" {
		t.Fatalf("unexpected article %v", first)
	}
	if topics := first["topics"].([]any); len(topics) != 2 {
		t.Fatalf("want 2 nested topics, got %v", topics)
	}
	// dotted path form
	client.Get("/api/v1/articles/1?with=author.profile").AssertOK().AssertJSONPath("data.author.profile.bio", "maths")
	// an author with no articles gets an empty list, a missing hasOne gets null
}

func TestIncludeFilterInsideRelation(t *testing.T) {
	client := actingAs(includeApp(t, allGrants), "1")
	client.Get("/api/v1/authors/1?with=articles(title,title=eq.Loops)").AssertOK().
		AssertJSONCount("data.articles", 1).AssertJSONPath("data.articles.0.title", "Loops")
}

func TestIncludeIgnoresHiddenColumnAndRejectsUnknownRelation(t *testing.T) {
	client := actingAs(includeApp(t, allGrants), "1")
	// PHP selects the hidden column and strips it on output: 200, no ssn.
	client.Get("/api/v1/articles/1?with=author(name,ssn)").AssertOK().
		AssertJSONMissingPath("data.author.ssn").AssertJSONPath("data.author.name", "Ada")
	client.Get("/api/v1/articles/1?with=nope(*)").AssertStatus(422)
}

func TestIncludeScopesRelatedReadsByTenantAndViewOwn(t *testing.T) {
	client := includeApp(t, allGrants, laraveltest.Env(map[string]string{"SP_ENABLE_TENANT_ID": "true"}))
	one := actingAs(client, "1").WithHeader("X-Tenant-ID", "1")
	// the profile of tenant 2's author never shows under tenant 1
	one.Get("/api/v1/authors?with=profile(bio)&sortby=id&order=asc").AssertOK().
		AssertJSONCount("data", 1).AssertJSONPath("data.0.profile.bio", "maths")
	two := actingAs(client, "1").WithHeader("X-Tenant-ID", "2")
	two.Get("/api/v1/authors/1").AssertNotFound()

	// view-own on the related table: user 9 holds viewOwn:article, owner column created_by
	own := actingAs(client, "9").WithHeader("X-Tenant-ID", "1")
	own.Get("/api/v1/authors/1?with=articles(title)").AssertOK().AssertJSONCount("data.articles", 0)
	if _, err := db.From(client.Context()).Exec(client.Context(), `update articles set created_by = 9 where id = 2`); err != nil {
		t.Fatal(err)
	}
	own.Get("/api/v1/authors/1?with=articles(title)").AssertOK().
		AssertJSONCount("data.articles", 1).AssertJSONPath("data.articles.0.title", "Loops")
}

func TestIncludeNeedsViewPermissionOnTheRelatedTable(t *testing.T) {
	client := includeApp(t, map[string][]string{"3": {}})
	// authors is public; articles needs view:article, which user 3 lacks
	actingAs(client, "3").Get("/api/v1/authors/1?with=articles(title)").AssertStatus(403)
	actingAs(client, "3").Get("/api/v1/authors/1").AssertOK()
}

// PHP applies OwnRecordsScope inside the EXISTS subquery of a relation filter
// (QueryBuilderFiltersUtils), so a viewOwn holder cannot learn through
// `articles.title=eq.Loops` that somebody else's article exists.
func TestRelationFilterIsScopedByViewOwnOnTheRelatedTable(t *testing.T) {
	client := includeApp(t, allGrants)
	// article 2 ("Loops") belongs to user 8; user 9 owns none, user 1 is unrestricted
	actingAs(client, "1").Get("/api/v1/authors?articles.title=eq.Loops").AssertOK().AssertJSONCount("data", 1)
	actingAs(client, "9").Get("/api/v1/authors?articles.title=eq.Loops").AssertOK().AssertJSONCount("data", 0)
	if _, err := db.From(client.Context()).Exec(client.Context(), `update articles set created_by = 9 where id = 2`); err != nil {
		t.Fatal(err)
	}
	actingAs(client, "9").Get("/api/v1/authors?articles.title=eq.Loops").AssertOK().AssertJSONCount("data", 1)
}

// PHP scopes nested writes by the caller's own-records restriction on the child
// table (NestedRelationshipWriteScopingTest): a child the caller does not own
// cannot be edited, deleted or attached through its parent.
func TestNestedWritesCannotTouchChildrenTheCallerDoesNotOwn(t *testing.T) {
	client := includeApp(t, allGrants)
	own := actingAs(client, "9")
	// articles 1 and 2 belong to users 7 and 8; user 9 owns none of them
	own.PatchJSON("/api/v1/authors/1", map[string]any{"articles": []any{map[string]any{"id": 2, "title": "HIJACKED"}}})
	own.PatchJSON("/api/v1/authors/1", map[string]any{"articles": []any{map[string]any{"id": 2, "_delete": true}}})
	own.PatchJSON("/api/v1/topics/2", map[string]any{"label": "code", "articles": []any{1}}).AssertStatus(422)
	client.AssertDatabaseHas("articles", map[string]any{"id": 2, "title": "Loops"})
	client.AssertDatabaseHas("articles", map[string]any{"id": 2, "deleted_at": nil})
	if _, err := db.From(client.Context()).Exec(client.Context(), `update articles set created_by = 9 where id = 2`); err != nil {
		t.Fatal(err)
	}
	own.PatchJSON("/api/v1/authors/1", map[string]any{"articles": []any{map[string]any{"id": 2, "title": "Mine now"}}}).AssertOK()
	client.AssertDatabaseHas("articles", map[string]any{"id": 2, "title": "Mine now"})
	// the unrestricted user is unaffected
	actingAs(client, "1").PatchJSON("/api/v1/authors/1", map[string]any{"articles": []any{map[string]any{"id": 1, "title": "Engines II"}}}).AssertOK()
}
