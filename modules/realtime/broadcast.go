// Package realtime broadcasts committed record changes (PHP RecordMutated as a
// ShouldBroadcast event): channel `private-tenant.{id}` (`tenant.global` without
// a tenant), event `{table}.{action}`, payload
// {table, action, record, tenant_id, timestamp}.
//
// # Send or SendNow
//
// The sink uses broadcast.Send, which queues the publish. PHP's event is
// ShouldBroadcast, which also queues it, and queueing keeps a slow or down
// Reverb off the request path: the write has already committed, so nothing
// should wait on the socket server. A deployment with no queue worker can set
// SP_BROADCAST_NOW=true to publish synchronously with broadcast.SendNow; a
// failed publish is then logged and never fails the write.
package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"slices"

	"go.laravel.com/broadcast"

	"github.com/sopheaksem9999/sp-api-go/events"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// MaxPayloadBytes is the largest message Pusher-protocol servers accept
// (PHP drops anything bigger, with a log line).
const MaxPayloadBytes = 10000

// GlobalTenant names the channel used when a write has no tenant.
const GlobalTenant = "global"

// Options are the realtime settings (PHP record.broadcast_events,
// record.broadcast_tables).
type Options struct {
	// Tables restricts broadcasting to these tables; empty means every table.
	Tables []string
	// Now publishes synchronously instead of queueing.
	Now bool
}

// Sink turns committed RecordMutated events into broadcasts.
type Sink struct {
	opts   Options
	tables *schema.TableRegistry
}

// NewSink returns the sink. tables supplies each table's key and its
// disableBroadcast flag.
func NewSink(opts Options, tables *schema.TableRegistry) *Sink {
	return &Sink{opts: opts, tables: tables}
}

var safeTenant = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// SafeTenant reports whether id can be part of a channel name. A tenant id with
// a separator, a space or a wildcard could name another channel, and "global"
// would collide with the no-tenant channel, so those are never published.
func SafeTenant(id string) bool { return id != GlobalTenant && safeTenant.MatchString(id) }

// Handle broadcasts one event. Skipped events (a disabled table, an unsafe
// tenant, an oversized payload) return nil; the reason is logged.
func (s *Sink) Handle(ctx context.Context, e events.RecordMutated) error {
	if len(s.opts.Tables) > 0 && !slices.Contains(s.opts.Tables, e.Table) {
		return nil
	}
	key := "id"
	if t, ok := s.tables.Get(e.Table); ok {
		if t.BroadcastDisabled() {
			return nil
		}
		key = t.Key()
	}
	tenant := e.TenantID
	if tenant == "" {
		tenant = GlobalTenant
	} else if !SafeTenant(tenant) {
		slog.WarnContext(ctx, "sp-api: broadcast skipped, the tenant id cannot name a channel", "table", e.Table, "action", string(e.Action))
		return nil
	}
	payload := map[string]any{
		"table": e.Table, "action": string(e.Action), "record": record(e, key),
		"tenant_id": nil, "timestamp": e.Timestamp,
	}
	if e.TenantID != "" {
		payload["tenant_id"] = e.TenantID
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if len(raw) > MaxPayloadBytes {
		slog.WarnContext(ctx, "sp-api: broadcast dropped, the payload exceeds the limit",
			"table", e.Table, "action", string(e.Action), "bytes", len(raw), "limit", MaxPayloadBytes)
		return nil
	}
	channel, name := broadcast.Private("tenant."+tenant), e.Table+"."+string(e.Action)
	if s.opts.Now {
		return broadcast.SendNow(ctx, channel, name, payload)
	}
	return broadcast.Send(ctx, channel, name, payload)
}

// record is the payload's record: deletes and restores carry only a marker and
// the id (PHP RecordMutated), everything else the row.
func record(e events.RecordMutated, key string) any {
	switch e.Action {
	case events.Deleted:
		return map[string]any{"deleted": 1, "id": e.Record[key]}
	case events.Restored:
		return map[string]any{"restored": 1, "id": e.Record[key]}
	}
	return e.Record
}
