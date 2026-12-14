package triggers_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/eventtest"
	"go.laravel.com/laraveltest"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/events"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/triggers"
)

// probe is a trigger whose hooks are set per test and that records what ran.
type probe struct {
	triggers.Base
	calls *[]string

	beforeCreate func(context.Context, triggers.TriggerContext, map[string]any) error
	afterCreate  func(context.Context, triggers.TriggerContext, map[string]any) error
	beforeUpdate func(context.Context, triggers.TriggerContext, map[string]any) error
	afterUpdate  func(context.Context, triggers.TriggerContext, map[string]any) error
	beforeDelete func(context.Context, triggers.TriggerContext) error
	afterDelete  func(context.Context, triggers.TriggerContext, map[string]any) error
}

func (p *probe) note(s string) { *p.calls = append(*p.calls, s) }

func (p *probe) BeforeCreate(ctx context.Context, tc triggers.TriggerContext, d map[string]any) error {
	p.note("BeforeCreate")
	if p.beforeCreate != nil {
		return p.beforeCreate(ctx, tc, d)
	}
	return nil
}
func (p *probe) AfterCreate(ctx context.Context, tc triggers.TriggerContext, r map[string]any) error {
	p.note("AfterCreate")
	if p.afterCreate != nil {
		return p.afterCreate(ctx, tc, r)
	}
	return nil
}
func (p *probe) BeforeUpdate(ctx context.Context, tc triggers.TriggerContext, d map[string]any) error {
	p.note("BeforeUpdate")
	if p.beforeUpdate != nil {
		return p.beforeUpdate(ctx, tc, d)
	}
	return nil
}
func (p *probe) AfterUpdate(ctx context.Context, tc triggers.TriggerContext, r map[string]any) error {
	p.note("AfterUpdate")
	if p.afterUpdate != nil {
		return p.afterUpdate(ctx, tc, r)
	}
	return nil
}
func (p *probe) BeforeDelete(ctx context.Context, tc triggers.TriggerContext) error {
	p.note(fmt.Sprintf("BeforeDelete(force=%v)", tc.Force))
	if p.beforeDelete != nil {
		return p.beforeDelete(ctx, tc)
	}
	return nil
}
func (p *probe) AfterDelete(ctx context.Context, tc triggers.TriggerContext, r map[string]any) error {
	p.note(fmt.Sprintf("AfterDelete(force=%v)", tc.Force))
	if p.afterDelete != nil {
		return p.afterDelete(ctx, tc, r)
	}
	return nil
}
func (p *probe) BeforeRestore(context.Context, triggers.TriggerContext) error {
	p.note("BeforeRestore")
	return nil
}
func (p *probe) AfterRestore(context.Context, triggers.TriggerContext, map[string]any) error {
	p.note("AfterRestore")
	return nil
}

func app(t *testing.T, ps ...*probe) *laraveltest.Client {
	t.Helper()
	client := testapp.AutoConfigured(t, testapp.Tables(), func(r *spapi.Registry) {
		for _, p := range ps {
			r.RecordTrigger("accounts", p)
		}
	})
	testapp.CreateTables(t, client)
	ctx := client.Context()
	pg := db.From(ctx).Dialect() == db.Postgres
	id := "integer primary key autoincrement"
	if pg {
		id = "bigserial primary key"
	}
	if _, err := db.From(ctx).Exec(ctx, `create table trigger_log (id `+id+`, note text)`); err != nil {
		t.Fatal(err)
	}
	return client
}

func as(client *laraveltest.Client, id string) *laraveltest.Client {
	return client.WithContext(func(ctx context.Context) context.Context { return crud.WithActor(ctx, id) })
}

func logCount(t *testing.T, client *laraveltest.Client) int {
	t.Helper()
	n, err := db.Table("trigger_log").Count(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func accountCount(t *testing.T, client *laraveltest.Client) int {
	t.Helper()
	n, err := db.Table("accounts").Count(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestEveryHookRunsInOrderWithTheTransactionContext(t *testing.T) {
	var calls []string
	var seen []triggers.TriggerContext
	record := func(ctx context.Context, tc triggers.TriggerContext, _ map[string]any) error {
		if !db.InTransaction(ctx) {
			t.Error("a trigger must receive the ctx that carries the write's transaction")
		}
		seen = append(seen, tc)
		return nil
	}
	p := &probe{calls: &calls, beforeCreate: record, afterCreate: record, beforeUpdate: record, afterUpdate: record,
		beforeDelete: func(ctx context.Context, tc triggers.TriggerContext) error { return record(ctx, tc, nil) },
		afterDelete: func(ctx context.Context, tc triggers.TriggerContext, r map[string]any) error {
			return record(ctx, tc, r)
		}}
	client := as(app(t, p), "7")

	rec := client.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme"}).AssertOK().JSON[map[string]any]()["data"].(map[string]any)
	url := fmt.Sprintf("/api/v1/accounts/%d", int64(rec["id"].(float64)))
	client.PatchJSON(url, map[string]any{"name": "Acme2"}).AssertOK()
	client.Delete(url).AssertOK()
	client.PostJSON(url+"/restore", nil).AssertOK()
	client.Delete(url + "/force").AssertOK()

	want := "BeforeCreate AfterCreate BeforeUpdate AfterUpdate BeforeDelete(force=false) AfterDelete(force=false) BeforeRestore AfterRestore BeforeDelete(force=true) AfterDelete(force=true)"
	if got := strings.Join(calls, " "); got != want {
		t.Fatalf("hooks ran %q\nwant %q", got, want)
	}
	for _, tc := range seen {
		if tc.ActorID != "7" || tc.Table != "accounts" {
			t.Fatalf("trigger context = %+v", tc)
		}
	}
	// seen: BeforeCreate, AfterCreate, BeforeUpdate, AfterUpdate, BeforeDelete, AfterDelete, ...
	if seen[0].Current != nil || seen[1].Current != nil {
		t.Fatal("Current is nil on a create")
	}
	if seen[2].Current["name"] != "Acme" {
		t.Fatalf("BeforeUpdate Current must be the row before the write: %+v", seen[2].Current)
	}
	if seen[4].Current["name"] != "Acme2" {
		t.Fatalf("BeforeDelete Current must be the existing row: %+v", seen[4].Current)
	}
}

func TestBeforeTriggerMayChangeThePayload(t *testing.T) {
	var calls []string
	p := &probe{calls: &calls, beforeCreate: func(_ context.Context, _ triggers.TriggerContext, d map[string]any) error {
		d["email"] = "forced@x.test"
		return nil
	}}
	client := app(t, p)
	client.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme"}).AssertOK().AssertJSONPath("data.email", "forced@x.test")
}

func TestATriggerErrorRollsBackTheWriteWithAGenericBody(t *testing.T) {
	for _, hook := range []string{"before", "after"} {
		// one client (one open transaction creating the tables) at a time: a second
		// client in the same test would block on PostgreSQL's catalog locks
		t.Run(hook, func(t *testing.T) { rollsBackWithAGenericBody(t, hook) })
	}
}

func rollsBackWithAGenericBody(t *testing.T, hook string) {
	{
		var calls []string
		boom := func(context.Context, triggers.TriggerContext, map[string]any) error {
			return errors.New(`pq: relation "secret_table" does not exist /srv/app/trigger.go:9`)
		}
		p := &probe{calls: &calls}
		if hook == "before" {
			p.beforeCreate = boom
		} else {
			p.afterCreate = boom
		}
		client := app(t, p)
		res := client.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme"}).AssertStatus(500)
		if strings.Contains(res.Body, "secret_table") || strings.Contains(res.Body, ".go") {
			t.Fatalf("%s: a trigger failure leaked internals: %s", hook, res.Body)
		}
		if n := accountCount(t, client); n != 0 {
			t.Fatalf("%s: the write must roll back, %d rows", hook, n)
		}
	}
}

func TestATriggerMayRefuseWithAnEnvelopeError(t *testing.T) {
	var calls []string
	p := &probe{calls: &calls, beforeCreate: func(context.Context, triggers.TriggerContext, map[string]any) error {
		return envelope.NewError(http.StatusUnprocessableEntity, envelope.InvalidRequest, "Not allowed by policy")
	}}
	client := app(t, p)
	client.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme"}).AssertUnprocessable().AssertJSONPath("message", "Not allowed by policy")
	if accountCount(t, client) != 0 {
		t.Fatal("the refused write must not persist")
	}
}

func TestATriggersOwnInsertCommitsWithTheWrite(t *testing.T) {
	var calls []string
	p := &probe{calls: &calls, afterCreate: func(ctx context.Context, _ triggers.TriggerContext, r map[string]any) error {
		return db.Table("trigger_log").Insert(ctx, db.Values{"note": fmt.Sprintf("created %v", r["name"])})
	}}
	client := app(t, p)
	client.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme"}).AssertOK()
	client.AssertDatabaseHas("trigger_log", map[string]any{"note": "created Acme"})
}

func TestATriggersOwnInsertRollsBackWithTheWrite(t *testing.T) {
	var calls []string
	first := &probe{calls: &calls, afterCreate: func(ctx context.Context, _ triggers.TriggerContext, _ map[string]any) error {
		return db.Table("trigger_log").Insert(ctx, db.Values{"note": "from first"})
	}}
	second := &probe{calls: &calls, afterCreate: func(context.Context, triggers.TriggerContext, map[string]any) error {
		return errors.New("second trigger fails")
	}}
	client := app(t, first, second)
	client.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme"}).AssertStatus(500)
	if logCount(t, client) != 0 || accountCount(t, client) != 0 {
		t.Fatalf("the first trigger's insert must roll back with the record: log=%d accounts=%d", logCount(t, client), accountCount(t, client))
	}
}

func TestRecordMutatedIsDispatchedAfterCommitWithTheWireFields(t *testing.T) {
	client := app(t)
	dispatched := eventtest.New(client)
	rec := client.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme", "secret": "s3cret"}).AssertOK().JSON[map[string]any]()["data"].(map[string]any)
	url := fmt.Sprintf("/api/v1/accounts/%d", int64(rec["id"].(float64)))
	client.PatchJSON(url, map[string]any{"name": "Acme2"}).AssertOK()
	client.Delete(url).AssertOK()
	client.PostJSON(url+"/restore", nil).AssertOK()
	client.Delete(url + "/force").AssertOK()

	got := dispatched.Dispatched[spapi.RecordMutated]()
	var actions []string
	for _, e := range got {
		actions = append(actions, e.Table+"."+string(e.Action))
		if _, leaked := e.Record["secret"]; leaked {
			t.Fatalf("a hidden column reached the event: %+v", e.Record)
		}
		if _, leaked := e.Record["deleted_at"]; leaked {
			t.Fatalf("deleted_at reached the event: %+v", e.Record)
		}
		if e.Timestamp == "" {
			t.Fatal("the event needs an ISO-8601 timestamp")
		}
	}
	want := "accounts.created accounts.updated accounts.deleted accounts.restored accounts.deleted"
	if strings.Join(actions, " ") != want {
		t.Fatalf("events %v, want %s", actions, want)
	}
	if got[0].Record["name"] != "Acme" || got[1].Record["name"] != "Acme2" || got[1].Before["name"] != "Acme" {
		t.Fatalf("event records wrong: %+v %+v", got[0], got[1])
	}
	if !got[4].Force || got[2].Force {
		t.Fatal("only the force delete carries Force")
	}
}

func TestRecordMutatedIsNeverDispatchedOnRollback(t *testing.T) {
	var calls []string
	p := &probe{calls: &calls, afterCreate: func(context.Context, triggers.TriggerContext, map[string]any) error {
		return errors.New("fail after the row was inserted")
	}}
	client := app(t, p)
	dispatched := eventtest.New(client)
	client.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme"}).AssertStatus(500)
	dispatched.AssertNotDispatched[spapi.RecordMutated]()
	// a validation failure never reaches the transaction either
	client.PostJSON("/api/v1/accounts", map[string]any{}).AssertUnprocessable()
	dispatched.AssertNothingDispatched()
}

func TestUpsertDispatchesOneUpsertedEventWithTheMatchKeys(t *testing.T) {
	client := app(t)
	dispatched := eventtest.New(client)
	client.PostJSON("/api/v1/accounts/upsert?match_on=email", map[string]any{"name": "A", "email": "a@x.test"}).AssertOK()
	dispatched.AssertDispatchedTimes[spapi.RecordMutated](1)
	e := dispatched.Dispatched[spapi.RecordMutated]()[0]
	if e.Action != events.Upserted || e.Table != "accounts" {
		t.Fatalf("event = %+v", e)
	}
}

func TestPublishEventIsHeldUntilTheHostTransactionCommits(t *testing.T) {
	client := app(t)
	dispatched := eventtest.New(client)
	ctx := client.Context()
	pkg := spapi.From(ctx)
	err := db.Transaction(ctx, func(ctx context.Context) error {
		if err := db.Table("accounts").Insert(ctx, db.Values{"name": "raw", "version": 1}); err != nil {
			return err
		}
		if err := pkg.PublishEvent(ctx, "accounts", events.Created, nil, map[string]any{"id": 1, "name": "raw", "secret": "x"}, spapi.PublishOptions{TenantID: "5", ActorID: "9"}); err != nil {
			return err
		}
		dispatched.AssertNothingDispatched() // still inside the transaction
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	dispatched.AssertDispatchedTimes[spapi.RecordMutated](1)
	e := dispatched.Dispatched[spapi.RecordMutated]()[0]
	if e.Action != events.Created || e.TenantID != "5" || e.ActorID != "9" || e.SkipAudit {
		t.Fatalf("event = %+v", e)
	}
	if _, leaked := e.Record["secret"]; leaked {
		t.Fatal("PublishEvent must sanitize hidden columns")
	}
}

func TestPublishEventIsDroppedWhenTheHostTransactionRollsBack(t *testing.T) {
	client := app(t)
	dispatched := eventtest.New(client)
	ctx := client.Context()
	pkg := spapi.From(ctx)
	_ = db.Transaction(ctx, func(ctx context.Context) error {
		_ = pkg.PublishEvent(ctx, "accounts", events.Updated, map[string]any{"id": 1}, map[string]any{"id": 1}, spapi.PublishOptions{})
		return errors.New("rollback")
	})
	dispatched.AssertNothingDispatched()
}

func TestPublishEventWithoutAuditAndPublishEvents(t *testing.T) {
	client := app(t)
	dispatched := eventtest.New(client)
	ctx := client.Context()
	pkg := spapi.From(ctx)
	if err := pkg.PublishEventWithoutAudit(ctx, "accounts", events.Deleted, map[string]any{"id": 3}, nil, spapi.PublishOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := pkg.PublishEvents(ctx, []spapi.RecordMutated{
		{Table: "accounts", Action: events.Created, Record: map[string]any{"id": 4}},
		{Table: "accounts", Action: events.Updated, Record: map[string]any{"id": 5}},
	}, spapi.PublishOptions{TenantID: "2"}); err != nil {
		t.Fatal(err)
	}
	got := dispatched.Dispatched[spapi.RecordMutated]()
	if len(got) != 3 || !got[0].SkipAudit || got[1].SkipAudit || got[2].TenantID != "2" {
		t.Fatalf("events = %+v", got)
	}
	if got[0].Record["id"] != 3 {
		t.Fatalf("a delete without an after row publishes the before row: %+v", got[0])
	}
	if err := pkg.PublishEvent(ctx, "ghosts", events.Created, nil, map[string]any{}, spapi.PublishOptions{}); err == nil {
		t.Fatal("an unknown table must be an error")
	}
}
