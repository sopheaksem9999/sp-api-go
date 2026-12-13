// Package events defines the event the package dispatches after every record
// write. It is a leaf package so the record service can dispatch it without
// importing the root package; spapi re-exports it as spapi.RecordMutated.
package events

// Action is what happened to a record. The wire name of the realtime event is
// `{table}.{action}`.
type Action string

const (
	Created  Action = "created"
	Updated  Action = "updated"
	Deleted  Action = "deleted"
	Restored Action = "restored"
	// Upserted is the one batched event of an upsert (PHP `upserted`): Record
	// carries {count, match_on, keys}.
	Upserted Action = "upserted"
)

// RecordMutated is dispatched with event.Dispatch from inside the write's
// transaction, so its listeners wait for the outermost commit and never run on
// a rollback. Record and Before are sanitized: no hidden column, no
// `deleted_at`.
type RecordMutated struct {
	Table  string
	Action Action
	// Record is the row after the write (the row before it, for a delete).
	Record map[string]any
	// Before is the row before an update or a published change; nil otherwise.
	Before   map[string]any
	TenantID string
	ActorID  string
	// Timestamp is ISO-8601 UTC, as PHP's toISOString().
	Timestamp string
	// Force is set on a permanent delete (Action stays Deleted).
	Force bool
	// SkipAudit asks the audit sink not to record the change (the caller wrote
	// its own audit row).
	SkipAudit bool
	// Nested marks a child row written through its parent's payload.
	Nested bool
}
