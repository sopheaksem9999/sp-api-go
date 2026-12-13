package query

import (
	"context"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/db"
)

// PostgreSQL types a bound value is cast to: a text (or Go) value compared with
// or written to such a column carries an explicit CAST on the placeholder, so
// the statement never depends on how a driver or a planner guesses the
// parameter type (and `uuid = text`, `timestamptz = text` style mismatches
// cannot happen). Other dialects are never touched.
var castTypes = map[string]bool{
	"uuid": true, "jsonb": true, "json": true, "timestamptz": true, "date": true, "numeric": true, "bigint": true,
}

// IsCastType reports whether pgType is one of the types binds are cast to.
func IsCastType(pgType string) bool { return castTypes[pgType] }

// TypeLookup returns a table's PostgreSQL column types (column to type name:
// uuid, jsonb, json, timestamptz, timestamp, date, numeric, bigint, ...). A
// table the lookup cannot describe yields nil and its binds stay uncast.
type TypeLookup func(ctx context.Context, table string) map[string]string

// Typed wraps v in `CAST(? AS pgType)` when pgType is a cast type. NULLs, raw
// expressions and every other type pass through untouched.
func Typed(pgType string, v any) any {
	if !castTypes[pgType] || v == nil {
		return v
	}
	if _, isExpr := v.(db.Expr); isExpr {
		return v
	}
	return db.Raw("CAST(? AS "+pgType+")", v)
}

var (
	intRe = regexp.MustCompile(`^[+-]?\d+$`)

	hugeDecimalRe = regexp.MustCompile(`^[+-]?\d+(\.\d+)?$`)
)

var temporalLayouts = []string{
	"2006-01-02", time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999Z07", "2006-01-02T15:04:05.999999999Z07",
}

func parsesAsTime(s string) bool {
	s = strings.TrimSpace(s)
	for _, layout := range temporalLayouts {
		if _, err := time.Parse(layout, s); err == nil {
			return true
		}
	}
	return false
}

// Castable reports whether v can be cast to pgType without PostgreSQL raising a
// data exception (22P02, 22007, ...). A value that cannot match no row, so the
// caller answers "nothing matches" instead of a server error. Types without a
// cast accept everything.
func Castable(pgType string, v any) bool {
	if !castTypes[pgType] {
		return true
	}
	switch pgType {
	case "uuid":
		s, ok := v.(string)
		return ok && uuidRe.MatchString(s)
	case "bigint":
		switch n := v.(type) {
		case string:
			if !intRe.MatchString(n) {
				return false
			}
			_, err := strconv.ParseInt(n, 10, 64)
			return err == nil
		case float64:
			return n == math.Trunc(n) && math.Abs(n) < 1<<63
		case float32:
			return n == float32(math.Trunc(float64(n)))
		}
		return true
	case "numeric":
		switch n := v.(type) {
		case string:
			f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
			return (err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)) || isHugeDecimal(n)
		case float64:
			return !math.IsNaN(n) && !math.IsInf(n, 0)
		}
		return true
	case "date", "timestamptz":
		if s, ok := v.(string); ok {
			return parsesAsTime(s)
		}
		return true
	case "json", "jsonb":
		if s, ok := v.(string); ok {
			return json.Valid([]byte(s))
		}
		return true
	}
	return true
}

// isHugeDecimal accepts a plain decimal numeral whose magnitude overflows a
// float64: numeric holds it exactly.
func isHugeDecimal(s string) bool {
	return hugeDecimalRe.MatchString(strings.TrimSpace(s))
}
