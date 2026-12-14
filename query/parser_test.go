package query_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/sopheaksem9999/sp-api-go/query"
)

func parse(t testing.TB, raw string) (*query.Spec, error) {
	t.Helper()
	spec, err := query.ParseRequest(mustValues(t, raw), testSchema(t))
	if err != nil {
		return nil, err
	}
	return spec, nil
}

func TestParseSimpleCondition(t *testing.T) {
	spec, err := parse(t, "status=not.eq.open")
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Filters) != 1 {
		t.Fatalf("filters = %#v", spec.Filters)
	}
	c := spec.Filters[0].(query.Condition)
	if c.Op != "neq" || c.Columns[0] != "status" || c.Value == nil || *c.Value != "open" {
		t.Fatalf("condition = %#v", c)
	}
}

func TestParseGroupStructure(t *testing.T) {
	spec, err := parse(t, "or=(status.eq.void,and(total.gt.1,total.lt.9))")
	if err != nil {
		t.Fatal(err)
	}
	g := spec.Filters[0].(query.Group)
	if g.Logic != "or" || len(g.Children) != 2 {
		t.Fatalf("group = %#v", g)
	}
	inner := g.Children[1].(query.Group)
	if inner.Logic != "and" || len(inner.Children) != 2 {
		t.Fatalf("inner = %#v", inner)
	}
}

func TestParseNullValueIsNil(t *testing.T) {
	spec, _ := parse(t, "notes=is.null")
	c := spec.Filters[0].(query.Condition)
	if c.Op != "is" || c.Value != nil {
		t.Fatalf("condition = %#v", c)
	}
}

func TestNotOnAnOperatorWithoutANegationIs422(t *testing.T) {
	// PHP throws for these and the API answers 422.
	for _, raw := range []string{"notes=not.not_ilike.x", "notes=not.not_like.x", "notes=not.not_regex.x"} {
		_, err := parse(t, raw)
		assertInvalid(t, asEnvelope(t, err))
	}
	// These have a negated form.
	for _, raw := range []string{"notes=not.starts_with.a", "notes=not.date_lte.2026-01-01", "notes=not.fts.x"} {
		if _, err := parse(t, raw); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
}

// PHP (QueryBuilderFiltersUtils) builds its allow-list from the non-hidden
// columns, so a hidden column in a filter, sort, select or group_by is simply
// not recognised: it is dropped, never a 422.
func TestHiddenColumnsAreIgnoredLikePHP(t *testing.T) {
	for name, raw := range map[string]string{
		"filter":              "password_hash=eq.h",
		"filter in a list":    "password_hash,nope=eq.h",
		"filter in a group":   "or=(password_hash.eq.h,nope.eq.x)",
		"relation column":     "customer.secret=eq.s1",
		"relation in a group": "and=(customer.secret.eq.s1)",
		"sort":                "sortby=password_hash",
		"sort qualified":      "sortby=invoices.password_hash",
		"select":              "select=password_hash",
		"select qualified":    "select=invoices.password_hash",
		"group_by":            "aggregate=count&group_by=password_hash",
	} {
		t.Run(name, func(t *testing.T) {
			spec, err := query.ParseRequest(mustValues(t, raw), testSchema(t))
			if err != nil {
				t.Fatalf("a hidden column must be ignored, got %v", err)
			}
			if len(spec.Filters) != 0 || spec.Select != nil || len(spec.GroupBy) != 0 {
				t.Fatalf("hidden column leaked into the spec: %#v", spec)
			}
			if spec.SortColumn != "created_at" {
				t.Fatalf("sort = %s, want the created_at fallback", spec.SortColumn)
			}
		})
	}
	// A mixed select keeps the visible columns only.
	spec, err := parse(t, "select=id,password_hash,number")
	if err != nil || strings.Join(spec.Select, ",") != "id,number" {
		t.Fatalf("select = %v, %v", spec, err)
	}
}

// An aggregate on a hidden column is PHP's "Unknown column" InvalidArgument,
// answered 422 like any unknown column; the hidden name is not confirmed.
func TestHiddenAggregateColumnIsUnknown(t *testing.T) {
	for _, raw := range []string{"aggregate=sum:password_hash", "aggregate=max(password_hash)"} {
		_, err := query.ParseRequest(mustValues(t, raw), testSchema(t))
		assertInvalid(t, err)
		if !strings.Contains(err.Message, "Unknown column 'password_hash' in aggregate") {
			t.Fatalf("%s: message = %q", raw, err.Message)
		}
	}
}

// cursor_column is not part of PHP's allow-list (it reaches ORDER BY
// unchecked, and a hidden one would leak its value in meta.cursor), so Go keeps
// refusing it.
func TestHiddenCursorColumnIsRejected(t *testing.T) {
	raw := "cursor_column=password_hash"
	spec, err := query.ParseRequest(mustValues(t, raw), testSchema(t))
	if err != nil {
		t.Fatal(err)
	}
	_, err = query.ParseCursor(mustValues(t, raw), testSchema(t), spec, query.DefaultOptions())
	assertInvalid(t, err)
}

func TestHiddenColumnNeverReachesTheSQL(t *testing.T) {
	// Even a Spec that was parsed leaves no trace of the hidden column.
	spec, err := parse(t, "status=eq.open&select=id,number")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range spec.Select {
		if c == "password_hash" {
			t.Fatal("hidden column in select")
		}
	}
}

func TestBracketStyleFiltersAre422(t *testing.T) {
	_, err := parse(t, url.Values{"filter[created_at][gte]": {"2026-01-01"}}.Encode())
	assertInvalid(t, asEnvelope(t, err))
	if !strings.Contains(err.Error(), "bracket-style") {
		t.Fatalf("message = %q", err.Error())
	}
}

func TestSortResolution(t *testing.T) {
	for _, tc := range []struct {
		raw, column, order string
	}{
		{"", "created_at", "desc"},
		{"sortby=total", "total", "desc"},
		{"sortby=total&order=ASC", "total", "asc"},
		{"sortby=total&order=sideways", "total", "desc"},
		{"sortby=invoices.total&order=asc", "total", "asc"},
		{"sortby=nope", "created_at", "desc"},
	} {
		spec, err := parse(t, tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		if spec.SortColumn != tc.column || spec.Order != tc.order {
			t.Errorf("%q: sort = %s %s, want %s %s", tc.raw, spec.SortColumn, spec.Order, tc.column, tc.order)
		}
	}
}

func TestSelectParsing(t *testing.T) {
	spec, _ := parse(t, "select=id,number,customer(id,name),lines:invoice_lines(sku),nope")
	if strings.Join(spec.Select, ",") != "id,number" {
		t.Fatalf("select = %v", spec.Select)
	}
	spec, _ = parse(t, "select=*")
	if spec.Select != nil {
		t.Fatalf("select=* should mean every column, got %v", spec.Select)
	}
}

func TestAggregateParsing(t *testing.T) {
	spec, err := parse(t, "aggregate=count,sum:total,avg.total,max(total)&group_by=status")
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Aggregates) != 4 || spec.Aggregates[1].Alias != "sum_total" || spec.Aggregates[3].Column != "total" {
		t.Fatalf("aggregates = %#v", spec.Aggregates)
	}
	if strings.Join(spec.GroupBy, ",") != "status" {
		t.Fatalf("group by = %v", spec.GroupBy)
	}
	for _, raw := range []string{"aggregate=median:total", "aggregate=sum", "aggregate=sum:nope"} {
		_, err := parse(t, raw)
		assertInvalid(t, asEnvelope(t, err))
	}
}

func TestSplitList(t *testing.T) {
	for in, want := range map[string]string{
		`a,b, c`:         "a|b|c",
		`"Acme, Inc.",B`: "Acme, Inc.|B",
		`"a\"b",c`:       `a"b|c`,
		`"(draft)"`:      "(draft)",
		``:               "",
		`x,"y"  `:        "x|y",
	} {
		if got := strings.Join(query.SplitList(in), "|"); got != want {
			t.Errorf("SplitList(%q) = %q, want %q", in, got, want)
		}
	}
}
