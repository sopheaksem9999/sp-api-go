package webhooks

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/queue"
	"go.laravel.com/str"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/events"
	"github.com/sopheaksem9999/sp-api-go/query"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Options are the webhook settings (PHP config/sp-webhooks.php).
type Options struct {
	Queue        string
	MaxPayload   int
	AllowPrivate bool
	// TenantRate is how many deliveries one tenant may dispatch per second
	// before the rest are spaced out.
	TenantRate int
	// TenantColumn is the tenant column of the webhook tables, "" when tenancy is off.
	TenantColumn string
	UUIDKeys     bool
}

// Sink turns committed RecordMutated events into deliveries.
type Sink struct {
	opts    Options
	tables  *schema.TableRegistry
	limiter *Limiter
}

// NewSink returns the sink. tables is used for the declared column order of a payload.
func NewSink(opts Options, tables *schema.TableRegistry) *Sink {
	return &Sink{opts: opts, tables: tables, limiter: NewLimiter(opts.TenantRate)}
}

// payloadHidden are dropped from every payload (PHP DispatchWebhookJob).
var payloadHidden = map[string]bool{"password": true, "remember_token": true, "deleted_at": true}

// Handle finds the active endpoints subscribed to the event, records one
// pending delivery per endpoint and queues its job. It runs after the write's
// commit, so a rolled-back write sends nothing; a failure here is returned to
// the caller, which logs it and never fails the write.
func (s *Sink) Handle(ctx context.Context, e events.RecordMutated) error {
	switch e.Action {
	case events.Created, events.Updated, events.Deleted:
	default:
		return nil
	}
	if IsWebhookTable(e.Table) {
		return nil
	}
	endpoints, err := s.endpoints(ctx, e)
	if err != nil || len(endpoints) == 0 {
		return err
	}
	body, err := s.body(e)
	if err != nil {
		return err
	}
	event := e.Table + "." + string(e.Action)
	types, err := crud.ReadColumnTypes(ctx, DeliveriesTable)
	if err != nil {
		return err
	}
	var firstErr error
	for _, ep := range endpoints {
		id, err := s.insertDelivery(ctx, types, ep, event, body, e)
		if err == nil {
			err = s.dispatch(ctx, DeliverJob{
				DeliveryID: id, EndpointID: idString(ep["id"]), Event: event, Body: string(body),
				TenantID: e.TenantID, TenantColumn: s.opts.TenantColumn, MaxBytes: s.opts.MaxPayload, AllowPrivate: s.opts.AllowPrivate,
			}, e.TenantID)
		}
		if err != nil {
			slog.ErrorContext(ctx, "sp-api: failed to queue a webhook delivery", "event", event, "endpoint", idString(ep["id"]), "error", err.Error())
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// endpoints are the active endpoints with a subscription matching the event.
func (s *Sink) endpoints(ctx context.Context, e events.RecordMutated) ([]map[string]any, error) {
	subTypes, err := crud.ReadColumnTypes(ctx, SubscriptionsTable)
	if err != nil {
		return nil, err
	}
	q := db.Table(SubscriptionsTable).WhereIn("table_name", []string{e.Table, "*"}).WhereIn("event", []string{string(e.Action), "*"})
	q = s.scopeTenant(q, subTypes, e.TenantID)
	subs, err := query.FetchRows(ctx, q)
	if err != nil {
		return nil, err
	}
	epTypes, err := crud.ReadColumnTypes(ctx, EndpointsTable)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []map[string]any
	for _, sub := range subs {
		id := idString(sub["endpoint_id"])
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		eq := db.Table(EndpointsTable).Where("id", "=", query.Typed(epTypes["id"], id)).Where("is_active", "=", true)
		eq = s.scopeTenant(eq, epTypes, e.TenantID)
		rows, err := query.FetchRows(ctx, eq.Limit(1))
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

func (s *Sink) scopeTenant(q *db.Query, types map[string]string, tenant string) *db.Query {
	if s.opts.TenantColumn == "" {
		return q
	}
	if tenant == "" {
		return q.WhereNull(s.opts.TenantColumn)
	}
	return q.Where(s.opts.TenantColumn, "=", query.Typed(types[s.opts.TenantColumn], tenant))
}

// body is json_encode($payload): the record without hidden attributes, columns
// in their declared order.
func (s *Sink) body(e events.RecordMutated) ([]byte, error) {
	payload := make(map[string]any, len(e.Record))
	for k, v := range e.Record {
		if !payloadHidden[k] {
			payload[k] = v
		}
	}
	var order []string
	if t, ok := s.tables.Get(e.Table); ok {
		for _, c := range t.Columns() {
			order = append(order, c.Name)
		}
	}
	return EncodePHPJSON(payload, order)
}

func (s *Sink) insertDelivery(ctx context.Context, types map[string]string, ep map[string]any, event string, body []byte, e events.RecordMutated) (string, error) {
	now := date.Now(ctx).UTC()
	values := map[string]any{
		"endpoint_id": idString(ep["id"]), "event": event, "payload": string(body), "status": statusPending,
		"created_at": now, "updated_at": now,
	}
	if s.opts.TenantColumn != "" {
		if e.TenantID == "" {
			values[s.opts.TenantColumn] = nil
		} else {
			values[s.opts.TenantColumn] = e.TenantID
		}
	}
	typed := make(db.Values, len(values)+1)
	for k, v := range values {
		typed[k] = query.Typed(types[k], v)
	}
	if s.opts.UUIDKeys {
		id := str.UUID7()
		typed["id"] = query.Typed(types["id"], id)
		return id, db.Table(DeliveriesTable).Insert(ctx, typed)
	}
	id, err := db.Table(DeliveriesTable).InsertGetID(ctx, typed)
	return strconv.FormatInt(id, 10), err
}

func (s *Sink) dispatch(ctx context.Context, job DeliverJob, tenant string) error {
	delay := s.limiter.Delay(ctx, tenant)
	var err error
	if s.opts.Queue != "" && s.opts.Queue != "default" {
		_, err = queue.OnQueue(s.opts.Queue).Delay(delay).Dispatch(ctx, job)
	} else {
		_, err = queue.Delay(delay).Dispatch(ctx, job)
	}
	return err
}

func idString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	case []byte:
		return string(x)
	}
	return fmt.Sprint(v)
}
