package crud

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

type action int

const (
	actCreate action = iota
	actUpdate
	actUpsert
)

var (
	timestampColumns = []string{"created_at", "updated_at", "deleted_at"}
	userstampColumns = []string{"created_by", "updated_by", "deleted_by"}
	// versionControlKeys are claims about the record, never columns.
	versionControlKeys = []string{"expected_version", "_version"}
	uuidPattern        = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// prepared is a write payload after validation: bound column values, plus the
// relation keys that go to the nested-write step.
type prepared struct {
	values map[string]any
	nested map[string]any
}

func bad(status int, message string) *envelope.Error {
	return envelope.NewError(status, envelope.InvalidRequest, message)
}

// unknownField is PHP's validatePayloadFields error.
func unknownField(t *schema.TableSchema, field string) *envelope.Error {
	var columns, relations []string
	for _, c := range t.Columns() {
		columns = append(columns, c.Name)
	}
	for _, rel := range t.Relations() {
		relations = append(relations, rel.Name)
	}
	sort.Strings(columns)
	sort.Strings(relations)
	list := func(items []string) string {
		if len(items) == 0 {
			return "none"
		}
		return strings.Join(items, ", ")
	}
	return bad(http.StatusUnprocessableEntity, fmt.Sprintf(
		"Unknown field '%s' in payload for table '%s'. Valid columns: %s. Valid relationships: %s.",
		field, t.Name(), list(columns), list(relations)))
}

// prepare validates payload against the table and returns the values to write.
// Protected stamps, the primary key (on update), the version column and the
// tenant column are never taken from the client. Timestamps, userstamps and the
// tenant are added by the caller through stamp.
func prepare(t *schema.TableSchema, payload map[string]any, act action, tenant tenantScope) (*prepared, *envelope.Error) {
	out := &prepared{values: map[string]any{}, nested: map[string]any{}}
	fieldErrors := map[string][]string{}

	keys := make([]string, 0, len(payload))
	for key := range payload {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		value := payload[key]
		if t.Version() != "" && slices.Contains(versionControlKeys, key) {
			continue
		}
		if !t.HasColumn(key) {
			if _, isRelation := t.RelationDef(key); isRelation {
				out.nested[key] = value
				continue
			}
			return nil, unknownField(t, key)
		}
		switch {
		case t.IsReadOnly(key):
			continue
		case key == t.Key() && act == actUpdate:
			continue
		case key == t.Version():
			continue
		case !t.AllowsOverrideTimestamps() && (slices.Contains(timestampColumns, key) || slices.Contains(userstampColumns, key)):
			continue
		case tenant.applies && key == tenant.column:
			continue
		}
		col, _ := t.ColumnDef(key)
		bound, problem := bindValue(col, value)
		if problem != "" {
			fieldErrors[key] = append(fieldErrors[key], problem)
			continue
		}
		if value == nil && t.IsRequired(key) {
			fieldErrors[key] = append(fieldErrors[key], fmt.Sprintf("The %s field is required.", key))
			continue
		}
		out.values[key] = bound
	}
	if len(fieldErrors) > 0 {
		return nil, envelope.ValidationError("Validation failed", fieldErrors)
	}
	return out, nil
}

// requireOnCreate reports required columns that are still missing once the
// server's own values (tenant, stamps) are in.
func requireOnCreate(t *schema.TableSchema, values map[string]any) *envelope.Error {
	missing := map[string][]string{}
	for _, name := range t.RequiredColumns() {
		if v, ok := values[name]; !ok || v == nil {
			missing[name] = []string{fmt.Sprintf("The %s field is required.", name)}
		}
	}
	if len(missing) > 0 {
		return envelope.ValidationError("Validation failed", missing)
	}
	return nil
}

// bindValue checks a JSON value against the column's family and returns what
// to bind. A problem is the Laravel-style message for the field.
func bindValue(col schema.Column, v any) (any, string) {
	if v == nil {
		return nil, ""
	}
	name := col.Name
	switch col.Type {
	case schema.TypeText:
		if s, ok := v.(string); ok {
			return s, ""
		}
		return nil, fmt.Sprintf("The %s field must be a string.", name)
	case schema.TypeNumber:
		if n, ok := number(v); ok {
			return n, ""
		}
		return nil, fmt.Sprintf("The %s field must be a number.", name)
	case schema.TypeBoolean:
		if b, ok := boolean(v); ok {
			return b, ""
		}
		return nil, fmt.Sprintf("The %s field must be true or false.", name)
	case schema.TypeTemporal:
		if s, ok := v.(string); ok {
			if ts, ok := parseTime(s); ok {
				return ts, ""
			}
		}
		return nil, fmt.Sprintf("The %s field must be a valid date.", name)
	case schema.TypeUUID:
		if s, ok := v.(string); ok && uuidPattern.MatchString(s) {
			return strings.ToLower(s), ""
		}
		return nil, fmt.Sprintf("The %s field must be a valid UUID.", name)
	case schema.TypeJSON:
		if s, ok := v.(string); ok {
			return s, ""
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Sprintf("The %s field must be valid JSON.", name)
		}
		return string(raw), ""
	}
	return v, ""
}

// number reads a JSON number or numeric string: integers bind as int64, other
// values keep their decimal text so no precision is lost on numeric columns.
func number(v any) (any, bool) {
	var text string
	switch n := v.(type) {
	case json.Number:
		text = n.String()
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, false
		}
		text = strconv.FormatFloat(n, 'f', -1, 64)
	case int:
		return int64(n), true
	case int64:
		return n, true
	case string:
		text = strings.TrimSpace(n)
	default:
		return nil, false
	}
	if i, err := strconv.ParseInt(text, 10, 64); err == nil {
		return i, true
	}
	if f, err := strconv.ParseFloat(text, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return text, true
	}
	return nil, false
}

func boolean(v any) (bool, bool) {
	switch b := v.(type) {
	case bool:
		return b, true
	case json.Number:
		switch b.String() {
		case "1":
			return true, true
		case "0":
			return false, true
		}
	case string:
		switch strings.ToLower(b) {
		case "1", "true":
			return true, true
		case "0", "false":
			return false, true
		}
	}
	return false, false
}

var timeLayouts = []string{
	time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05", "2006-01-02",
}

func parseTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range timeLayouts {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts.UTC(), true
		}
	}
	return time.Time{}, false
}
