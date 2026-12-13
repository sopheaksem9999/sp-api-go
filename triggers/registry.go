package triggers

import "sync"

// Registry holds the triggers of each table, in registration order.
type Registry struct {
	mu     sync.RWMutex
	byName map[string][]RecordTrigger
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{byName: map[string][]RecordTrigger{}} }

// Register adds a trigger to a table. A nil trigger is ignored.
func (r *Registry) Register(table string, t RecordTrigger) {
	if t == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byName[table] = append(r.byName[table], t)
}

// For returns the triggers of a table in registration order.
func (r *Registry) For(table string) []RecordTrigger {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]RecordTrigger(nil), r.byName[table]...)
}
