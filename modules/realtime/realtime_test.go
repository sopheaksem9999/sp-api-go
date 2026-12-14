package realtime_test

import (
	"context"
	"strings"
	"testing"

	"go.laravel.com/broadcast"
	"go.laravel.com/broadcasttest"
	"go.laravel.com/laraveltest"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/events"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/modules/realtime"
	"github.com/sopheaksem9999/sp-api-go/schema"
	"github.com/sopheaksem9999/sp-api-go/triggers"
)

type failAfterCreate struct{ triggers.Base }

func (failAfterCreate) AfterCreate(context.Context, triggers.TriggerContext, map[string]any) error {
	return context.DeadlineExceeded
}

func app(t *testing.T, env map[string]string, configure ...func(*spapi.Registry)) *laraveltest.Client {
	t.Helper()
	vars := map[string]string{"SP_BROADCAST_EVENTS": "true"}
	for k, v := range env {
		vars[k] = v
	}
	client := testapp.AutoConfigured(t, testapp.Tables(), func(r *spapi.Registry) {
		r.Authorizer(access.AllowAll)
		for _, fn := range configure {
			fn(r)
		}
	}, laraveltest.Env(vars))
	testapp.CreateTables(t, client)
	return client
}

func as(c *laraveltest.Client, id string) *laraveltest.Client {
	return c.WithContext(func(ctx context.Context) context.Context { return crud.WithActor(ctx, id) })
}

func TestCommittedWriteBroadcastsWithThePHPShape(t *testing.T) {
	client := as(app(t, nil), "7")
	fake := broadcasttest.New(client)

	client.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme", "secret": "hunter2"}).AssertOK()

	got := fake.Named("accounts.created")
	if len(got) != 1 {
		t.Fatalf("broadcasts: %+v", fake.Broadcasts())
	}
	b := got[0]
	if len(b.Channels) != 1 || b.Channels[0] != broadcast.Private("tenant.global") || !b.Queued {
		t.Fatalf("channel/queued: %+v queued=%v", b.Channels, b.Queued)
	}
	p := b.Payload()
	rec, _ := p["record"].(map[string]any)
	ts, _ := p["timestamp"].(string)
	if p["table"] != "accounts" || p["action"] != "created" || p["tenant_id"] != nil || rec["name"] != "Acme" || ts == "" {
		t.Fatalf("payload: %+v", p)
	}
	if _, leaked := rec["secret"]; leaked {
		t.Fatal("a hidden column must never be broadcast")
	}
	if len(p) != 5 {
		t.Fatalf("payload is exactly {table, action, record, tenant_id, timestamp}: %+v", p)
	}
}

func TestUpdateAndDeleteRecords(t *testing.T) {
	client := as(app(t, nil), "7")
	client.PostJSON("/api/v1/orders", map[string]any{"number": "A-1"}).AssertOK()
	fake := broadcasttest.New(client)
	client.PatchJSON("/api/v1/orders/1", map[string]any{"status": "paid"}).AssertOK()
	client.Delete("/api/v1/orders/1").AssertOK()

	up := fake.Named("orders.updated")
	if len(up) != 1 || up[0].Payload()["record"].(map[string]any)["status"] != "paid" {
		t.Fatalf("updated: %+v", up)
	}
	del := fake.Named("orders.deleted")
	if len(del) != 1 {
		t.Fatalf("deleted: %+v", fake.Broadcasts())
	}
	rec := del[0].Payload()["record"].(map[string]any)
	if rec["deleted"] != float64(1) || rec["id"] != float64(1) || len(rec) != 2 {
		t.Fatalf("PHP broadcasts a delete as {deleted: 1, id}: %+v", rec)
	}
}

func TestRolledBackWriteBroadcastsNothing(t *testing.T) {
	client := as(app(t, nil, func(r *spapi.Registry) { r.RecordTrigger("orders", failAfterCreate{}) }), "7")
	fake := broadcasttest.New(client)
	client.PostJSON("/api/v1/orders", map[string]any{"number": "A-1"})
	fake.AssertNothingBroadcasted()
}

func sink(t *testing.T, opts realtime.Options, tables ...*schema.TableSchema) *realtime.Sink {
	t.Helper()
	reg := schema.NewRegistry()
	for _, tb := range tables {
		if err := reg.RegisterTable(tb); err != nil {
			t.Fatal(err)
		}
	}
	return realtime.NewSink(opts, reg)
}

func mutated(table string, action events.Action, tenant string, record map[string]any) events.RecordMutated {
	return events.RecordMutated{Table: table, Action: action, Record: record, TenantID: tenant, Timestamp: "2026-10-26T00:00:00.000000Z"}
}

func TestTenantChannelsAndUnsafeTenantIds(t *testing.T) {
	client := app(t, nil)
	fake := broadcasttest.New(client)
	s := sink(t, realtime.Options{}, schema.NewTable("orders"))
	ctx := client.Context()

	_ = s.Handle(ctx, mutated("orders", events.Created, "acme", map[string]any{"id": 1}))
	for _, bad := range []string{"global", "a/b", "a b", "a:b", "x\n", strings.Repeat("a", 65), "private-x*", "../x"} {
		_ = s.Handle(ctx, mutated("orders", events.Created, bad, map[string]any{"id": 1}))
	}
	all := fake.Named("orders.created")
	if len(all) != 1 || all[0].Channels[0] != broadcast.Private("tenant.acme") {
		t.Fatalf("only the safe tenant is published (the rest could subscribe-collide with another channel): %+v", all)
	}
	if all[0].Payload()["tenant_id"] != "acme" {
		t.Fatalf("payload: %+v", all[0].Payload())
	}
}

func TestPayloadOver10000BytesIsDroppedAndLogged(t *testing.T) {
	client := app(t, nil)
	fake := broadcasttest.New(client)
	s := sink(t, realtime.Options{}, schema.NewTable("orders"))
	ctx := client.Context()

	big := map[string]any{"id": 1, "note": strings.Repeat("x", 10000)}
	if err := s.Handle(ctx, mutated("orders", events.Created, "", big)); err != nil {
		t.Fatalf("a dropped broadcast is not an error: %v", err)
	}
	fake.AssertNothingBroadcasted()
	small := map[string]any{"id": 1, "note": strings.Repeat("x", 500)}
	_ = s.Handle(ctx, mutated("orders", events.Created, "", small))
	if len(fake.Broadcasts()) != 1 {
		t.Fatal("a small payload is still sent")
	}
}

func TestGatingByTableAndByTableFlag(t *testing.T) {
	client := app(t, nil)
	fake := broadcasttest.New(client)
	s := sink(t, realtime.Options{Tables: []string{"orders"}}, schema.NewTable("orders"), schema.NewTable("quiet").DisableBroadcast(true), schema.NewTable("accounts"))
	ctx := client.Context()
	for _, tb := range []string{"orders", "quiet", "accounts"} {
		_ = s.Handle(ctx, mutated(tb, events.Created, "", map[string]any{"id": 1}))
	}
	if len(fake.Broadcasts()) != 1 || fake.Broadcasts()[0].Name != "orders.created" {
		t.Fatalf("broadcast_tables restricts the tables: %+v", fake.Broadcasts())
	}
	s = sink(t, realtime.Options{}, schema.NewTable("quiet").DisableBroadcast(true))
	_ = s.Handle(ctx, mutated("quiet", events.Created, "", map[string]any{"id": 1}))
	if len(fake.Broadcasts()) != 1 {
		t.Fatal("a table with broadcasting disabled is never broadcast")
	}
}

func TestSendNowPublishesWithoutTheQueue(t *testing.T) {
	client := app(t, nil)
	fake := broadcasttest.New(client)
	s := sink(t, realtime.Options{Now: true}, schema.NewTable("orders"))
	_ = s.Handle(client.Context(), mutated("orders", events.Created, "", map[string]any{"id": 1}))
	if b := fake.Broadcasts(); len(b) != 1 || b[0].Queued {
		t.Fatalf("SP_BROADCAST_NOW publishes synchronously: %+v", b)
	}
}

func TestChannelAuthAllowsOnlyTheCallersOwnTenant(t *testing.T) {
	allow := access.AllowAll
	deny := access.AuthorizerFunc(func(context.Context, access.AuthenticatedPrincipal, access.Check) (bool, error) { return false, nil })
	anon := context.Background()
	user := crud.WithActor(context.Background(), "7")

	cases := []struct {
		name     string
		auth     realtime.ChannelAuth
		ctx      context.Context
		channel  string
		callerOf string
		want     bool
	}{
		{"own tenant", realtime.ChannelAuth{Authorizer: allow, Tenancy: true}, user, "acme", "acme", true},
		{"another tenant", realtime.ChannelAuth{Authorizer: allow, Tenancy: true}, user, "other", "acme", false},
		{"no tenant header", realtime.ChannelAuth{Authorizer: allow, Tenancy: true}, user, "acme", "", false},
		{"anonymous", realtime.ChannelAuth{Authorizer: allow, Tenancy: true}, anon, "acme", "acme", false},
		{"authorizer refuses", realtime.ChannelAuth{Authorizer: deny, Tenancy: true}, user, "acme", "acme", false},
		{"no authorizer fails closed", realtime.ChannelAuth{Tenancy: true}, user, "acme", "acme", false},
		{"global channel with tenancy on", realtime.ChannelAuth{Authorizer: allow, Tenancy: true}, user, "global", "global", false},
		{"global channel with tenancy off", realtime.ChannelAuth{Authorizer: allow}, user, "global", "", true},
		{"tenant channel with tenancy off", realtime.ChannelAuth{Authorizer: allow}, user, "acme", "", false},
		{"unsafe channel tenant", realtime.ChannelAuth{Authorizer: allow, Tenancy: true}, user, "a/b", "a/b", false},
	}
	for _, c := range cases {
		got, err := c.auth.Allow(c.ctx, c.channel, c.callerOf)
		if err != nil || got != c.want {
			t.Errorf("%s: got %v (%v), want %v", c.name, got, err, c.want)
		}
	}
}
