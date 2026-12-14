package crud

import (
	"context"
	"net/http"
	"slices"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/event"

	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/events"
	"github.com/sopheaksem9999/sp-api-go/query"
	"github.com/sopheaksem9999/sp-api-go/schema"
	"github.com/sopheaksem9999/sp-api-go/triggers"
)

func forbidden() *envelope.Error {
	return envelope.NewError(http.StatusForbidden, envelope.PermissionDenied, "Forbidden")
}

// runTriggers calls fn on each trigger of the table in registration order and
// stops at the first error, which rolls the write back.
func (s *Service) runTriggers(t *schema.TableSchema, fn func(triggers.RecordTrigger) error) error {
	for _, tr := range s.triggers.For(t.Name()) {
		if err := fn(tr); err != nil {
			return err
		}
	}
	return nil
}

func triggerContext(t *schema.TableSchema, c Caller, current map[string]any, force bool) triggers.TriggerContext {
	return triggers.TriggerContext{Table: t.Name(), ActorID: c.ActorID, TenantID: c.TenantID, Current: current, Force: force}
}

// timestamp is the event time, ISO-8601 UTC with microseconds (PHP toISOString).
func timestamp(ctx context.Context) string {
	return date.Now(ctx).UTC().Format("2006-01-02T15:04:05.000000Z")
}

// emit dispatches RecordMutated with the ctx of the write. Inside the write's
// transaction the framework holds the event until the outermost commit and drops
// it on a rollback; its package listeners (permission cache flush, and the
// audit, cache, webhook and broadcast sinks of later tasks) run after commit.
func (s *Service) emit(ctx context.Context, t *schema.TableSchema, c Caller, action events.Action, record, before map[string]any, force bool) error {
	return event.Dispatch(ctx, events.RecordMutated{
		Table: t.Name(), Action: action, Record: record, Before: before,
		TenantID: c.TenantID, ActorID: c.ActorID, Timestamp: timestamp(ctx), Force: force,
	})
}

// PublishOptions say who and which tenant a published change belongs to. An
// empty field stays empty: the caller names them (ctx is not consulted).
type PublishOptions struct {
	TenantID string
	ActorID  string
}

// Publish dispatches RecordMutated for a write made outside the record service
// (an RPC handler running its own SQL), with the same sanitizing and the same
// rule as a CRUD write: call it with the ctx of the write's transaction and the
// event waits for the commit; a rollback drops it. before and after are the row
// before and after the change (either may be nil); a delete with no after row
// publishes the before row. The row is sanitized with the table's schema.
func (s *Service) Publish(ctx context.Context, table string, action events.Action, before, after map[string]any, opts PublishOptions, skipAudit bool) error {
	t, ok := s.tables.Get(table)
	if !ok {
		return envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, "Dynamic Table ["+table+"] not found.")
	}
	b, a := sanitizeOrNil(t, before), sanitizeOrNil(t, after)
	record := a
	if record == nil {
		record = b
	}
	if record == nil {
		record = map[string]any{}
	}
	if action == events.Created || action == events.Restored {
		b = nil
	}
	ev := events.RecordMutated{
		Table: t.Name(), Action: action, Record: record, Before: b,
		TenantID: opts.TenantID, ActorID: opts.ActorID, Timestamp: timestamp(ctx), SkipAudit: skipAudit,
	}
	return event.Dispatch(ctx, ev)
}

// PublishEvent dispatches a prepared event as is, sanitizing its rows.
func (s *Service) PublishEvent(ctx context.Context, ev events.RecordMutated, opts PublishOptions) error {
	t, ok := s.tables.Get(ev.Table)
	if !ok {
		return envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, "Dynamic Table ["+ev.Table+"] not found.")
	}
	ev.Record, ev.Before = sanitizeOrNil(t, ev.Record), sanitizeOrNil(t, ev.Before)
	if ev.Record == nil {
		ev.Record = map[string]any{}
	}
	if ev.TenantID == "" {
		ev.TenantID = opts.TenantID
	}
	if ev.ActorID == "" {
		ev.ActorID = opts.ActorID
	}
	if ev.Timestamp == "" {
		ev.Timestamp = timestamp(ctx)
	}
	return event.Dispatch(ctx, ev)
}

func sanitizeOrNil(t *schema.TableSchema, row map[string]any) map[string]any {
	if row == nil {
		return nil
	}
	return SanitizeRecord(t, row)
}

// loadOne loads the one row matching q (visible columns, Present-ed) inside the
// write's transaction; notFound when there is none.
func (s *Service) loadOne(ctx context.Context, t *schema.TableSchema, q *db.Query, lock bool) (map[string]any, error) {
	q = q.Select(qualified(t, visibleColumns(t))...).Limit(1)
	if lock {
		q = q.LockForUpdate()
	}
	rows, err := query.FetchRows(query.WithRowTypes(ctx, s.pgTypes(ctx, t.Name())), q)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, notFound()
	}
	return Present(t, rows[0]), nil
}

// assertNoForeignMatches refuses an upsert that would overwrite a row the
// caller does not own (PHP OwnRecordsScope::assertNoForeignMatches). An upsert
// cannot carry the owner filter on its ON CONFLICT clause, so each item's match
// key, and its primary key when it names one, is probed first: any row holding
// the key that is not the caller's is a 403. The probe ignores the tenant and
// soft deletes, so a foreign-tenant or deleted collision fails closed too.
// Unique indexes beyond match_on and the primary key are not introspected.
func (s *Service) assertNoForeignMatches(ctx context.Context, t *schema.TableSchema, ts tenantScope, matchOn []string, batch []*prepared) error {
	for _, p := range batch {
		keys := [][]string{slices.Clone(matchOn)}
		if v, ok := p.values[t.Key()]; ok && v != nil {
			keys = append(keys, []string{t.Key()})
		}
		for _, cols := range keys {
			probe := db.Table(t.Name())
			for _, col := range cols {
				probe = s.eq(ctx, probe, t.Name(), col, p.values[col])
			}
			total, err := probe.Count(ctx)
			if err != nil {
				return err
			}
			if total == 0 {
				continue
			}
			mine, err := s.eq(ctx, probe, t.Name(), ts.ownColumn, ts.ownValue).Count(ctx)
			if err != nil {
				return err
			}
			if total > mine {
				return forbidden()
			}
		}
	}
	return nil
}
