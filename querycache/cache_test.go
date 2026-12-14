package querycache_test

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/querycache"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

func table() *schema.TableSchema {
	return schema.NewTable("invoices").Column("status", schema.TypeText).Cache(true)
}

func newService() *querycache.Service {
	return querycache.New(querycache.Options{Enabled: true, TTL: time.Hour, Prefix: "sp_laravel_api"})
}

func ctxOf(t *testing.T) context.Context {
	t.Helper()
	return testapp.New(t).Context()
}

func req(q string) querycache.Request {
	v, _ := url.ParseQuery(q)
	return querycache.Request{Kind: "list", Table: table(), Query: v, Authed: true}
}

func TestVersionStartsAtOneAndAWriteBumpsIt(t *testing.T) {
	ctx, svc := ctxOf(t), newService()
	v, err := svc.Version(ctx, "invoices", "t1")
	if err != nil || v != 1 {
		t.Fatalf("a fresh namespace is version 1, got %d (%v)", v, err)
	}
	before, _ := svc.Key(ctx, req("status=eq.paid"))
	if err := svc.Bump(ctx, "invoices", querycache.TenantKey(false, "")); err != nil {
		t.Fatal(err)
	}
	if v, _ := svc.Version(ctx, "invoices", querycache.TenantKey(false, "")); v != 2 {
		t.Fatalf("the first bump must move off version 1, got %d", v)
	}
	if after, _ := svc.Key(ctx, req("status=eq.paid")); after == before {
		t.Fatal("a bumped namespace must change the key")
	}
	// another table / another tenant is untouched
	if v, _ := svc.Version(ctx, "invoices", "t1"); v != 1 {
		t.Fatalf("tenant t1 must keep version 1, got %d", v)
	}
}

func TestKeysCarryTenantOwnerAuthTableKindAndQuery(t *testing.T) {
	ctx, svc := ctxOf(t), newService()
	base := req("status=eq.paid&per_page=10")
	key := func(r querycache.Request) string {
		k, err := svc.Key(ctx, r)
		if err != nil || k == "" {
			t.Fatalf("key: %q %v", k, err)
		}
		return k
	}
	same := req("per_page=10&status=eq.paid") // parameter order must not matter
	if key(base) != key(same) {
		t.Fatal("the same query in another order must share a key")
	}
	variants := map[string]querycache.Request{}
	v := base
	v.TenantScoped, v.TenantID = true, "1"
	variants["tenant"] = v
	w := v
	w.TenantID = "2"
	variants["other tenant"] = w
	o := base
	o.OwnerToken = "created_by=7"
	variants["owner"] = o
	a := base
	a.Authed = false
	variants["anonymous"] = a
	s := base
	s.Kind, s.ID = "show", "5"
	variants["show"] = s
	q := req("status=eq.open&per_page=10")
	variants["query"] = q
	other := base
	other.Table = schema.NewTable("bills").Column("status", schema.TypeText).Cache(true)
	variants["table"] = other
	seen := map[string]string{key(base): "base"}
	for name, r := range variants {
		k := key(r)
		if prev, dup := seen[k]; dup {
			t.Fatalf("%s shares a key with %s", name, prev)
		}
		seen[k] = name
	}
}

func TestCacheableRules(t *testing.T) {
	svc := newService()
	if !svc.Cacheable(req("status=eq.paid")) {
		t.Fatal("an opted-in table is cacheable")
	}
	off := req("status=eq.paid")
	off.Table = schema.NewTable("plain").Column("status", schema.TypeText)
	if svc.Cacheable(off) {
		t.Fatal("a table that did not opt in is never cached")
	}
	for _, q := range []string{"search=x", "filter[a][b]=c", "where=1", "with=lines", "select=id,lines(*)"} {
		if svc.Cacheable(req(q)) {
			t.Fatalf("%q must not be cached", q)
		}
	}
	disabled := querycache.New(querycache.Options{Enabled: false})
	if disabled.Cacheable(req("")) {
		t.Fatal("a disabled cache caches nothing")
	}
}

func TestStoreAndLoadRoundTripKeepsNumbersExact(t *testing.T) {
	ctx, svc := ctxOf(t), newService()
	ctx, stats := querycache.WithStats(ctx)
	key, _ := svc.Key(ctx, req(""))
	if _, hit := svc.Load(ctx, key); hit {
		t.Fatal("an empty cache must miss")
	}
	entry := &querycache.Entry{
		Data:    []map[string]any{{"id": int64(9007199254740993), "name": "A", "ratio": 1.5, "tags": []any{"x"}, "meta": map[string]any{"ok": true}, "none": nil}},
		Meta:    map[string]any{"total": 1},
		Headers: map[string]string{"X-Total-Count": "1"},
	}
	if err := svc.Store(ctx, key, entry, time.Minute); err != nil {
		t.Fatal(err)
	}
	got, hit := svc.Load(ctx, key)
	if !hit {
		t.Fatal("a stored entry must hit")
	}
	rows, _ := got.Data.([]any)
	row, _ := rows[0].(map[string]any)
	if row["id"] != int64(9007199254740993) || row["ratio"] != 1.5 || row["name"] != "A" {
		t.Fatalf("round trip changed the row: %#v", row)
	}
	if got.Headers["X-Total-Count"] != "1" || got.Meta["total"] != int64(1) {
		t.Fatalf("meta or headers lost: %#v %#v", got.Meta, got.Headers)
	}
	m := stats.Map()
	if m["cache_hits"] != int64(1) || m["cache_misses"] != int64(1) || m["cache_puts"] != int64(1) {
		t.Fatalf("stats must count one miss, one put, one hit: %v", m)
	}
}

func TestTTLPrefersTheTableOverride(t *testing.T) {
	svc := newService()
	if got := svc.TTLFor(table()); got != time.Hour {
		t.Fatalf("default TTL, got %v", got)
	}
	if got := svc.TTLFor(schema.NewTable("x").Cache(true, 90)); got != 90*time.Second {
		t.Fatalf("table TTL, got %v", got)
	}
}
