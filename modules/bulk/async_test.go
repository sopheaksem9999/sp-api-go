package bulk_test

import (
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/queuetest"

	spapi "github.com/sopheaksem9999/sp-api-go"
)

// PHP: `?async=1` (or a truthy X-Async-Process header) on bulk create, update
// and delete validates, then queues ProcessBulkOperationJob and answers 202
// {status: queued, message}. Nothing is written until the job runs.
func TestAsyncBulkQueuesAndAnswers202(t *testing.T) {
	client := app(t)
	jobs := queuetest.New(client)
	res := client.PostJSON("/api/v1/accounts/bulk/create?async=1", accounts("A", "B")).AssertStatus(202)
	res.AssertJSONPath("success", true).AssertJSONPath("error_code", float64(0)).
		AssertJSONPath("data.status", "queued").AssertJSONPath("data.message", "Bulk operation queued for processing")
	client.AssertDatabaseEmpty("accounts")
	jobs.AssertPushedTimes[spapi.BulkJob](1)
	got := jobs.Pushed[spapi.BulkJob]()[0].Job
	if got.Operation != "create" || got.Table != "accounts" || got.ActorID != "7" {
		t.Fatalf("job = %+v", got)
	}
}

func TestAsyncTriggers(t *testing.T) {
	for name, tc := range map[string]struct {
		path, header string
		queued       bool
	}{
		"1":          {"?async=1", "", true},
		"true":       {"?async=true", "", true},
		"on":         {"?async=on", "", true},
		"false":      {"?async=false", "", false},
		"0":          {"?async=0", "", false},
		"header":     {"", "1", true},
		"header yes": {"", "yes", true},
		"header 0":   {"", "0", false},
	} {
		t.Run(name, func(t *testing.T) {
			client := app(t)
			queuetest.New(client) // record the job instead of running it inline
			if tc.header != "" {
				client = client.WithHeader("X-Async-Process", tc.header)
			}
			res := client.PostJSON("/api/v1/accounts/bulk/create"+tc.path, accounts("A"))
			if tc.queued {
				res.AssertStatus(202)
				client.AssertDatabaseEmpty("accounts")
			} else {
				res.AssertOK()
				client.AssertDatabaseCount("accounts", 1)
			}
		})
	}
}

// Validation runs before the dispatch (PHP): a bad payload is still 422.
func TestAsyncStillValidatesFirst(t *testing.T) {
	client := app(t)
	jobs := queuetest.New(client)
	client.PostJSON("/api/v1/accounts/bulk/update?async=1", []map[string]any{{"name": "no id"}}).AssertStatus(422)
	client.PostJSON("/api/v1/accounts/bulk/create?async=1", []any{}).AssertStatus(422)
	client.PostJSON("/api/v1/accounts/bulk/delete?async=1", []any{""}).AssertStatus(422)
	jobs.AssertNothingPushed()
}

// Upsert and the mixed /bulk route have no async branch in PHP: they run now.
func TestAsyncDoesNotApplyToUpsertOrMixed(t *testing.T) {
	client := app(t)
	jobs := queuetest.New(client)
	client.PostJSON("/api/v1/accounts/bulk/upsert?match_on=email&async=1", accounts("U")).AssertOK()
	client.PostJSON("/api/v1/accounts/bulk?async=1", accounts("M")).AssertOK()
	client.AssertDatabaseCount("accounts", 2)
	jobs.AssertNotPushed[spapi.BulkJob]()
}

func TestAsyncJobsDoTheWork(t *testing.T) {
	client := app(t)
	jobs := queuetest.New(client)
	client.PostJSON("/api/v1/accounts/bulk/create?async=1", accounts("A", "B", "C")).AssertStatus(202)
	run := func(i int) {
		t.Helper()
		queuetest.Attempt(t, client.Context(), jobs.Pushed[spapi.BulkJob]()[i].Job).AssertSucceeded()
	}
	run(0)
	client.AssertDatabaseCount("accounts", 3)
	client.AssertDatabaseHas("accounts", db.Values{"id": 1, "name": "A"})

	client.PostJSON("/api/v1/accounts/bulk/update?async=1", []map[string]any{{"id": 1, "name": "A2"}, {"id": 2, "name": "B2"}}).AssertStatus(202)
	run(1)
	client.AssertDatabaseHas("accounts", db.Values{"id": 1, "name": "A2"})

	client.PostJSON("/api/v1/accounts/bulk/delete?async=1", []any{1, 2, 2}).AssertStatus(202)
	run(2)
	client.Get("/api/v1/accounts").AssertOK().AssertJSONCount("data", 1).AssertJSONPath("data.0.id", float64(3))
}

// A failing batch fails the job (PHP rethrows) and rolls every item back.
func TestAsyncJobFailureRollsBackAndFailsTheJob(t *testing.T) {
	client := app(t)
	jobs := queuetest.New(client)
	items := append(accounts("A", "B"), map[string]any{"email": "nameless@x.test"})
	client.PostJSON("/api/v1/accounts/bulk/create?async=1", items).AssertStatus(202)
	queuetest.Attempt(t, client.Context(), jobs.Pushed[spapi.BulkJob]()[0].Job).AssertFailed()
	client.AssertDatabaseEmpty("accounts")
}

// The job writes as the queued tenant and actor, and in that tenant only.
func TestAsyncJobKeepsTenantAndActor(t *testing.T) {
	client := app(t, env(map[string]string{"SP_ENABLE_TENANT_ID": "true"}))
	jobs := queuetest.New(client)
	one := client.WithHeader("X-Tenant-ID", "1")
	one.PostJSON("/api/v1/notes/bulk/create?async=1", []map[string]any{{"body": "a", "tenant_id": 2}}).AssertStatus(202)
	got := jobs.Pushed[spapi.BulkJob]()[0].Job
	if got.TenantID != "1" || got.ActorID != "7" {
		t.Fatalf("job = %+v", got)
	}
	queuetest.Attempt(t, client.Context(), got).AssertSucceeded()
	client.AssertDatabaseHas("notes", db.Values{"body": "a", "tenant_id": 1})

	// a tenant-2 delete of tenant 1's row queued as tenant 2 touches nothing
	two := client.WithHeader("X-Tenant-ID", "2")
	two.PostJSON("/api/v1/notes/bulk/delete?async=1", []int{1}).AssertStatus(202)
	queuetest.Attempt(t, client.Context(), jobs.Pushed[spapi.BulkJob]()[1].Job).AssertSucceeded()
	client.AssertDatabaseHas("notes", db.Values{"id": 1, "deleted_at": nil})
}
