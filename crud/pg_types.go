package crud

import (
	"context"
	"sync"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/query"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// pgTypeNames maps information_schema udt_name values to the names the casts
// use; any other udt_name (varchar, text, timestamp, uuid, ...) is kept as is.
var pgTypeNames = map[string]string{
	"int8": "bigint", "int4": "integer", "int2": "smallint", "bool": "boolean",
	"float8": "double precision", "float4": "real", "bpchar": "char",
}

// typeCache holds each table's column types, read once.
type typeCache struct {
	mu     sync.Mutex
	tables map[string]map[string]string
}

// ColumnTypes returns the PostgreSQL type of each column of table, read lazily
// from information_schema on the current schema and cached for the life of the
// service (the types of an existing column do not change while the app runs; a
// migration that does needs a restart). A table with no columns, such as one
// that does not exist, answers an empty map and is not cached. On other
// databases the map is empty: nothing there is cast.
func (s *Service) ColumnTypes(ctx context.Context, table string) (map[string]string, error) {
	if db.From(ctx).Dialect() != db.Postgres {
		return map[string]string{}, nil
	}
	s.types.mu.Lock()
	cached, ok := s.types.tables[table]
	s.types.mu.Unlock()
	if ok {
		return cached, nil
	}
	out, err := ReadColumnTypes(ctx, table)
	if err != nil {
		return nil, err
	}
	if len(out) > 0 {
		s.types.mu.Lock()
		if s.types.tables == nil {
			s.types.tables = map[string]map[string]string{}
		}
		s.types.tables[table] = out
		s.types.mu.Unlock()
	}
	return out, nil
}

// ReadColumnTypes reads the PostgreSQL type of each column of table from
// information_schema, uncached (the record service caches it per table; jobs
// that write a built-in table call this directly). Other databases: empty.
func ReadColumnTypes(ctx context.Context, table string) (map[string]string, error) {
	out := map[string]string{}
	if db.From(ctx).Dialect() != db.Postgres {
		return out, nil
	}
	rows, err := db.From(ctx).QueryContext(ctx,
		"select column_name, udt_name from information_schema.columns where table_schema = current_schema() and table_name = $1", table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var column, udt string
		if err := rows.Scan(&column, &udt); err != nil {
			return nil, err
		}
		if name, ok := pgTypeNames[udt]; ok {
			udt = name
		}
		out[column] = udt
	}
	return out, rows.Err()
}

// pgTypes is ColumnTypes as the query engine's lookup: a failed lookup (which
// the statement that follows would hit as well) leaves the binds uncast.
func (s *Service) pgTypes(ctx context.Context, table string) map[string]string {
	types, err := s.ColumnTypes(ctx, table)
	if err != nil || len(types) == 0 {
		return nil
	}
	return types
}

// typeLookup is the lookup handed to query.Apply.
func (s *Service) typeLookup() query.TypeLookup { return s.pgTypes }

// bind prepares v for comparison with table.col: on PostgreSQL a typed column
// gets a CAST, elsewhere v is unchanged. False means v cannot be a value of the
// column (the cast would raise), so the comparison matches nothing.
func (s *Service) bind(ctx context.Context, table, col string, v any) (any, bool) {
	typ := s.pgTypes(ctx, table)[col]
	if typ == "" {
		return v, true
	}
	if !query.Castable(typ, v) {
		return nil, false
	}
	return query.Typed(typ, v), true
}

// eq is q.WhereEq(table.col, v) with the value bound by bind.
func (s *Service) eq(ctx context.Context, q *db.Query, table, col string, v any) *db.Query {
	bound, ok := s.bind(ctx, table, col, v)
	if !ok {
		return q.WhereRaw("1 = 0")
	}
	return q.WhereEq(table+"."+col, bound)
}

// typed is values with each value bound for its column: written, a value of a
// typed PostgreSQL column carries its CAST.
func (s *Service) typed(ctx context.Context, table string, values map[string]any) db.Values {
	types := s.pgTypes(ctx, table)
	out := make(db.Values, len(values))
	for col, v := range values {
		out[col] = query.Typed(types[col], v)
	}
	return out
}

// Transaction runs fn in db.Transaction. On PostgreSQL with tenancy enabled
// its FIRST statement is the tenant statement (set_config('app.tenant_id', ?,
// true)), so every statement of fn, including a read, runs under the caller's
// tenant and the setting ends with the transaction: a pooled connection never
// carries one request's tenant into the next. It nests as a savepoint inside
// a host transaction; the setting then outlives the savepoint, not the outer
// transaction.
func (s *Service) Transaction(ctx context.Context, c Caller, fn func(ctx context.Context) error) error {
	return db.Transaction(ctx, func(ctx context.Context) error {
		if s.tenantEnabled {
			tenant := c.TenantID
			if err := access.ApplyTenant(ctx, &tenant); err != nil {
				return err
			}
		}
		return fn(ctx)
	})
}

// tenantTypeOK reports whether a tenant header value fits the tenant column's
// declared type.
func tenantTypeOK(col schema.Column, id string) bool {
	if col.Type == schema.TypeUUID {
		return uuidPattern.MatchString(id)
	}
	return true
}
