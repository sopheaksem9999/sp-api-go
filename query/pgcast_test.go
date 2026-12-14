package query_test

import (
	"testing"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/query"
)

func TestTypedWrapsOnlyTheSevenCastTypes(t *testing.T) {
	for _, pg := range []string{"uuid", "jsonb", "json", "timestamptz", "date", "numeric", "bigint"} {
		got := query.Typed(pg, "x")
		expr, ok := got.(db.Expr)
		if !ok {
			t.Fatalf("Typed(%q) = %T, want a raw expression", pg, got)
		}
		if want := "CAST(? AS " + pg + ")"; expr.SQL != want {
			t.Fatalf("Typed(%q).SQL = %q, want %q", pg, expr.SQL, want)
		}
		if len(expr.Args) != 1 || expr.Args[0] != "x" {
			t.Fatalf("Typed(%q).Args = %v", pg, expr.Args)
		}
	}
	for _, pg := range []string{"", "text", "varchar", "integer", "boolean", "timestamp", "double precision"} {
		if got := query.Typed(pg, "x"); got != "x" {
			t.Fatalf("Typed(%q) = %v, want the value untouched", pg, got)
		}
	}
	if got := query.Typed("uuid", nil); got != nil {
		t.Fatalf("a NULL is never cast, got %v", got)
	}
	raw := db.Raw("now()")
	if got := query.Typed("timestamptz", raw); got.(db.Expr).SQL != "now()" {
		t.Fatalf("an expression must not be wrapped, got %v", got)
	}
}

func TestCastableRejectsValuesThePostgresCastWouldRaiseOn(t *testing.T) {
	yes := map[string][]any{
		"uuid":        {"11111111-1111-4111-8111-111111111111"},
		"bigint":      {int64(5), "5", "-7", 3},
		"numeric":     {"1.50", 1.5, int64(2), "-3", ".5"},
		"date":        {"2026-12-03", "2026-12-03T10:00:00Z"},
		"timestamptz": {"2026-12-03T10:00:00Z", "2026-12-03 10:00:00+00", "2026-12-03 10:00:00"},
		"jsonb":       {`{"a":1}`, `[1]`, `"x"`},
	}
	no := map[string][]any{
		"uuid":        {"nope", "1111"},
		"bigint":      {"abc", "1.5", "9223372036854775808", ""},
		"numeric":     {"abc", "NaN", ""},
		"date":        {"not a date", "2026-13-45"},
		"timestamptz": {"tomorrow", ""},
		"jsonb":       {`{bad`},
	}
	for pg, vs := range yes {
		for _, v := range vs {
			if !query.Castable(pg, v) {
				t.Errorf("Castable(%s, %v) = false", pg, v)
			}
		}
	}
	for pg, vs := range no {
		for _, v := range vs {
			if query.Castable(pg, v) {
				t.Errorf("Castable(%s, %v) = true", pg, v)
			}
		}
	}
	if !query.Castable("text", "anything") || !query.Castable("", "anything") {
		t.Error("types without a cast accept everything")
	}
}
