package crud

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/sopheaksem9999/sp-api-go/schema"
)

// SanitizeRecord removes what must never leave the API from a row: the table's
// hidden columns and `deleted_at`. It recurses into relation values (maps and
// lists), sanitizing each with the schema of the table the relation points at;
// `deleted_at` is removed at every depth, as PHP's removeDeletedAtFields does.
func SanitizeRecord(table *schema.TableSchema, row map[string]any) map[string]any {
	if row == nil {
		return nil
	}
	out := make(map[string]any, len(row))
	for key, value := range row {
		if key == "deleted_at" || (table != nil && table.IsHidden(key)) {
			continue
		}
		var child *schema.TableSchema
		if table != nil {
			child, _, _ = table.Related(key)
		}
		out[key] = sanitizeValue(child, value)
	}
	return out
}

func sanitizeValue(table *schema.TableSchema, value any) any {
	switch v := value.(type) {
	case map[string]any:
		return SanitizeRecord(table, v)
	case []map[string]any:
		out := make([]map[string]any, len(v))
		for i, item := range v {
			out[i] = SanitizeRecord(table, item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = sanitizeValue(table, item)
		}
		return out
	}
	return value
}

// castTemporal is PHP's response cast (RecordApiResponseService::applyCasts):
// a `date` column reads `Y-m-d`; a datetime, timestamp or timestamptz column
// reads `Carbon::parse($v)->toISOString()`, i.e. `Y-m-d\TH:i:s.u\Z` in UTC. Any
// other temporal type (time, interval) has no cast and stays as stored.
// Anything that does not parse is left alone.
func castTemporal(dbType string, v any) any {
	kind := strings.ToLower(dbType)
	date := kind == "date"
	if !date && !strings.Contains(kind, "timestamp") && !strings.Contains(kind, "datetime") {
		return v
	}
	var t time.Time
	switch x := v.(type) {
	case time.Time:
		t = x
	case string:
		if len(x) == 10 && !date {
			// a bare Y-m-d is what a PostgreSQL `date` column reads as: the live
			// column type says date even when the declaration says datetime.
			if _, ok := parseStoredTime(x); ok {
				return x
			}
		}
		parsed, ok := parseStoredTime(x)
		if !ok {
			return v
		}
		t = parsed
	default:
		return v
	}
	if date {
		return t.Format("2006-01-02")
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000Z")
}

// castColumn is PHP's inferBuiltinCastFromColumnMeta + applyCasts for one value
// of the main record, chosen by the declared database type in PHP's order:
// bool / tinyint(1) -> boolean; timestamp, datetime, date -> castTemporal; int
// types -> integer; float, double, real -> float; decimal, numeric -> float. NULL
// is never cast (the caller skips it). `interval` and `point` also contain
// "int" for PHP, which would cast them to 0 / 1; they are left as stored here.
// A value that is not a number is left alone rather than turned into 0, so a
// column declared by family only (a userstamp that holds a UUID, say) is safe.
func castColumn(dbType string, v any) any {
	kind := strings.ToLower(dbType)
	switch {
	case strings.Contains(kind, "bool"), strings.Contains(kind, "tinyint(1)"):
		return castBool(v)
	case strings.Contains(kind, "timestamp"), strings.Contains(kind, "datetime"), kind == "date":
		return castTemporal(dbType, v)
	case strings.Contains(kind, "int") && !strings.Contains(kind, "interval") && !strings.Contains(kind, "point"):
		return castInt(v)
	case strings.Contains(kind, "double"), strings.Contains(kind, "float"), strings.Contains(kind, "real"),
		strings.Contains(kind, "decimal"), strings.Contains(kind, "numeric"):
		return castFloat(v)
	}
	return v
}

// castBool is RecordApiResponseService::castToBoolean.
func castBool(v any) any {
	switch x := v.(type) {
	case bool:
		return x
	case int:
		return x != 0
	case int64:
		return x != 0
	case float64:
		return x != 0
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "true", "t", "yes", "y", "on", "1":
			return true
		case "false", "f", "no", "n", "off", "0", "":
			return false
		}
		return true
	}
	return v
}

func castInt(v any) any {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		s := strings.TrimSpace(x)
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f)
		}
	case bool:
		if x {
			return int64(1)
		}
		return int64(0)
	}
	return v
}

func castFloat(v any) any {
	if x, ok := v.(string); ok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			return f
		}
	}
	return v
}

var storedLayouts = []string{
	"2006-01-02 15:04:05.999999999-07", "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02T15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999", "2006-01-02T15:04:05.999999999", "2006-01-02",
}

// parseStoredTime reads the text forms the drivers return; a value with no
// offset is UTC (Laravel's default app timezone).
func parseStoredTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range storedLayouts {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// Present shapes a stored row for the wire: JSON columns come back as JSON
// values (the drivers hand them over as text), date and time columns get PHP's
// response cast, then the row is sanitized.
func Present(table *schema.TableSchema, row map[string]any) map[string]any {
	return present(table, row, true)
}

// PresentNested is Present for the row of an include: PHP casts only the main
// record, so a related row keeps its dates and timestamps as stored.
func PresentNested(table *schema.TableSchema, row map[string]any) map[string]any {
	return present(table, row, false)
}

func present(table *schema.TableSchema, row map[string]any, castTimes bool) map[string]any {
	if row == nil {
		return nil
	}
	for _, col := range table.Columns() {
		if col.Type != schema.TypeJSON {
			if v, ok := row[col.Name]; ok && v != nil && castTimes {
				row[col.Name] = castColumn(table.ColumnInfoOf(col.Name).DBType, v)
			}
			continue
		}
		text, ok := row[col.Name].(string)
		if !ok {
			continue
		}
		var decoded any
		if err := json.Unmarshal([]byte(text), &decoded); err == nil {
			row[col.Name] = decoded
		}
	}
	return SanitizeRecord(table, row)
}

// PresentAll is Present for each row of a list.
func PresentAll(table *schema.TableSchema, rows []map[string]any) []map[string]any {
	out := make([]map[string]any, len(rows))
	for i, row := range rows {
		out[i] = Present(table, row)
	}
	return out
}

// NormalizeInput applies what Laravel's TrimStrings and ConvertEmptyStrings
// middleware do to a request body: strings are trimmed and an empty string
// becomes null, at every depth.
func NormalizeInput(value any) any {
	switch v := value.(type) {
	case string:
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
		return nil
	case map[string]any:
		for key, item := range v {
			v[key] = NormalizeInput(item)
		}
		return v
	case []any:
		for i, item := range v {
			v[i] = NormalizeInput(item)
		}
		return v
	}
	return value
}
