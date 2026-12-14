package spapi

import (
	"context"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/events"
)

// RecordMutated is dispatched after every record write, from inside the write's
// transaction with event.Dispatch: the framework holds it until the outermost
// commit and drops it on a rollback. Hosts listen with laravel.Listen.
type RecordMutated = events.RecordMutated

// PublishOptions name the tenant and actor of a published change.
type PublishOptions = crud.PublishOptions

// PublishEvent emits the same RecordMutated a CRUD write emits, for a change the
// host made itself (an RPC handler writing with db.Table or raw SQL). Call it
// with the ctx of the transaction that wrote: the event is then held until the
// outermost commit and never emitted on a rollback. before and after are the row
// before and after (either may be nil); hidden columns are stripped.
func (p *Package) PublishEvent(ctx context.Context, table string, action events.Action, before, after map[string]any, opts PublishOptions) error {
	return p.records.Publish(ctx, table, action, before, after, opts, false)
}

// PublishEventWithoutAudit is PublishEvent for a caller that wrote its own audit
// row: the event asks the audit sink to skip it.
func (p *Package) PublishEventWithoutAudit(ctx context.Context, table string, action events.Action, before, after map[string]any, opts PublishOptions) error {
	return p.records.Publish(ctx, table, action, before, after, opts, true)
}

// PublishEvents publishes a batch of prepared events through the same path. An
// event's own TenantID / ActorID win over opts.
func (p *Package) PublishEvents(ctx context.Context, evs []RecordMutated, opts PublishOptions) error {
	for _, ev := range evs {
		if err := p.records.PublishEvent(ctx, ev, opts); err != nil {
			return err
		}
	}
	return nil
}
