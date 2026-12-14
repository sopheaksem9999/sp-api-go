package audit_test

import (
	"context"
	"encoding/json"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queuetest"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/events"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/modules/audit"
	"github.com/sopheaksem9999/sp-api-go/schema"
	"github.com/sopheaksem9999/sp-api-go/triggers"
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

func seedField(t *testing.T, client *laraveltest.Client) {
	t.Helper()
	for _, j := range []audit.WriteJob{
		{Event: "created", Table: "orders", EntityID: "5", UserID: "7", New: map[string]any{"id": 5, "status": "open"}},
		{Event: "updated", Table: "orders", EntityID: "5", UserID: "8", Old: map[string]any{"status": "open"}, New: map[string]any{"status": "paid"}},
		{Event: "updated", Table: "orders", EntityID: "5", UserID: "7", Old: map[string]any{"status": "paid"}, New: map[string]any{"status": "shipped"}},
		{Event: "updated", Table: "orders", EntityID: "5", UserID: "7", Old: map[string]any{"note": "a"}, New: map[string]any{"note": "b"}},
		{Event: "updated", Table: "orders", EntityID: "6", UserID: "7", Old: map[string]any{"status": "x"}, New: map[string]any{"status": "y"}},
	} {
		queuetest.Attempt(t, client.Context(), j).AssertSucceeded()
	}
}

func TestFieldTimelineListsOnlyTheFieldsChangesNewestFirst(t *testing.T) {
	client := as(app(t, nil), "7")
	seedField(t, client)
	res := client.Get("/api/v1/sp_audit_logs/rpc/field-timeline/orders/5/status").AssertOK().JSON[struct {
		Data []map[string]any `json:"data"`
	}]().Data
	if len(res) != 3 {
		t.Fatalf("created + two status updates, not the note change or another entity: %+v", res)
	}
	first := res[0]
	if first["new_value"] != "shipped" || first["old_value"] != "paid" || first["event"] != "updated" || first["user_id"] == nil || first["audit_log_id"] == nil || first["created_at"] == nil {
		t.Fatalf("newest first with the PHP row shape: %+v", first)
	}
	if last := res[2]; last["event"] != "created" || last["new_value"] != "open" || last["old_value"] != nil {
		t.Fatalf("the creation event reports the value it set: %+v", last)
	}
	limited := client.Get("/api/v1/sp_audit_logs/rpc/field-timeline/orders/5/status?limit=1").AssertOK().JSON[struct {
		Data []map[string]any `json:"data"`
	}]().Data
	if len(limited) != 1 {
		t.Fatalf("limit: %+v", limited)
	}
}

func TestFieldStatsAggregatesTheTimeline(t *testing.T) {
	client := as(app(t, nil), "7")
	seedField(t, client)
	d := client.Get("/api/v1/sp_audit_logs/rpc/field-stats/orders/5/status").AssertOK().JSON[struct {
		Data struct {
			Total   float64            `json:"total_changes"`
			Users   map[string]float64 `json:"changed_by_users"`
			Values  map[string]float64 `json:"value_frequency"`
			Current any                `json:"current_value"`
			First   any                `json:"first_changed_at"`
			Last    any                `json:"last_changed_at"`
		} `json:"data"`
	}]().Data
	if d.Total != 3 || d.Users["7"] != 2 || d.Users["8"] != 1 || d.Values["paid"] != 1 || d.Values["shipped"] != 1 || d.Current != "shipped" || d.First == nil || d.Last == nil {
		t.Fatalf("field stats: %+v", d)
	}
}

func TestFieldRoutesNeedAllThreeSegments(t *testing.T) {
	client := as(app(t, nil), "7")
	client.Get("/api/v1/sp_audit_logs/rpc/field-timeline/orders/5").AssertStatus(404)
	client.Get("/api/v1/sp_audit_logs/rpc/stats/orders/5/status").AssertStatus(404)
}

func TestFieldTimelineHidesExcludedAttributes(t *testing.T) {
	client := as(app(t, map[string]string{"SP_API_AUDIT_EXCLUDED_ATTRIBUTES": "status"}), "7")
	seedField(t, client)
	res := client.Get("/api/v1/sp_audit_logs/rpc/field-timeline/orders/5/status").AssertOK().JSON[struct {
		Data []any `json:"data"`
	}]().Data
	if len(res) != 0 {
		t.Fatalf("an excluded attribute has no history: %+v", res)
	}
}

type recordingAuthorizer struct{ asked *[][]string }

func (a recordingAuthorizer) Allows(_ context.Context, _ access.AuthenticatedPrincipal, c access.Check) (bool, error) {
	*a.asked = append(*a.asked, c.Permissions)
	return true, nil
}

func TestAuditRPCsAskForTheManageAuditLogsGate(t *testing.T) {
	var asked [][]string
	client := as(app(t, nil, func(r *spapi.Registry) {
		r.Authorizer(recordingAuthorizer{&asked})
		r.AuthorizeRPC(func(_ context.Context, _ string, perms []string) bool {
			asked = append(asked, perms)
			return true
		})
	}), "7")
	client.Get("/api/v1/sp_audit_logs/rpc/stats").AssertOK()
	found := false
	for _, p := range asked {
		for _, n := range p {
			if n == "manage-audit-logs" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("PHP gates the audit functions on the manage-audit-logs ability, asked %v", asked)
	}
}

func TestAuditRowCarriesIPUserAgentAndRequestID(t *testing.T) {
	client := as(app(t, nil), "7").WithHeader("User-Agent", "sp-test/1.0").WithHeader("X-Request-ID", "req-abc-1").WithIP("203.0.113.9")
	jobs := queuetest.New(client)
	client.PostJSON("/api/v1/accounts", map[string]any{"name": "Acme"}).AssertOK()
	got := jobs.Pushed[audit.WriteJob]()[0].Job
	if got.IPAddress != "203.0.113.9" || got.UserAgent != "sp-test/1.0" || got.RequestID != "req-abc-1" {
		t.Fatalf("the job must carry the request: %+v", got)
	}
	queuetest.Attempt(t, client.Context(), got).AssertSucceeded()
	client.AssertDatabaseHas("sp_audit_logs", db.Values{"ip_address": "203.0.113.9", "user_agent": "sp-test/1.0", "request_id": "req-abc-1"})
}

// PHP builds the audit payload from the same cast record the client gets (probe
// on the real package: new_data holds `"flag": true`, `"price": 9.5` and
// `"due": "2026-03-04T05:06:07.000000Z"`), so the stored rows carry the ISO
// timestamp and the typed values, not the raw database text.
func TestAuditRowsCarryTheCastRecordLikePHP(t *testing.T) {
	tables := append(testapp.Tables(), schema.NewTable("due_items").Public().
		Column("name", schema.TypeText).
		Column("flag", schema.TypeBoolean).Detail("flag", schema.ColumnInfo{DBType: "boolean"}).
		Column("price", schema.TypeNumber).Detail("price", schema.ColumnInfo{DBType: "numeric(10,2)"}).
		Column("due", schema.TypeTemporal).Detail("due", schema.ColumnInfo{DBType: "datetime"}).
		Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal))
	client := testapp.AutoConfigured(t, tables, func(r *spapi.Registry) { r.Authorizer(access.AllowAll) },
		laraveltest.Env(map[string]string{"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "true"}))
	testapp.CreateTables(t, client)
	testapp.CreateAuditTable(t, client, false)
	ctx := client.Context()
	pg := db.From(ctx).Dialect() == db.Postgres
	id, flag := "integer primary key autoincrement", "integer"
	if pg {
		id, flag = "bigserial primary key", "boolean"
	}
	if _, err := db.From(ctx).Exec(ctx, `create table due_items (id `+id+`, name text, flag `+flag+`, price numeric(10,2), due timestamp, created_at timestamp, updated_at timestamp)`); err != nil {
		t.Fatal(err)
	}
	jobs := queuetest.New(client)
	as(client, "7").PostJSON("/api/v1/due_items", map[string]any{"name": "A", "flag": true, "price": 9.5, "due": "2026-03-04 05:06:07"}).AssertOK()
	as(client, "7").PatchJSON("/api/v1/due_items/1", map[string]any{"name": "B"}).AssertOK()

	pushed := jobs.Pushed[audit.WriteJob]()
	if len(pushed) != 2 {
		t.Fatalf("jobs = %d", len(pushed))
	}
	for label, row := range map[string]map[string]any{"created new": pushed[0].Job.New, "updated old": pushed[1].Job.Old, "updated new": pushed[1].Job.New} {
		if row["flag"] != true || row["price"] != 9.5 || row["due"] != "2026-03-04T05:06:07.000000Z" {
			t.Errorf("%s = %#v", label, row)
		}
	}
}
