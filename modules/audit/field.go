package audit

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/str"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/modules/rpc"
	"github.com/sopheaksem9999/sp-api-go/query"
)

// FieldOptions configure the field history functions.
type FieldOptions struct {
	// TenantColumn is the audit table's tenant column, "" when tenancy is off.
	TenantColumn string
	// Excluded are audit.excluded_attributes: they have no history.
	Excluded []string
}

// Segments are the path parameters of both field functions:
// `field-timeline/{entityType}/{entityId}/{field}`.
var Segments = []string{"entityType", "entityId", "field"}

// tableName is PHP getTableNameFromEntityType: a class name becomes the snake,
// plural of its basename; anything else is already a table name.
func tableName(entityType string) string {
	if !strings.Contains(entityType, `\`) {
		return entityType
	}
	base := entityType[strings.LastIndex(entityType, `\`)+1:]
	return str.Plural(str.Snake(base))
}

// hidden is PHP getHiddenColumnsForEntity plus the excluded attributes: a field
// in either has no history, so a hidden column is never reachable through here.
func (o FieldOptions) hidden(c *rpc.Context, table, field string) bool {
	if slices.Contains(o.Excluded, field) {
		return true
	}
	if t, ok := c.Records().Tables().Get(table); ok && t.IsHidden(field) {
		return true
	}
	return false
}

// TimelineHandler is `GET /sp_audit_logs/rpc/field-timeline/{type}/{id}/{field}`
// (PHP AuditLogService::getFieldTimeline), newest change first.
func TimelineHandler(o FieldOptions) rpc.Handler {
	return func(c *rpc.Context) (any, error) {
		limit := 50
		if v := c.Query.Get("limit"); v != "" {
			limit = phpInt(v)
		}
		return o.timeline(c, c.Params()["entityType"], c.Params()["entityId"], c.Params()["field"], limit)
	}
}

func (o FieldOptions) timeline(c *rpc.Context, entityType, entityID, field string, limit int) ([]map[string]any, error) {
	table := tableName(entityType)
	timeline := []map[string]any{}
	if o.hidden(c, table, field) {
		return timeline, nil
	}
	ctx := c.Context()
	types, err := crud.ReadColumnTypes(ctx, Table)
	if err != nil {
		return nil, err
	}
	q := db.Table(Table).Where("entity_type", "=", query.Typed(types["entity_type"], table)).
		Where("entity_id", "=", query.Typed(types["entity_id"], entityID))
	if o.TenantColumn != "" {
		if c.TenantID() == "" {
			q = q.WhereNull(o.TenantColumn)
		} else {
			q = q.Where(o.TenantColumn, "=", query.Typed(types[o.TenantColumn], c.TenantID()))
		}
	}
	rows, err := query.FetchRows(ctx, q.OrderByDirection("created_at", db.Desc).OrderByDirection("id", db.Desc))
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		oldV := decodeJSONObject(row["old_data"])[field]
		newV := decodeJSONObject(row["new_data"])[field]
		if valuesDiffer(oldV, newV) || (row["event"] == "created" && newV != nil) {
			timeline = append(timeline, map[string]any{
				"audit_log_id": row["id"], "event": row["event"], "user_id": row["user_id"],
				"created_at": row["created_at"], "old_value": oldV, "new_value": newV,
			})
			if len(timeline) >= limit {
				break
			}
		}
	}
	return timeline, nil
}

// StatsFieldHandler is `GET /sp_audit_logs/rpc/field-stats/{type}/{id}/{field}`
// (PHP getFieldStats).
func StatsFieldHandler(o FieldOptions) rpc.Handler {
	return func(c *rpc.Context) (any, error) {
		p := c.Params()
		out := map[string]any{
			"total_changes": 0, "changed_by_users": map[string]any{}, "value_frequency": map[string]any{},
			"current_value": nil, "first_changed_at": nil, "last_changed_at": nil,
		}
		if o.hidden(c, tableName(p["entityType"]), p["field"]) {
			return out, nil
		}
		timeline, err := o.timeline(c, p["entityType"], p["entityId"], p["field"], 10000)
		if err != nil {
			return nil, err
		}
		users, values := map[string]any{}, map[string]any{}
		for _, e := range timeline {
			if u := e["user_id"]; u != nil && fmt.Sprint(u) != "" && fmt.Sprint(u) != "0" {
				k := fmt.Sprint(u)
				n, _ := users[k].(int)
				users[k] = n + 1
			}
			if k := frequencyKey(e["new_value"]); k != "" && k != "null" {
				n, _ := values[k].(int)
				values[k] = n + 1
			}
		}
		out["total_changes"], out["changed_by_users"], out["value_frequency"] = len(timeline), users, values
		if len(timeline) > 0 {
			out["current_value"] = timeline[0]["new_value"]
			out["first_changed_at"] = timeline[len(timeline)-1]["created_at"]
			out["last_changed_at"] = timeline[0]["created_at"]
		}
		return out, nil
	}
}

// phpInt is `(int) $string`: the leading integer, 0 when there is none.
func phpInt(s string) int {
	s = strings.TrimSpace(s)
	end := 0
	for end < len(s) && (s[end] >= '0' && s[end] <= '9' || (end == 0 && (s[end] == '-' || s[end] == '+'))) {
		end++
	}
	n, _ := strconv.Atoi(s[:end])
	return n
}

func decodeJSONObject(v any) map[string]any {
	var raw []byte
	switch x := v.(type) {
	case string:
		raw = []byte(x)
	case []byte:
		raw = x
	case map[string]any:
		return x
	default:
		return nil
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// valuesDiffer is PHP valuesAreDifferent.
func valuesDiffer(a, b any) bool { return differs(a, b) }

// frequencyKey is `is_scalar ? (string) : json_encode` of PHP.
func frequencyKey(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case bool:
		if x {
			return "1"
		}
		return ""
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}
