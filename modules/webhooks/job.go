package webhooks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/httpclient"
	"go.laravel.com/queue"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/query"
)

const (
	statusDelivered = "delivered"
	statusFailed    = "failed"
	statusPending   = "pending"
	// storedBodyMax is how much of a response is kept on the delivery row.
	storedBodyMax = 2000
)

// DeliverJob sends one delivery. It carries the exact bytes to sign and send,
// the ids of the rows involved and the limits, but neither the URL nor the
// secret: both are read from the endpoint when the job runs, so they never sit
// in the queue's storage and an endpoint edited or deactivated after dispatch is
// honoured.
type DeliverJob struct {
	DeliveryID string `json:"delivery_id"`
	EndpointID string `json:"endpoint_id"`
	Event      string `json:"event"`
	// Body is json_encode($payload) as PHP writes it: signed and sent verbatim.
	Body         string `json:"body"`
	TenantID     string `json:"tenant_id,omitempty"`
	TenantColumn string `json:"tenant_column,omitempty"`
	MaxBytes     int    `json:"max_bytes"`
	AllowPrivate bool   `json:"allow_private,omitempty"`
}

// JobName is the queue name of the job.
func (DeliverJob) JobName() string { return "sp-api.webhook.deliver" }

// JobOptions are PHP's $tries = 3 and backoff [60, 300, 600].
func (DeliverJob) JobOptions() queue.Options {
	return queue.Options{
		Tries:   3,
		Backoff: []time.Duration{60 * time.Second, 300 * time.Second, 600 * time.Second},
		Timeout: 30 * time.Second,
	}
}

// Handle makes one attempt. A non-2xx answer or a transport failure is returned
// so the queue retries; a payload over the limit, an endpoint that is gone or
// off, and a target the SSRF guard refuses are final and are not retried.
func (j DeliverJob) Handle(ctx context.Context) error {
	endpoint, err := j.endpoint(ctx)
	if err != nil {
		return err
	}
	if endpoint == nil || !truthy(endpoint["is_active"]) {
		return j.record(ctx, statusFailed, 0, "endpoint is missing or inactive")
	}
	url, _ := endpoint["url"].(string)
	signing, _ := endpoint["secret"].(string)
	redact := func(s string) string { return redactSecrets(s, signing, Sign([]byte(j.Body), signing)) }

	if j.MaxBytes > 0 && len(j.Body) > j.MaxBytes {
		return j.record(ctx, statusFailed, http.StatusRequestEntityTooLarge, "payload exceeds the maximum size")
	}
	guard := Guard{AllowPrivate: j.AllowPrivate}
	if err := guard.Validate(ctx, url); err != nil {
		return j.record(ctx, statusFailed, http.StatusBadRequest, redact(err.Error()))
	}

	res, err := httpclient.Transport(guard.Transport()).CheckRedirect(NoRedirects).RedactURL().
		Header(EventHeader, j.Event).Header(SignatureHeader, Sign([]byte(j.Body), signing)).
		Body([]byte(j.Body), "application/json").TotalTimeout(10*time.Second).Post(ctx, url)
	if err != nil {
		msg := redact(err.Error())
		slog.WarnContext(ctx, "sp-api: webhook delivery failed", "event", j.Event, "endpoint", j.EndpointID, "error", msg)
		if rerr := j.record(ctx, statusFailed, 0, msg); rerr != nil {
			return rerr
		}
		return errors.New(msg)
	}
	body := truncate(redact(res.Text()), storedBodyMax)
	if res.Successful() {
		return j.record(ctx, statusDelivered, res.Status, body)
	}
	if err := j.record(ctx, statusFailed, res.Status, body); err != nil {
		return err
	}
	return fmt.Errorf("webhook endpoint answered HTTP %d", res.Status)
}

func (j DeliverJob) endpoint(ctx context.Context) (map[string]any, error) {
	types, err := crud.ReadColumnTypes(ctx, EndpointsTable)
	if err != nil {
		return nil, err
	}
	q := db.Table(EndpointsTable).Where("id", "=", query.Typed(types["id"], j.EndpointID))
	if j.TenantColumn != "" && j.TenantID != "" {
		q = q.Where(j.TenantColumn, "=", query.Typed(types[j.TenantColumn], j.TenantID))
	}
	rows, err := query.FetchRows(ctx, q.Limit(1))
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// record updates the delivery row. status 0 means no HTTP status.
func (j DeliverJob) record(ctx context.Context, status string, httpStatus int, body string) error {
	if j.DeliveryID == "" {
		return nil
	}
	types, err := crud.ReadColumnTypes(ctx, DeliveriesTable)
	if err != nil {
		return err
	}
	set := map[string]any{"status": status, "response_body": truncate(body, storedBodyMax), "updated_at": date.Now(ctx).UTC()}
	if httpStatus > 0 {
		set["response_status"] = httpStatus
	} else {
		set["response_status"] = nil
	}
	typed := make(map[string]any, len(set))
	for k, v := range set {
		typed[k] = query.Typed(types[k], v)
	}
	_, err = db.Table(DeliveriesTable).Where("id", "=", query.Typed(types["id"], j.DeliveryID)).Update(ctx, typed)
	return err
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x != 0
	case int:
		return x != 0
	case string:
		return x == "1" || strings.EqualFold(x, "true") || x == "t"
	}
	return false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "...[truncated]"
}

// redactSecrets removes the signing secret and the signature from text that is
// stored or logged (a receiver may echo the request back).
func redactSecrets(s string, secrets ...string) string {
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "[redacted]")
		}
	}
	return s
}
