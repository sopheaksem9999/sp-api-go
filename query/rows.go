package query

import (
	"context"
	"fmt"
	"time"

	"go.laravel.com/db"
)

type rowTypesKey struct{}

// WithRowTypes tells FetchRows the PostgreSQL type of the columns it reads
// (column name to type). The driver's own type names are not exposed through
// the framework, and a date and a timestamp both arrive as a time.Time; the
// declared types decide how each is rendered: a date as `Y-m-d` and a
// timestamptz with its `+00` offset, as PHP's PDO prints them.
func WithRowTypes(ctx context.Context, types map[string]string) context.Context {
	if len(types) == 0 {
		return ctx
	}
	return context.WithValue(ctx, rowTypesKey{}, types)
}

// FetchRows runs q and returns each row as a map keyed by column name. Values
// are normalised to what PHP's database layer hands back: text for []byte,
// "Y-m-d H:i:s[.u]" for timestamps and canonical text for binary UUIDs, with
// numbers and booleans as the driver typed them.
func FetchRows(ctx context.Context, q *db.Query) ([]map[string]any, error) {
	sqlText, args, err := q.ToSQL(ctx)
	if err != nil {
		return nil, err
	}
	rs, err := db.From(ctx).QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	types, err := rs.ColumnTypes()
	if err != nil {
		return nil, err
	}
	pgTypes, _ := ctx.Value(rowTypesKey{}).(map[string]string)
	rows := []map[string]any{}
	for rs.Next() {
		vals := make([]any, len(types))
		ptrs := make([]any, len(types))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rs.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(types))
		for i, t := range types {
			row[t.Name()] = normalise(vals[i], t.DatabaseTypeName(), pgTypes[t.Name()])
		}
		rows = append(rows, row)
	}
	return rows, rs.Err()
}

func normalise(v any, dbType, pgType string) any {
	switch x := v.(type) {
	case []byte:
		if dbType == "BYTEA" || dbType == "BLOB" {
			return x
		}
		return string(x)
	case time.Time:
		switch pgType {
		case "timestamptz":
			// PHP's PDO prints a timestamptz as PostgreSQL does, offset
			// included; the session is UTC, so the offset is `+00`.
			return x.UTC().Format("2006-01-02 15:04:05.999999") + "+00"
		case "date":
			return x.Format("2006-01-02")
		}
		return x.Format("2006-01-02 15:04:05.999999")
	case [16]byte:
		return fmt.Sprintf("%x-%x-%x-%x-%x", x[0:4], x[4:6], x[6:8], x[8:10], x[10:16])
	}
	return v
}
