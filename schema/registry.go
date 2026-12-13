package schema

import (
	"fmt"
	"sort"
	"sync"
)

// TableRegistry is the set of tables the API serves. The zero value is not
// usable; call NewRegistry.
type TableRegistry struct {
	mu     sync.RWMutex
	tables map[string]*TableSchema
}

// NewRegistry returns an empty registry.
func NewRegistry() *TableRegistry {
	return &TableRegistry{tables: map[string]*TableSchema{}}
}

// RegisterTable adds a table. A nil table, an empty name or a name registered
// twice is an error.
func (r *TableRegistry) RegisterTable(t *TableSchema) error {
	switch {
	case t == nil:
		return fmt.Errorf("schema: cannot register a nil table")
	case t.name == "":
		return fmt.Errorf("schema: a table needs a name")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tables[t.name]; exists {
		return fmt.Errorf("schema: table %q is already registered", t.name)
	}
	t.registry = r
	r.tables[t.name] = t
	return nil
}

// Get returns a table by name.
func (r *TableRegistry) Get(name string) (*TableSchema, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tables[name]
	return t, ok
}

// List returns every table, ordered by name.
func (r *TableRegistry) List() []*TableSchema {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tables))
	for name := range r.tables {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]*TableSchema, 0, len(names))
	for _, name := range names {
		out = append(out, r.tables[name])
	}
	return out
}
