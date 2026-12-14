package query

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/sopheaksem9999/sp-api-go/envelope"
)

// Mode is how a list request is served.
type Mode int

const (
	// ModeCursor is keyset pagination: the first page without a `cursor`.
	ModeCursor Mode = iota
	// ModeLimit is a bounded, unpaginated subset (`limit` without `per_page`).
	ModeLimit
	// ModeAggregate runs `aggregate=` / `group_by=` and takes precedence.
	ModeAggregate
)

// Options are the pagination settings of a list endpoint.
type Options struct {
	DefaultPerPage   int  // SP_API_DEFAULT_PER_PAGE
	PerPageMax       int  // SP_API_PER_PAGE_MAX
	LimitMax         int  // SP_API_LIMIT_MAX
	SkipTotalDefault bool // SP_PAGINATION_SKIP_TOTAL
	Composite        bool // composite (value + key) cursors
	Boundary         bool // compute last_cursor
}

// DefaultOptions are the PHP defaults.
func DefaultOptions() Options {
	return Options{DefaultPerPage: 25, PerPageMax: 10000, LimitMax: 10000, Composite: true, Boundary: true}
}

// SelectMode picks aggregate > limit-only > cursor. There is no offset mode: a
// `page` parameter is rejected with 422 / 10004 rather than silently returning
// the first page.
//
// Aggregate mode is triggered by `aggregate` alone, as in PHP, where `group_by`
// without `aggregate` is ignored.
func SelectMode(values url.Values) (Mode, *envelope.Error) {
	if _, has := values["page"]; has {
		return ModeCursor, invalid(`"page" is not supported: use cursor`, "page", `"page" is not supported: use cursor`)
	}
	if agg := strings.TrimSpace(values.Get("aggregate")); agg != "" && agg != "0" {
		return ModeAggregate, nil
	}
	_, hasLimit := values["limit"]
	_, hasPerPage := values["per_page"]
	if hasLimit && !hasPerPage {
		return ModeLimit, nil
	}
	return ModeCursor, nil
}

var intPrefixRe = regexp.MustCompile(`^\s*[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?`)

// phpInt is PHP's (int) cast of a request string: the numeric prefix, truncated.
func phpInt(s string) int {
	m := intPrefixRe.FindString(s)
	if m == "" {
		return 0
	}
	if i, err := strconv.ParseInt(strings.TrimSpace(m), 10, 64); err == nil {
		return int(i)
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(m), 64)
	if err != nil {
		return 0
	}
	switch {
	case f >= 9.2e18:
		return int(^uint(0) >> 1)
	case f <= -9.2e18:
		return -int(^uint(0)>>1) - 1
	}
	return int(f)
}

func clamp(n, lo, hi int) int { return max(lo, min(n, hi)) }

// PerPage is `per_page`, clamped to [1, PerPageMax]; absent means the default.
func PerPage(values url.Values, opts Options) int {
	if _, has := values["per_page"]; !has {
		return clamp(opts.DefaultPerPage, 1, opts.PerPageMax)
	}
	return clamp(phpInt(values.Get("per_page")), 1, opts.PerPageMax)
}

// Limit is `limit` for limit-only mode, clamped to [1, LimitMax].
func Limit(values url.Values, opts Options) int {
	return clamp(phpInt(values.Get("limit")), 1, opts.LimitMax)
}

// laravelBool is Request::boolean(): "1", "true", "on" and "yes" are true.
func laravelBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// SkipTotal reports whether the COUNT(*) is skipped: `total=false|0|no|off`
// (or any boolean-like `total`) decides; otherwise the legacy `skip_total`,
// then the configured default.
func SkipTotal(values url.Values, opts Options) bool {
	if raw, has := values["total"]; has && len(raw) > 0 && isBooleanLike(raw[0]) {
		return !laravelBool(raw[0])
	}
	if _, has := values["skip_total"]; has {
		return laravelBool(values.Get("skip_total"))
	}
	return opts.SkipTotalDefault
}

// IncludeLimitedTotal reports whether limit-only mode reports a total:
// `total=true` (or any boolean-like `total`), else the legacy `add_total`.
func IncludeLimitedTotal(values url.Values) bool {
	if raw, has := values["total"]; has && len(raw) > 0 && isBooleanLike(raw[0]) {
		return laravelBool(raw[0])
	}
	return laravelBool(values.Get("add_total"))
}
