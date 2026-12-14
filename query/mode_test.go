package query_test

import (
	"testing"

	"github.com/sopheaksem9999/sp-api-go/query"
)

func TestSelectMode(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want query.Mode
	}{
		{"", query.ModeCursor},
		{"per_page=10", query.ModeCursor},
		{"cursor=5", query.ModeCursor},
		{"cursor=", query.ModeCursor},
		{"limit=50", query.ModeLimit},
		{"limit=50&per_page=10", query.ModeCursor},
		{"aggregate=count", query.ModeAggregate},
		{"aggregate=count&group_by=status", query.ModeAggregate},
		{"aggregate=count&limit=5", query.ModeAggregate},
		{"group_by=status", query.ModeCursor}, // PHP ignores group_by without aggregate
		{"aggregate=", query.ModeCursor},
	} {
		got, err := query.SelectMode(mustValues(t, tc.raw))
		if err != nil || got != tc.want {
			t.Errorf("%q: mode = %v, err = %v, want %v", tc.raw, got, err, tc.want)
		}
	}
}

func TestPageParameterIs422(t *testing.T) {
	for _, raw := range []string{"page=2", "page=1", "page=", "page=2&per_page=10", "page=2&limit=3", "page=2&aggregate=count"} {
		_, err := query.SelectMode(mustValues(t, raw))
		assertInvalid(t, err)
		if err.Message != `"page" is not supported: use cursor` {
			t.Fatalf("message = %q", err.Message)
		}
	}
}

func TestPerPageIsClampedAndDefaulted(t *testing.T) {
	opts := query.Options{DefaultPerPage: 25, PerPageMax: 100, LimitMax: 50}
	for raw, want := range map[string]int{
		"":                25,
		"per_page=10":     10,
		"per_page=0":      1,
		"per_page=-5":     1,
		"per_page=abc":    1,
		"per_page=100000": 100,
		"per_page=7.9":    7,
		"per_page=12abc":  12,
		"per_page=":       1,
		"per_page=1e1":    10,
	} {
		if got := query.PerPage(mustValues(t, raw), opts); got != want {
			t.Errorf("%q: per_page = %d, want %d", raw, got, want)
		}
	}
	for raw, want := range map[string]int{"limit=10": 10, "limit=0": 1, "limit=9999": 50} {
		if got := query.Limit(mustValues(t, raw), opts); got != want {
			t.Errorf("%q: limit = %d, want %d", raw, got, want)
		}
	}
}

func TestSkipTotalParsing(t *testing.T) {
	opts := query.DefaultOptions()
	for raw, want := range map[string]bool{
		"":                        false,
		"total=false":             true,
		"total=0":                 true,
		"total=no":                true,
		"total=off":               true,
		"total=true":              false,
		"total=1":                 false,
		"total=yes":               false,
		"total=on":                false,
		"skip_total=true":         true,
		"skip_total=1":            true,
		"skip_total=false":        false,
		"total=true&skip_total=1": false,
		"total=junk&skip_total=1": true, // not boolean-like: total is ignored, as in PHP
	} {
		if got := query.SkipTotal(mustValues(t, raw), opts); got != want {
			t.Errorf("%q: skip = %v, want %v", raw, got, want)
		}
	}
	opts.SkipTotalDefault = true
	if !query.SkipTotal(mustValues(t, ""), opts) || query.SkipTotal(mustValues(t, "total=true"), opts) {
		t.Fatal("SP_PAGINATION_SKIP_TOTAL must default to skipping, and total=true must override it")
	}
}
