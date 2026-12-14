package spapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"go.laravel.com/queue"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/handlers"
	"github.com/sopheaksem9999/sp-api-go/modules/bulk"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// BulkJob is the queued form of `bulk/create|update|delete` with `?async=1` or
// an `X-Async-Process` header (PHP ProcessBulkOperationJob). The request was
// authorized and its payload validated before the job was queued; the job runs
// the same batch in one transaction as the request would have. The outcome is
// not stored (PHP has no job id or status route): a failure is logged and fails
// the job. A queue worker must run (or QUEUE_CONNECTION=sync).
type BulkJob struct {
	Operation string `json:"operation"`
	Table     string `json:"table"`
	// Items are the validated items, kept as raw JSON so numbers stay exact.
	Items    json.RawMessage `json:"items"`
	TenantID string          `json:"tenant_id,omitempty"`
	ActorID  string          `json:"actor_id,omitempty"`
	// Own is the caller's own-records restriction on the table, decided when the
	// request was queued (PHP restores the user and the job is scoped as them).
	Own *crud.OwnerScope `json:"own,omitempty"`
}

// JobName is the queue name of the job.
func (BulkJob) JobName() string { return "sp-api.bulk.run" }

// JobOptions: PHP's job sets no $tries, so one attempt; a batch is one
// transaction, so a failure leaves nothing behind either way.
func (BulkJob) JobOptions() queue.Options {
	return queue.Options{Tries: 1, Timeout: 10 * time.Minute}
}

// Handle runs the batch. A failure is logged and returned.
func (j BulkJob) Handle(ctx context.Context) error {
	err := j.run(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "sp-api: ProcessBulkOperationJob failed",
			"table", j.Table, "operation", j.Operation, "error", err.Error())
	}
	return err
}

func (j BulkJob) run(ctx context.Context) error {
	p := From(ctx)
	if p == nil || p.bulk == nil {
		return fmt.Errorf("bulk operations are not available")
	}
	t, ok := p.registry.tables.Get(j.Table)
	if !ok {
		return fmt.Errorf("table %q is not registered", j.Table)
	}
	dec := json.NewDecoder(bytes.NewReader(j.Items))
	dec.UseNumber()
	var items []any
	if err := dec.Decode(&items); err != nil {
		return fmt.Errorf("bad bulk payload: %w", err)
	}
	if j.TenantID != "" {
		ctx = handlers.WithTenant(ctx, j.TenantID)
	}
	if j.ActorID != "" {
		ctx = crud.WithActor(ctx, j.ActorID)
	}
	caller := crud.Caller{TenantID: j.TenantID, ActorID: j.ActorID, Own: j.Own}
	_, err := p.bulk.Typed(ctx, t, caller, bulk.Op(j.Operation), items, nil)
	return err
}

// dispatchBulk queues a validated batch.
func dispatchBulk(ctx context.Context, t *schema.TableSchema, c crud.Caller, op bulk.Op, items []any) error {
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	var own *crud.OwnerScope
	if c.Own != nil && c.Own.Table == t.Name() {
		own = c.Own
	}
	_, err = queue.Dispatch(ctx, BulkJob{
		Operation: string(op), Table: t.Name(), Items: raw, TenantID: c.TenantID, ActorID: c.ActorID, Own: own,
	})
	return err
}
