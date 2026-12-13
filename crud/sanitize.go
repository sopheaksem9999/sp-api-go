package crud

import (
	"encoding/json"
	"strings"

	"github.com/sopheak/sp-api-go/schema"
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

// Present shapes a stored row for the wire: JSON columns come back as JSON
// values (the drivers hand them over as text), then the row is sanitized.
func Present(table *schema.TableSchema, row map[string]any) map[string]any {
	if row == nil {
		return nil
	}
	for _, col := range table.Columns() {
		if col.Type != schema.TypeJSON {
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
