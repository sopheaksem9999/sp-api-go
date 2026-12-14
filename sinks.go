package spapi

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/sopheaksem9999/sp-api-go/events"
	"github.com/sopheaksem9999/sp-api-go/querycache"
)

// sink is one consumer of RecordMutated: the query cache, audit, webhooks and
// realtime broadcasts. A sink runs after the write's outermost commit (the
// framework holds the event until then and drops it on a rollback), so it never
// acts on a write that was rolled back.
type sink struct {
	name string
	run  func(ctx context.Context, e events.RecordMutated) error
}

// onMutated runs every sink. A failing or panicking sink is logged and never
// stops the others or fails the write, which is already committed.
func (p *Package) onMutated(ctx context.Context, e events.RecordMutated) error {
	for _, s := range p.sinks {
		runSink(ctx, s, e)
	}
	return nil
}

func runSink(ctx context.Context, s sink, e events.RecordMutated) {
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "sp-api: "+s.name+" sink panicked", "table", e.Table, "action", string(e.Action), "panic", fmt.Sprint(r))
		}
	}()
	if err := s.run(ctx, e); err != nil {
		slog.ErrorContext(ctx, "sp-api: "+s.name+" sink failed", "table", e.Table, "action", string(e.Action), "error", err)
	}
}

// cacheSink bumps the table's namespace version so cached reads of it miss.
func (p *Package) cacheSink(svc *querycache.Service) sink {
	return sink{name: "query cache", run: func(ctx context.Context, e events.RecordMutated) error {
		t, ok := p.registry.tables.Get(e.Table)
		if !ok {
			return nil
		}
		return svc.Bump(ctx, e.Table, querycache.TenantKey(p.records.TenantScoped(t), e.TenantID))
	}}
}
