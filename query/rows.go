package query

import (
	"context"
	"fmt"
	"time"

	"go.laravel.com/db"
)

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
			row[t.Name()] = normalise(vals[i], t.DatabaseTypeName())
		}
		rows = append(rows, row)
	}
	return rows, rs.Err()
}

func normalise(v any, dbType string) any {
	switch x := v.(type) {
	case []byte:
		if dbType == "BYTEA" || dbType == "BLOB" {
			return x
		}
		return string(x)
	case time.Time:
		return x.Format("2006-01-02 15:04:05.999999")
	case [16]byte:
		return fmt.Sprintf("%x-%x-%x-%x-%x", x[0:4], x[4:6], x[6:8], x[8:10], x[10:16])
	}
	return v
}
