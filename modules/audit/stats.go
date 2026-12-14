package audit

import (
	"context"
	"fmt"
	"strconv"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/modules/rpc"
	"github.com/sopheaksem9999/sp-api-go/query"
)

// StatsHandler is `GET /sp_audit_logs/{rpc}/stats` (PHP AuditController::stats):
// {total, by_event, by_user, by_entity}, optionally narrowed by start_date,
// end_date, user_id, entity_type and event. The tenant always comes from the
// request's tenant header, never from a query parameter.
func StatsHandler(tenantColumn string) rpc.Handler {
	return func(c *rpc.Context) (any, error) {
		ctx := c.Context()
		types, err := crud.ReadColumnTypes(ctx, Table)
		if err != nil {
			return nil, err
		}
		scoped := func() *db.Query {
			q := db.Table(Table)
			if tenantColumn != "" {
				if c.TenantID() == "" {
					q = q.WhereNull(tenantColumn)
				} else {
					q = q.Where(tenantColumn, "=", query.Typed(types[tenantColumn], c.TenantID()))
				}
			}
			for param, filter := range map[string][2]string{
				"start_date": {"created_at", ">="}, "end_date": {"created_at", "<="},
				"user_id": {"user_id", "="}, "entity_type": {"entity_type", "="}, "event": {"event", "="},
			} {
				if v := c.Query.Get(param); v != "" {
					q = q.Where(filter[0], filter[1], query.Typed(types[filter[0]], v))
				}
			}
			return q
		}
		out := map[string]any{}
		total, err := scoped().Count(ctx)
		if err != nil {
			return nil, err
		}
		out["total"] = total
		for key, column := range map[string]string{"by_event": "event", "by_user": "user_id", "by_entity": "entity_type"} {
			counts, err := countBy(ctx, scoped(), column)
			if err != nil {
				return nil, err
			}
			out[key] = counts
		}
		return out, nil
	}
}

func countBy(ctx context.Context, q *db.Query, column string) (map[string]any, error) {
	rows, err := query.FetchRows(ctx, q.Select(column).SelectRaw("count(*) as aggregate").GroupBy(column))
	if err != nil {
		return nil, err
	}
	counts := map[string]any{}
	for _, row := range rows {
		key := "null"
		if v := row[column]; v != nil {
			key = fmt.Sprint(v)
		}
		counts[key] = toInt(row["aggregate"])
	}
	return counts, nil
}

func toInt(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}
