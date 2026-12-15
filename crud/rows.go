package crud

import (
	"context"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/query"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// RowsQuery selects rows of one table for host code that needs more than the
// presented record: every declared column, hidden ones included. It is for
// built-in modules (attachments read `disk` and `path`, which no response may
// carry); the result must never be returned to a client as is.
type RowsQuery struct {
	// Equal matches column = value; every entry must hold.
	Equal map[string]any
	// In matches column in (values); an empty list matches nothing.
	In map[string][]any
	// AfterKey keeps rows whose primary key, compared as text, is greater.
	AfterKey string
	// AnyTenant reads across tenants (a cleanup job has no request). Rows carry
	// their tenant column; act on them through a Caller for that tenant.
	AnyTenant bool
	// IncludeTrashed also returns soft-deleted rows of a table with soft deletes
	// (a cleanup or a permanent removal); by default they are hidden, as in every
	// other read. It changes nothing for a table without soft deletes.
	IncludeTrashed bool
	// Limit caps the result; 0 is no cap. Rows come back in primary key order.
	Limit int
}

// Rows reads the rows of t that match q, scoped to the caller's tenant (never
// narrowed to own rows: the caller of this method decides who may see what).
func (s *Service) Rows(ctx context.Context, t *schema.TableSchema, c Caller, q RowsQuery) ([]map[string]any, error) {
	var ts tenantScope
	if !q.AnyTenant {
		var terr *envelope.Error
		if ts, terr = s.tenantOnly(t, c); terr != nil {
			return nil, terr
		}
	}
	var out []map[string]any
	err := s.readTx(ctx, c, func(ctx context.Context) error {
		ctx = query.WithRowTypes(ctx, s.pgTypes(ctx, t.Name()))
		cols := make([]string, 0, len(t.Columns()))
		for _, col := range t.Columns() {
			cols = append(cols, t.Name()+"."+col.Name)
		}
		stmt := s.table(ctx, t, ts).Select(cols...)
		if !q.IncludeTrashed {
			stmt = withTrashed(t, stmt, trashedNone)
		}
		for col, v := range q.Equal {
			stmt = s.eq(ctx, stmt, t.Name(), col, v)
		}
		for col, values := range q.In {
			if len(values) == 0 {
				return nil
			}
			bound := make([]any, 0, len(values))
			for _, v := range values {
				if b, ok := s.bind(ctx, t.Name(), col, v); ok {
					bound = append(bound, b)
				}
			}
			if len(bound) == 0 {
				return nil
			}
			stmt = stmt.WhereIn(t.Name()+"."+col, bound)
		}
		if q.AfterKey != "" {
			stmt = stmt.WhereRaw("cast("+db.From(ctx).Dialect().Quote(t.Name())+"."+db.From(ctx).Dialect().Quote(t.Key())+" as text) > ?", q.AfterKey)
		}
		stmt = stmt.OrderBy(t.Name() + "." + t.Key())
		if q.Limit > 0 {
			stmt = stmt.Limit(q.Limit)
		}
		rows, err := query.FetchRows(ctx, stmt)
		out = rows
		return err
	})
	return out, err
}
