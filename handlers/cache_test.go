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
	"github.com/sopheaksem9999/sp-api-go/triggers"
)

func cacheTables() []*schema.TableSchema {
	stamps := func(t *schema.TableSchema) *schema.TableSchema {
		return t.Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal)
	}
	return []*schema.TableSchema{
		stamps(schema.NewTable("ledgers")).PmsName("ledger").OwnerColumn("created_by").Cache(true).
			Column("title", schema.TypeText).Column("created_by", schema.TypeNumber).
			Column("tenant_id", schema.TypeNumber).TenantColumn("tenant_id").Required("title"),
		stamps(schema.NewTable("uncached")).Public().Column("title", schema.TypeText).Required("title"),
	}
}

type failingTrigger struct{ triggers.Base }

func (failingTrigger) AfterCreate(context.Context, triggers.TriggerContext, map[string]any) error {
	return context.DeadlineExceeded
}

func cacheApp(t *testing.T, env map[string]string, extra ...func(*spapi.Registry)) *laraveltest.Client {
	t.Helper()
	vars := map[string]string{"SP_LARAVEL_API_CACHE_API": "true", "SP_ENABLE_TENANT_ID": "true"}
	for k, v := range env {
		vars[k] = v
	}
	client := testapp.AutoConfigured(t, cacheTables(), func(r *spapi.Registry) {
		r.Authorizer(access.AuthorizerFunc(func(_ context.Context, p access.AuthenticatedPrincipal, c access.Check) (bool, error) {
			grants := map[string][]string{"1": {"view:ledger", "create:ledger", "update:ledger"}, "9": {"viewOwn:ledger", "view:ledger", "create:ledger"}}
			for _, want := range c.Permissions {
				for _, have := range grants[p.ID()] {
					if want == have {
						return true, nil
					}
				}
			}
			return false, nil
		}))
		for _, fn := range extra {
			fn(r)
		}
	}, laraveltest.Env(vars))
	ctx := client.Context()
	id, ts := "integer primary key autoincrement", "timestamp"
	if db.From(ctx).Dialect() == db.Postgres {
		id = "bigserial primary key"
	}
	for _, ddl := range []string{
		`create table ledgers (id ` + id + `, title text not null, created_by bigint, tenant_id bigint, created_at ` + ts + `, updated_at ` + ts + `)`,
		`create table uncached (id ` + id + `, title text not null, created_at ` + ts + `, updated_at ` + ts + `)`,
	} {
		if _, err := db.From(ctx).Exec(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	return client
}

type cacheMeta struct {
	Meta struct {
		Debug struct {
			CacheStats map[string]float64 `json:"cache_stats"`
		} `json:"debug"`
	} `json:"meta"`
	Data []map[string]any `json:"data"`
}

func debugList(t *testing.T, c *laraveltest.Client, url string) cacheMeta {
	t.Helper()
	return c.WithHeader("X-Debug", "true").Get(url).AssertOK().JSON[cacheMeta]()
}

func TestAListIsServedFromTheCacheUntilAWriteBumpsTheVersion(t *testing.T) {
	client := actingAs(cacheApp(t, nil), "1").WithHeader("X-Tenant-ID", "1")
	create(t, client, "ledgers", map[string]any{"title": "first"})

	miss := debugList(t, client, "/api/v1/ledgers")
	if miss.Meta.Debug.CacheStats["cache_misses"] != 1 || miss.Meta.Debug.CacheStats["cache_puts"] != 1 || len(miss.Data) != 1 {
		t.Fatalf("first read must miss and store: %+v", miss)
	}
	// change the row behind the cache's back: a hit still serves the old rows
	if _, err := db.From(client.Context()).Exec(client.Context(), `update ledgers set title = 'sneaky'`); err != nil {
		t.Fatal(err)
	}
	hit := debugList(t, client, "/api/v1/ledgers")
	if hit.Meta.Debug.CacheStats["cache_hits"] != 1 || hit.Data[0]["title"] != "first" {
		t.Fatalf("second read must hit and serve the cached rows: %+v", hit)
	}
	// a committed write through the API bumps the version
	create(t, client, "ledgers", map[string]any{"title": "second"})
	after := debugList(t, client, "/api/v1/ledgers")
	if after.Meta.Debug.CacheStats["cache_hits"] != 0 || len(after.Data) != 2 {
		t.Fatalf("a write must invalidate the table: %+v", after)
	}
}

func TestShowIsCachedAndInvalidatedByUpdate(t *testing.T) {
	client := actingAs(cacheApp(t, nil), "1").WithHeader("X-Tenant-ID", "1")
	rec := create(t, client, "ledgers", map[string]any{"title": "v1"})
	url := path("ledgers", rec)
	type one struct {
		Meta struct {
			Debug struct {
				CacheStats map[string]float64 `json:"cache_stats"`
			} `json:"debug"`
		} `json:"meta"`
		Data map[string]any `json:"data"`
	}
	read := func() one { return client.WithHeader("X-Debug", "1").Get(url).AssertOK().JSON[one]() }
	if first := read(); first.Meta.Debug.CacheStats["cache_misses"] != 1 {
		t.Fatalf("first show misses: %+v", first)
	}
	if second := read(); second.Meta.Debug.CacheStats["cache_hits"] != 1 {
		t.Fatalf("second show hits: %+v", second)
	}
	client.PatchJSON(url, map[string]any{"title": "v2"}).AssertOK()
	if third := read(); third.Data["title"] != "v2" || third.Meta.Debug.CacheStats["cache_hits"] != 0 {
		t.Fatalf("an update must invalidate the cached record: %+v", third)
	}
}

func TestOnlyOptedInTablesAreCached(t *testing.T) {
	client := actingAs(cacheApp(t, nil), "1").WithHeader("X-Tenant-ID", "1")
	create(t, client, "uncached", map[string]any{"title": "a"})
	for i := 0; i < 2; i++ {
		got := debugList(t, client, "/api/v1/uncached")
		if got.Meta.Debug.CacheStats["cache_puts"] != 0 {
			t.Fatalf("a table that did not opt in must not store: %+v", got)
		}
	}
}

func TestCacheKeysAreScopedByTenantAndOwner(t *testing.T) {
	base := cacheApp(t, nil)
	one, two := actingAs(base, "1").WithHeader("X-Tenant-ID", "1"), actingAs(base, "1").WithHeader("X-Tenant-ID", "2")
	create(t, one, "ledgers", map[string]any{"title": "tenant one", "created_by": 9})
	create(t, two, "ledgers", map[string]any{"title": "tenant two"})
	if got := debugList(t, one, "/api/v1/ledgers"); len(got.Data) != 1 || got.Data[0]["title"] != "tenant one" {
		t.Fatalf("tenant one: %+v", got)
	}
	if got := debugList(t, two, "/api/v1/ledgers"); len(got.Data) != 1 || got.Data[0]["title"] != "tenant two" {
		t.Fatalf("tenant two must not read tenant one's cached page: %+v", got)
	}
	// own-records: user 9 owns nothing here; user 1 sees the row. Same URL, same tenant.
	if _, err := db.From(base.Context()).Exec(base.Context(), `update ledgers set created_by = 1 where tenant_id = 1`); err != nil {
		t.Fatal(err)
	}
	create(t, one, "ledgers", map[string]any{"title": "bump"}) // new version
	all := debugList(t, one, "/api/v1/ledgers")
	owner := debugList(t, actingAs(base, "9").WithHeader("X-Tenant-ID", "1"), "/api/v1/ledgers")
	if len(all.Data) != 2 || len(owner.Data) != 0 {
		t.Fatalf("own-records caller must not share the unrestricted caller's entry: all=%d owner=%d", len(all.Data), len(owner.Data))
	}
}

func TestCacheNeverFollowsARolledBackWrite(t *testing.T) {
	client := actingAs(cacheApp(t, nil, func(r *spapi.Registry) { r.RecordTrigger("ledgers", failingTrigger{}) }), "1").WithHeader("X-Tenant-ID", "1")
	debugList(t, client, "/api/v1/ledgers") // warm
	client.PostJSON("/api/v1/ledgers", map[string]any{"title": "boom"}).AssertStatus(500)
	if got := debugList(t, client, "/api/v1/ledgers"); got.Meta.Debug.CacheStats["cache_hits"] != 1 || got.Meta.Debug.CacheStats["invalidation_bumps"] != 0 {
		t.Fatalf("a rolled-back write must not bump the version: %+v", got)
	}
}

func TestDebugDiagnosticsStayOutOfProduction(t *testing.T) {
	client := actingAs(cacheApp(t, map[string]string{"APP_ENV": "production"}), "1").WithHeader("X-Tenant-ID", "1")
	res := client.WithHeader("X-Debug", "true").Get("/api/v1/ledgers").AssertOK()
	res.AssertJSONMissingPath("meta.debug")
}
