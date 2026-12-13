package audit_test

import (
	"context"
	"encoding/json"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queuetest"

	spapi "github.com/sopheak/sp-api-go"
	"github.com/sopheak/sp-api-go/access"
	"github.com/sopheak/sp-api-go/crud"
	"github.com/sopheak/sp-api-go/events"
	"github.com/sopheak/sp-api-go/internal/testapp"
	"github.com/sopheak/sp-api-go/modules/audit"
	"github.com/sopheak/sp-api-go/triggers"
)

type failAfterCreate struct{ triggers.Base }

func (failAfterCreate) AfterCreate(context.Context, triggers.TriggerContext, map[string]any) error {
	return context.DeadlineExceeded
}

func app(t *testing.T, env map[string]string, configure ...func(*spapi.Registry)) *laraveltest.Client {
	t.Helper()
	vars := map[string]string{"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "true"}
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
	testapp.CreateAuditTable(t, client, false)
	return client
}

func as(c *laraveltest.Client, id string) *laraveltest.Client {
	return c.WithContext(func(ctx context.Context) context.Context { return crud.WithActor(ctx, id) })
}

type recordBody struct {
	Data map[string]any `json:"data"`
}

func TestCreateQueuesAWriteJobWithoutExcludedAttributes(t *testing.T) {
	client := app(t, nil)
	jobs := queuetest.New(client)
	rec := as(client, "7").PostJSON("/api/v1/accounts", map[string]any{"name": "Acme", "email": "a@x.test"}).AssertOK().JSON[recordBody]().Data

	jobs.AssertPushedTimes[audit.WriteJob](1)
	jobs.AssertPushed(func(j queuetest.Job[audit.WriteJob]) bool {
		w := j.Job
		_, hasCreated := w.New["created_at"]
		_, hasUpdated := w.New["updated_at"]
		return w.Event == "created" && w.Table == "accounts" && w.New["name"] == "Acme" && w.New["email"] == "a@x.test" &&
			w.Old == nil && w.UserID == "7" && w.EntityID == "1" && !hasCreated && !hasUpdated && rec["name"] == "Acme"
	})
}

func TestUpdateKeepsOldAndNewAndSkipsNoOpUpdates(t *testing.T) {
	client := as(app(t, nil), "7")
	client.PostJSON("/api/v1/orders", map[string]any{"number": "A-1", "status": "open"}).AssertOK()
	jobs := queuetest.New(client)

	client.PatchJSON("/api/v1/orders/1", map[string]any{"status": "paid"}).AssertOK()
	jobs.AssertPushedTimes[audit.WriteJob](1)
	got := jobs.Pushed[audit.WriteJob]()[0].Job
	if got.Event != "updated" || got.Old["status"] != "open" || got.New["status"] != "paid" {
		t.Fatalf("an update carries the old and the new state: %+v", got)
	}

	// only the excluded `updated_at` moved: nothing worth an entry
	client.PatchJSON("/api/v1/orders/1", map[string]any{"status": "paid"}).AssertOK()
	jobs.AssertPushedTimes[audit.WriteJob](1)
}

func TestDiffOnlyKeepsTheChangedFields(t *testing.T) {
	client := as(app(t, map[string]string{"SP_LARAVEL_API_AUDIT_LOG_DIFF_ONLY": "true"}), "7")
	client.PostJSON("/api/v1/orders", map[string]any{"number": "A-1", "status": "open"}).AssertOK()
	jobs := queuetest.New(client)
	client.PatchJSON("/api/v1/orders/1", map[string]any{"status": "paid"}).AssertOK()
	got := jobs.Pushed[audit.WriteJob]()[0].Job
	if _, hasNumber := got.New["number"]; hasNumber || got.New["status"] != "paid" || got.Old["status"] != "open" || got.New["id"] == nil {
		t.Fatalf("diff-only must keep the id and the changed fields: %+v", got)
	}
}

func TestDeleteAndExcludedEvents(t *testing.T) {
	client := as(app(t, map[string]string{"SP_API_AUDIT_EXCLUDED_EVENTS": "created"}), "7")
	jobs := queuetest.New(client)
	client.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme"}).AssertOK()
	jobs.AssertNothingPushed() // `created` is excluded

	client.Delete("/api/v1/accounts/1").AssertOK()
	jobs.AssertPushedTimes[audit.WriteJob](1)
	got := jobs.Pushed[audit.WriteJob]()[0].Job
	if got.Event != "deleted" || got.Old["name"] != "Acme" || got.New != nil {
		t.Fatalf("a delete carries the old row: %+v", got)
	}
}

func TestNothingIsQueuedWhenAuditIsOff(t *testing.T) {
	off := app(t, map[string]string{"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "false"})
	jobs := queuetest.New(off)
	off.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme"}).AssertOK()
	jobs.AssertNothingPushed()
}

func TestNothingIsQueuedWhenTheWriteRollsBack(t *testing.T) {
	rolled := app(t, nil, func(r *spapi.Registry) { r.RecordTrigger("accounts", failAfterCreate{}) })
	jobs := queuetest.New(rolled)
	rolled.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme"}).AssertStatus(500)
	jobs.AssertNothingPushed()
}

func TestWriteJobPersistsAnAuditRow(t *testing.T) {
	client := app(t, nil)
	job := audit.WriteJob{
		Event: "updated", Table: "accounts", EntityID: "42", TenantID: "5", UserID: "7",
		TenantColumn: "tenant_id", Old: map[string]any{"id": 42, "name": "Acme", "balance": 10}, New: map[string]any{"id": 42, "name": "Acme 2", "balance": 10},
	}
	queuetest.Attempt(t, client.Context(), job).AssertSucceeded()

	if n, err := db.Table("sp_audit_logs").Count(client.Context()); err != nil || n != 1 {
		t.Fatalf("want one audit row, got %d (%v)", n, err)
	}
	client.AssertDatabaseHas("sp_audit_logs", db.Values{"event": "updated", "entity_type": "accounts", "entity_name": "accounts", "entity_id": "42", "user_id": "7", "tenant_id": "5"})
	var row struct {
		Title, Subject, Recap, OldData, NewData, Metadata string
	}
	ctx := client.Context()
	r, err := db.From(ctx).QueryContext(ctx, `select title, subject, recap, old_data, new_data, metadata from sp_audit_logs`)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for r.Next() {
		var old, nw, md, subj, recap, title *string
		if err := r.Scan(&title, &subj, &recap, &old, &nw, &md); err != nil {
			t.Fatal(err)
		}
		row.Title, row.Subject, row.Recap, row.OldData, row.NewData, row.Metadata = *title, *subj, *recap, *old, *nw, *md
	}
	if row.Title != "Updated Accounts" || row.Subject != "Acme 2" {
		t.Fatalf("title/subject: %+v", row)
	}
	var meta struct {
		FieldChanges map[string]map[string]any `json:"field_changes"`
		Summary      map[string]any            `json:"change_summary"`
	}
	if err := json.Unmarshal([]byte(row.Metadata), &meta); err != nil {
		t.Fatal(err)
	}
	if _, ok := meta.FieldChanges["name"]; !ok || len(meta.FieldChanges) != 1 || meta.Summary["total_fields_changed"] != float64(1) {
		t.Fatalf("metadata must list only the changed field: %s", row.Metadata)
	}
	var old map[string]any
	if err := json.Unmarshal([]byte(row.OldData), &old); err != nil || old["name"] != "Acme" {
		t.Fatalf("old_data must be JSON: %s", row.OldData)
	}
}

func TestAuditLogsAreReadOnlyOverTheRoutes(t *testing.T) {
	client := as(app(t, nil), "7")
	queuetest.Attempt(t, client.Context(), audit.WriteJob{Event: "created", Table: "accounts", EntityID: "1", New: map[string]any{"id": 1, "name": "A"}}).AssertSucceeded()
	client.Get("/api/v1/sp_audit_logs").AssertOK().AssertJSONCount("data", 1)
	client.PostJSON("/api/v1/sp_audit_logs", map[string]any{"event": "created"}).AssertStatus(403)
	client.PatchJSON("/api/v1/sp_audit_logs/1", map[string]any{"event": "x"}).AssertStatus(403)
	client.Delete("/api/v1/sp_audit_logs/1").AssertStatus(403)
}

func TestJobIdentity(t *testing.T) {
	j := audit.WriteJob{}
	if j.JobName() != "sp-api.audit.write" {
		t.Fatalf("job name %q", j.JobName())
	}
	if o := j.JobOptions(); o.Tries != 3 || o.Timeout.Seconds() != 60 {
		t.Fatalf("PHP tries 3 / timeout 60: %+v", o)
	}
	var _ = events.Created
}

func TestStatsCountsByEventUserAndEntity(t *testing.T) {
	client := as(app(t, nil), "7")
	for _, j := range []audit.WriteJob{
		{Event: "created", Table: "accounts", EntityID: "1", UserID: "7", New: map[string]any{"id": 1, "name": "A"}},
		{Event: "updated", Table: "accounts", EntityID: "1", UserID: "7", Old: map[string]any{"name": "A"}, New: map[string]any{"name": "B"}},
		{Event: "created", Table: "orders", EntityID: "2", UserID: "8", New: map[string]any{"id": 2}},
	} {
		queuetest.Attempt(t, client.Context(), j).AssertSucceeded()
	}
	r := client.Get("/api/v1/sp_audit_logs/rpc/stats?entity_type=accounts")
	r.AssertOK()
	res := r.JSON[struct {
		Data struct {
			Total    float64            `json:"total"`
			ByEvent  map[string]float64 `json:"by_event"`
			ByUser   map[string]float64 `json:"by_user"`
			ByEntity map[string]float64 `json:"by_entity"`
		} `json:"data"`
	}]()
	d := res.Data
	if d.Total != 2 || d.ByEvent["created"] != 1 || d.ByEvent["updated"] != 1 || d.ByUser["7"] != 2 || d.ByEntity["accounts"] != 2 || len(d.ByEntity) != 1 {
		t.Fatalf("stats: %+v", d)
	}
}
