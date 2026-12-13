// Package triggers is the hook point for host code that must run inside a
// record write: the hooks run in the write's transaction, with the ctx that
// carries it, so anything the hook writes with db.Table(...).Insert(ctx, ...)
// commits or rolls back with the record, and an error rolls the write back.
package triggers

import "context"

// TriggerContext is what a hook knows about the write.
type TriggerContext struct {
	Table string
	// ActorID is the authenticated principal, "" when the write is anonymous or
	// trusted (host code calling the record service directly).
	ActorID string
	// TenantID is the tenant of the write, "" when tenancy is off or unset.
	TenantID string
	// Current is the row as it stands before the write (before and after hooks
	// of an update, delete and restore); nil on a create.
	Current map[string]any
	// Force is set on the delete hooks of a permanent delete.
	Force bool
}

// RecordTrigger is the lifecycle of one table. Embed Base to implement only the
// hooks you need.
//
// A Before hook may change data (the column values about to be written). A hook
// returns an *envelope.Error to refuse the write with that response, or any
// other error to roll it back with a generic 500; the error text only goes to
// the server log.
type RecordTrigger interface {
	BeforeCreate(ctx context.Context, tc TriggerContext, data map[string]any) error
	AfterCreate(ctx context.Context, tc TriggerContext, record map[string]any) error
	BeforeUpdate(ctx context.Context, tc TriggerContext, data map[string]any) error
	AfterUpdate(ctx context.Context, tc TriggerContext, record map[string]any) error
	BeforeDelete(ctx context.Context, tc TriggerContext) error
	AfterDelete(ctx context.Context, tc TriggerContext, record map[string]any) error
	BeforeRestore(ctx context.Context, tc TriggerContext) error
	AfterRestore(ctx context.Context, tc TriggerContext, record map[string]any) error
}

// Base implements RecordTrigger with hooks that do nothing.
type Base struct{}

func (Base) BeforeCreate(context.Context, TriggerContext, map[string]any) error { return nil }
func (Base) AfterCreate(context.Context, TriggerContext, map[string]any) error  { return nil }
func (Base) BeforeUpdate(context.Context, TriggerContext, map[string]any) error { return nil }
func (Base) AfterUpdate(context.Context, TriggerContext, map[string]any) error  { return nil }
func (Base) BeforeDelete(context.Context, TriggerContext) error                 { return nil }
func (Base) AfterDelete(context.Context, TriggerContext, map[string]any) error  { return nil }
func (Base) BeforeRestore(context.Context, TriggerContext) error                { return nil }
func (Base) AfterRestore(context.Context, TriggerContext, map[string]any) error { return nil }

var _ RecordTrigger = Base{}
