package query

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// CursorSpec describes one keyset page. Build it with ParseCursor.
type CursorSpec struct {
	Table      string
	PrimaryKey string
	Column     string // the column the cursor pages on
	IsUUID     bool   // Column holds UUIDs: only a valid UUID counts as a cursor
	ColumnType schema.ColumnType
	KeyType    schema.ColumnType
	Order      string // "asc" | "desc"
	Direction  string // "next" | "prev"
	Cursor     string // the raw `cursor` parameter
	PerPage    int
	SkipTotal  bool
	Composite  bool // emit c1. tokens when Column is not the primary key
	Boundary   bool // compute last_cursor
	// Selected is the explicit `select=` column list. The cursor column and the
	// key are added to the query when missing and stripped from the rows.
	Selected []string
	// ColumnPG and KeyPG are the PostgreSQL types of the cursor column and the
	// key ("" off PostgreSQL): cursor values are bound with a typed cast and a
	// value the type cannot hold is no cursor.
	ColumnPG, KeyPG string
}

// ParseCursor reads the cursor parameters of a list request. The cursor
// column is `cursor_column`, else the sort column. A column the table does not
// expose is a 422 (PHP would pass it to ORDER BY unchecked).
func ParseCursor(values url.Values, table *schema.TableSchema, spec *Spec, opts Options) (CursorSpec, *envelope.Error) {
	column := spec.SortColumn
	if requested := strings.TrimSpace(values.Get("cursor_column")); requested != "" {
		if table.IsHidden(requested) || !table.IsSortable(requested) {
			return CursorSpec{}, invalid("Invalid cursor_column", "cursor_column",
				fmt.Sprintf("The column '%s' cannot be used as a cursor", requested))
		}
		column = requested
	}
	def, _ := table.ColumnDef(column)
	keyDef, _ := table.ColumnDef(table.Key())
	direction := "next"
	if values.Get("direction") == "prev" {
		direction = "prev"
	}
	return CursorSpec{
		Table:      table.Name(),
		PrimaryKey: table.Key(),
		Column:     column,
		IsUUID:     def.Type == schema.TypeUUID,
		ColumnType: def.Type,
		KeyType:    keyDef.Type,
		Order:      spec.Order,
		Direction:  direction,
		Cursor:     values.Get("cursor"),
		PerPage:    PerPage(values, opts),
		SkipTotal:  SkipTotal(values, opts),
		Composite:  opts.Composite,
		Boundary:   opts.Boundary,
		Selected:   spec.Select,
	}, nil
}

var uuidRe = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// CursorPage reads one page of q in the list order (cursor column, then the key
// as a tie-break) and returns the rows, the cursor `meta` and the X-Cursor
// header value. It is CursorPaginator::paginate: `next` returns the rows after
// the cursor; `prev` reads the reverse order so LIMIT keeps the rows nearest the
// cursor, then reverses them back; `last_cursor` is the row just before the
// last page. The page is read with exactly `per_page` rows.
func CursorPage(ctx context.Context, q *db.Query, spec CursorSpec) (rows []map[string]any, meta map[string]any, xCursor string, err error) {
	direction := "next"
	if spec.Direction == "prev" {
		direction = "prev"
	}
	order := strings.ToLower(spec.Order)
	if order != "asc" && order != "desc" {
		order = "desc"
	}
	reverse := "asc"
	if order == "asc" {
		reverse = "desc"
	}
	dir := func(o string) db.Direction {
		if o == "asc" {
			return db.Asc
		}
		return db.Desc
	}
	col, pk := spec.Table+"."+spec.Column, spec.Table+"."+spec.PrimaryKey
	useComposite := spec.Composite && spec.Column != spec.PrimaryKey

	cursor, key := DecodeToken(spec.Cursor)
	if !spec.IsUUID {
		cursor = digitsToInt(cursor)
	}
	hasCursor := cursor != nil && cursor != "" && cursor != int64(0)
	if spec.IsUUID && hasCursor {
		if s, ok := cursor.(string); !ok || !uuidRe.MatchString(s) {
			hasCursor, cursor, key = false, nil, nil
		}
	}
	// A value the column's type cannot hold (a hand-written or stale cursor) is
	// not a cursor: PostgreSQL would fail the query with a 500 where PHP on
	// MySQL compares it as text, so it opens the first page instead.
	if hasCursor && !fitsType(spec.ColumnType, cursor) {
		hasCursor, cursor, key = false, nil, nil
	}
	if key != nil && !fitsType(spec.KeyType, key) {
		key = nil
	}
	if hasCursor && !Castable(spec.ColumnPG, cursor) {
		hasCursor, cursor, key = false, nil, nil
	}
	if key != nil && !Castable(spec.KeyPG, key) {
		key = nil
	}

	total := 0
	var lastCursor any
	if !spec.SkipTotal {
		if total, err = q.Reorder().Count(ctx); err != nil {
			return nil, nil, "", err
		}
		if total > spec.PerPage && spec.Boundary {
			size := total % spec.PerPage
			if size == 0 {
				size = spec.PerPage
			}
			boundary := q.Reorder().Reselect(uniqueStrings(col, pk)...).OrderByDirection(col, dir(reverse))
			if useComposite {
				boundary = boundary.OrderByDirection(pk, dir(reverse))
			}
			got, err := FetchRows(ctx, boundary.Limit(size+1))
			if err != nil {
				return nil, nil, "", err
			}
			if len(got) > 0 {
				lastCursor = cursorFor(got[len(got)-1], spec, useComposite)
			}
		}
	}

	// The cursors are read from the rows, so the cursor column and the key must
	// be loaded even when `select=` left them out; they are removed again below.
	var added []string
	for _, c := range []string{spec.Column, spec.PrimaryKey} {
		if len(spec.Selected) > 0 && !contains(spec.Selected, c) && !contains(added, c) {
			added = append(added, c)
			q = q.Select(spec.Table + "." + c)
		}
	}

	readBackwards := hasCursor && direction == "prev"
	queryOrder := order
	if readBackwards {
		queryOrder = reverse
	}
	q = q.Reorder().OrderByDirection(col, dir(queryOrder))

	if hasCursor {
		op := "<"
		if queryOrder == "asc" {
			op = ">"
		}
		cursor, key := Typed(spec.ColumnPG, cursor), Typed(spec.KeyPG, key)
		if useComposite && key != nil {
			// The tie-break compares against the key component, strictly: an
			// inclusive comparison would serve the cursor row again.
			q = q.WhereGroup(func(g *db.Query) *db.Query {
				return g.Where(col, op, cursor).OrWhereGroup(func(s *db.Query) *db.Query {
					return s.WhereEq(col, cursor).Where(pk, op, key)
				})
			})
		} else {
			q = q.Where(col, op, cursor)
		}
	}
	if useComposite {
		q = q.OrderByDirection(pk, dir(queryOrder))
	}

	if rows, err = FetchRows(ctx, q.Limit(spec.PerPage)); err != nil {
		return nil, nil, "", err
	}
	if readBackwards {
		for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
			rows[i], rows[j] = rows[j], rows[i]
		}
	}

	var next, prev any
	if len(rows) > 0 {
		next = cursorFor(rows[len(rows)-1], spec, useComposite)
		prev = cursorFor(rows[0], spec, useComposite)
	}
	for _, row := range rows {
		for _, c := range added {
			delete(row, c)
		}
	}

	meta = map[string]any{
		"cursor":        next,
		"next_cursor":   next,
		"prev_cursor":   prev,
		"direction":     direction,
		"cursor_column": spec.Column,
		"total":         total,
		"first_cursor":  nil,
		"last_cursor":   lastCursor,
	}
	if next != nil {
		xCursor = plainString(next)
	}
	return rows, meta, xCursor, nil
}

// cursorFor is the cursor of a row: a compound token when both the value and
// the key exist, else the plain cursor value.
func cursorFor(row map[string]any, spec CursorSpec, useComposite bool) any {
	value, key := row[spec.Column], row[spec.PrimaryKey]
	if useComposite && value != nil && key != nil {
		return EncodeToken(value, key)
	}
	return value
}

var timestampPrefixRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)

// fitsType reports whether a decoded cursor value can be compared with a column
// of the family without a database type error.
func fitsType(t schema.ColumnType, v any) bool {
	switch t {
	case schema.TypeTemporal:
		s, ok := v.(string)
		return ok && timestampPrefixRe.MatchString(s)
	case schema.TypeNumber:
		switch x := v.(type) {
		case int64, float64:
			return true
		case string:
			_, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
			return err == nil
		}
		return false
	}
	return true
}

// digitsToInt is the "cast numeric strings to int" step: a cursor that is all
// digits as PHP would print it becomes an integer, which PostgreSQL compares
// with an index.
func digitsToInt(v any) any {
	var s string
	switch x := v.(type) {
	case string:
		s = x
	case int64:
		return v
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 {
			return v
		}
		b, ok := appendPHPFloat(nil, x)
		if !ok {
			return v
		}
		s = string(b)
	default:
		return v
	}
	if s == "" {
		return v
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return v
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return int64(math.MaxInt64) // PHP: (int) of a huge digit string saturates
	}
	return n
}

func uniqueStrings(in ...string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// LimitPage serves limit-only mode: the first `limit` rows in list order, no
// COUNT(*) and no pagination keys. With includeTotal, meta.total is the number
// of rows returned, as is X-Total-Count.
func LimitPage(ctx context.Context, q *db.Query, limit int, includeTotal bool) (rows []map[string]any, meta map[string]any, headers map[string]string, err error) {
	if rows, err = FetchRows(ctx, q.Limit(limit)); err != nil {
		return nil, nil, nil, err
	}
	meta, headers = map[string]any{}, map[string]string{}
	if includeTotal {
		meta["total"] = len(rows)
		headers["X-Total-Count"] = strconv.Itoa(len(rows))
	}
	return rows, meta, headers, nil
}
