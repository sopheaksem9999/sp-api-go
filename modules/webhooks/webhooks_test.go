package webhooks_test

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queuetest"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/modules/webhooks"
	"github.com/sopheaksem9999/sp-api-go/triggers"
)

const (
	hookURL = "https://93.184.216.34/hook"
	secret  = "whsec_s3cr3t_value"
)

type failAfterCreate struct{ triggers.Base }

func (failAfterCreate) AfterCreate(context.Context, triggers.TriggerContext, map[string]any) error {
	return context.DeadlineExceeded
}

func app(t *testing.T, env map[string]string, configure ...func(*spapi.Registry)) *laraveltest.Client {
	t.Helper()
	vars := map[string]string{"SP_LARAVEL_API_WEBHOOKS_ENABLED": "true"}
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
	testapp.CreateWebhookTables(t, client, false)
	return client
}

func as(c *laraveltest.Client, id string) *laraveltest.Client {
	return c.WithContext(func(ctx context.Context) context.Context { return crud.WithActor(ctx, id) })
}

func exec(t *testing.T, client *laraveltest.Client, q string, args ...any) {
	t.Helper()
	ctx := client.Context()
	if _, err := db.From(ctx).Exec(ctx, q, args...); err != nil {
		t.Fatal(err)
	}
}

// subscribe registers an active endpoint (id 1) listening to table/event.
func subscribe(t *testing.T, client *laraveltest.Client, url, table, event string) {
	t.Helper()
	exec(t, client, `insert into sp_webhook_endpoints (name, url, secret, is_active) values ('hook', ?, ?, true)`, url, secret)
	exec(t, client, `insert into sp_webhook_subscriptions (endpoint_id, table_name, event) values ('1', ?, ?)`, table, event)
}

type delivery struct {
	Event, Status string
	HTTPStatus    *int
	Body, Payload *string
}

func deliveries(t *testing.T, client *laraveltest.Client) []delivery {
	t.Helper()
	ctx := client.Context()
	r, err := db.From(ctx).QueryContext(ctx, `select event, status, response_status, response_body, payload from sp_webhook_deliveries order by id`)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var out []delivery
	for r.Next() {
		var d delivery
		if err := r.Scan(&d.Event, &d.Status, &d.HTTPStatus, &d.Body, &d.Payload); err != nil {
			t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

func TestCommittedWriteCreatesAPendingDeliveryAndQueuesTheJob(t *testing.T) {
	client := app(t, nil)
	subscribe(t, client, hookURL, "orders", "created")
	jobs := queuetest.New(client)

	client.PostJSON("/api/v1/orders", map[string]any{"number": "A-1", "status": "open"}).AssertOK()

	jobs.AssertPushedTimes[webhooks.DeliverJob](1)
	job := jobs.Pushed[webhooks.DeliverJob]()[0].Job
	if job.Event != "orders.created" || job.EndpointID != "1" || !strings.HasPrefix(job.Body, `{"id":1,`) || !strings.Contains(job.Body, `"number":"A-1","status":"open"`) {
		t.Fatalf("job: %+v", job)
	}
	raw, _ := json.Marshal(job)
	if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "93.184.216.34") {
		t.Fatalf("the queue payload must carry neither the secret nor the URL: %s", raw)
	}
	rows := deliveries(t, client)
	if len(rows) != 1 || rows[0].Status != "pending" || rows[0].Event != "orders.created" {
		t.Fatalf("deliveries: %+v", rows)
	}
}

func TestSubscriptionMatching(t *testing.T) {
	client := app(t, nil)
	subscribe(t, client, hookURL, "*", "*")
	exec(t, client, `insert into sp_webhook_endpoints (name, url, secret, is_active) values ('off', ?, ?, false)`, hookURL, secret)
	exec(t, client, `insert into sp_webhook_subscriptions (endpoint_id, table_name, event) values ('2', 'orders', 'created')`)
	jobs := queuetest.New(client)

	client.PostJSON("/api/v1/orders", map[string]any{"number": "A-1"}).AssertOK()
	client.PatchJSON("/api/v1/orders/1", map[string]any{"status": "paid"}).AssertOK()
	jobs.AssertPushedTimes[webhooks.DeliverJob](2) // wildcard endpoint only; the inactive one is skipped
	// the webhook tables never trigger webhooks themselves
	client.PostJSON("/api/v1/sp_webhook_endpoints", map[string]any{"name": "n", "url": hookURL, "secret": "x"})
	jobs.AssertPushedTimes[webhooks.DeliverJob](2)
}

func TestARolledBackWriteDeliversNothing(t *testing.T) {
	client := app(t, nil, func(r *spapi.Registry) { r.RecordTrigger("orders", failAfterCreate{}) })
	subscribe(t, client, hookURL, "orders", "created")
	jobs := queuetest.New(client)
	client.PostJSON("/api/v1/orders", map[string]any{"number": "A-1"})
	jobs.AssertNothingPushed()
	if len(deliveries(t, client)) != 0 {
		t.Fatal("a rolled-back write must leave no delivery row")
	}
}

func job(body string) webhooks.DeliverJob {
	return webhooks.DeliverJob{DeliveryID: "1", EndpointID: "1", Event: "orders.created", Body: body, MaxBytes: 1 << 20}
}

func pending(t *testing.T, client *laraveltest.Client) {
	t.Helper()
	exec(t, client, `insert into sp_webhook_deliveries (endpoint_id, event, payload, status) values ('1', 'orders.created', '{}', 'pending')`)
}

func TestDeliverySendsSignedBytesAndMarksDelivered(t *testing.T) {
	client := app(t, nil)
	subscribe(t, client, hookURL, "orders", "created")
	pending(t, client)
	fake := httpclienttest.New(client).Respond("https://93.184.216.34/*", httpclienttest.Text("ok"))
	body := `{"id":1,"name":"Café \/ x"}`

	queuetest.Attempt(t, client.Context(), job(body)).AssertSucceeded()

	fake.AssertSent(func(r *httpclienttest.Request) bool {
		return r.Method == "POST" && r.URL == hookURL && string(r.Body) == body &&
			r.HasHeader(webhooks.EventHeader, "orders.created") &&
			r.HasHeader(webhooks.SignatureHeader, webhooks.Sign([]byte(body), secret)) &&
			strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
	})
	rows := deliveries(t, client)
	if rows[0].Status != "delivered" || rows[0].HTTPStatus == nil || *rows[0].HTTPStatus != 200 {
		t.Fatalf("delivery: %+v", rows[0])
	}
}

func TestNon2xxFailsTheDeliveryAndRetriesWithPHPBackoff(t *testing.T) {
	client := app(t, nil)
	subscribe(t, client, hookURL, "orders", "created")
	pending(t, client)
	httpclienttest.New(client).Respond("https://93.184.216.34/*", httpclienttest.Status(500).WithBody([]byte("boom")))

	// Attempt makes one attempt and never retries: a plain error is a retryable failure
	if res := queuetest.Attempt(t, client.Context(), job(`{"id":1}`)).AssertFailed(); !res.Retryable {
		t.Fatal("a non-2xx answer must be retried by the queue")
	}
	rows := deliveries(t, client)
	if rows[0].Status != "failed" || rows[0].HTTPStatus == nil || *rows[0].HTTPStatus != 500 {
		t.Fatalf("delivery: %+v", rows[0])
	}
	opts := webhooks.DeliverJob{}.JobOptions()
	if opts.Tries != 3 || len(opts.Backoff) != 3 || opts.Backoff[0] != time.Minute || opts.Backoff[1] != 5*time.Minute || opts.Backoff[2] != 10*time.Minute {
		t.Fatalf("PHP: tries 3, backoff 60/300/600: %+v", opts)
	}
	if (webhooks.DeliverJob{}).JobName() != "sp-api.webhook.deliver" {
		t.Fatal("job name")
	}
}

func TestOversizedPayloadIs413AndSSRFTargetIs400AndNeitherIsSent(t *testing.T) {
	client := app(t, nil)
	subscribe(t, client, hookURL, "orders", "created")
	pending(t, client)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.Status(200))

	big := job(`{"id":1,"pad":"` + strings.Repeat("x", 100) + `"}`)
	big.MaxBytes = 50
	queuetest.Attempt(t, client.Context(), big).AssertSucceeded() // no retry: the payload will not shrink
	if r := deliveries(t, client)[0]; r.Status != "failed" || r.HTTPStatus == nil || *r.HTTPStatus != 413 {
		t.Fatalf("oversized: %+v", r)
	}

	exec(t, client, `update sp_webhook_endpoints set url = 'http://127.0.0.1:8080/hook'`)
	exec(t, client, `update sp_webhook_deliveries set status = 'pending', response_status = null`)
	queuetest.Attempt(t, client.Context(), job(`{"id":1}`)).AssertSucceeded()
	if r := deliveries(t, client)[0]; r.Status != "failed" || r.HTTPStatus == nil || *r.HTTPStatus != 400 {
		t.Fatalf("ssrf: %+v", r)
	}
	fake.AssertNothingSent()
}

func TestAllowPrivateLiftsTheAddressCheck(t *testing.T) {
	client := app(t, nil)
	subscribe(t, client, "http://127.0.0.1:8080/hook", "orders", "created")
	pending(t, client)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.Status(200))
	j := job(`{"id":1}`)
	j.AllowPrivate = true
	queuetest.Attempt(t, client.Context(), j).AssertSucceeded()
	fake.AssertSentCount(1)
}

func TestDeactivatedOrDeletedEndpointIsNotCalled(t *testing.T) {
	client := app(t, nil)
	subscribe(t, client, hookURL, "orders", "created")
	pending(t, client)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.Status(200))
	exec(t, client, `update sp_webhook_endpoints set is_active = false`)
	queuetest.Attempt(t, client.Context(), job(`{"id":1}`)).AssertSucceeded()
	fake.AssertNothingSent()
	if r := deliveries(t, client)[0]; r.Status != "failed" {
		t.Fatalf("an inactive endpoint fails the delivery: %+v", r)
	}
}

func TestSecretNeverLeaksIntoStoredResponsesOrTheAPI(t *testing.T) {
	client := app(t, nil)
	subscribe(t, client, hookURL, "orders", "created")
	pending(t, client)
	httpclienttest.New(client).Respond("*", httpclienttest.Status(502).WithBody([]byte("echo "+secret+" and "+webhooks.Sign([]byte(`{"id":1}`), secret))))

	queuetest.Attempt(t, client.Context(), job(`{"id":1}`)).AssertFailed()
	r := deliveries(t, client)[0]
	if r.Body == nil || strings.Contains(*r.Body, secret) || strings.Contains(*r.Body, webhooks.Sign([]byte(`{"id":1}`), secret)) {
		t.Fatalf("the stored response must be redacted: %v", r.Body)
	}
	if res := as(client, "1").GetJSON("/api/v1/sp_webhook_endpoints").AssertOK(); strings.Contains(res.Body, secret) || strings.Contains(res.Body, `"secret"`) {
		t.Fatalf("the secret is hidden over the API: %s", res.Body)
	}
}

func TestDeliveriesAreReadOnlyOverTheAPI(t *testing.T) {
	client := app(t, nil)
	client.PostJSON("/api/v1/sp_webhook_deliveries", map[string]any{"endpoint_id": "1", "event": "x", "payload": "{}", "status": "pending"}).AssertForbidden()
}

func TestSlotsSpaceOutOneTenantsDeliveriesWithoutDelayingAnother(t *testing.T) {
	client := app(t, nil)
	ctx := client.Context()
	l := webhooks.NewLimiter(2) // two deliveries per second per tenant
	var a []time.Duration
	for i := 0; i < 5; i++ {
		a = append(a, l.Delay(ctx, "tenant-a"))
	}
	if a[0] != 0 {
		t.Fatalf("the first delivery is not delayed: %v", a)
	}
	for i := 1; i < len(a); i++ {
		if a[i] <= a[i-1] {
			t.Fatalf("a busy tenant's deliveries must be spread out: %v", a)
		}
	}
	if a[4] < 1500*time.Millisecond {
		t.Fatalf("five deliveries at 2/s span two seconds: %v", a)
	}
	if b := l.Delay(ctx, "tenant-b"); b != 0 {
		t.Fatalf("another tenant must not wait behind tenant-a: %v", b)
	}
}

func TestBurstDeliveriesAreDispatchedWithGrowingDelays(t *testing.T) {
	client := app(t, map[string]string{"SP_API_WEBHOOKS_TENANT_RATE": "2"})
	subscribe(t, client, hookURL, "orders", "created")
	jobs := queuetest.New(client)
	for _, n := range []string{"A", "B", "C", "D"} {
		client.PostJSON("/api/v1/orders", map[string]any{"number": n}).AssertOK()
	}
	got := jobs.Pushed[webhooks.DeliverJob]()
	if len(got) != 4 || got[0].Delay != 0 || got[3].Delay < time.Second {
		var d []time.Duration
		for _, j := range got {
			d = append(d, j.Delay)
		}
		t.Fatalf("delays %v", d)
	}
}

// PHP builds the payload from the HTTP response data, so its timestamps are the
// response cast: `Y-m-d\TH:i:s.u\Z`, never the stored `Y-m-d H:i:s`.
func TestPayloadTimestampsAreISO(t *testing.T) {
	client := app(t, nil)
	subscribe(t, client, hookURL, "orders", "*")
	jobs := queuetest.New(client)
	client.PostJSON("/api/v1/orders", map[string]any{"number": "A-1"}).AssertOK()
	client.PatchJSON("/api/v1/orders/1", map[string]any{"status": "paid"}).AssertOK()
	client.Delete("/api/v1/orders/1").AssertOK()
	iso := regexp.MustCompile(`"(created|updated)_at":"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{6}Z"`)
	for _, j := range jobs.Pushed[webhooks.DeliverJob]() {
		if got := iso.FindAllString(j.Job.Body, -1); len(got) != 2 {
			t.Errorf("%s: want ISO created_at and updated_at, body = %s", j.Job.Event, j.Job.Body)
		}
	}
	if n := len(jobs.Pushed[webhooks.DeliverJob]()); n != 3 {
		t.Fatalf("deliveries = %d", n)
	}
}
