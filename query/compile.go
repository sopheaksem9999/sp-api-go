package query

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// ApplyOption tunes Apply.
type ApplyOption func(*applier)

// WithTenant scopes relation EXISTS subqueries to a tenant: a related table
// that has a tenant column only matches rows of that tenant, so a relation
// filter cannot reveal rows of another tenant.
func WithTenant(id string) ApplyOption {
	return func(a *applier) { a.tenant = id }
}

// WithColumnTypes gives Apply the PostgreSQL column types of each table it
// touches, so bound values carry typed casts (see Typed). It has no effect on
// other dialects.
func WithColumnTypes(lookup TypeLookup) ApplyOption {
	return func(a *applier) { a.lookup = lookup }
}

// RelatedScope tells Apply how a viewOwn holder is restricted on a related table
// a relation filter reaches: the owner column and value to match, or deny to
// match nothing. An empty column with deny false means no restriction (PHP
// OwnRecordsScope::apply inside the filter's subquery).
type RelatedScope func(related *schema.TableSchema) (column string, value any, deny bool)

// WithRelatedScope scopes relation filters (`relation.column=...`) by the
// caller's own-records restriction on the related table.
func WithRelatedScope(f RelatedScope) ApplyOption {
	return func(a *applier) { a.related = f }
}

type applier struct {
	related RelatedScope
	ctx     context.Context
	d       db.Dialect
	table   *schema.TableSchema
	tenant  string
	err     *envelope.Error
	lookup  TypeLookup
	types   map[string]map[string]string
}

// pgType is the PostgreSQL type of a column, or "" off PostgreSQL / when the
// types are unknown.
func (a *applier) pgType(table, col string) string {
	if a.d != db.Postgres || a.lookup == nil {
		return ""
	}
	if a.types == nil {
		a.types = map[string]map[string]string{}
	}
	cols, ok := a.types[table]
	if !ok {
		cols = a.lookup(a.ctx, table)
		a.types[table] = cols
	}
	return cols[col]
}

// bind is v prepared for comparison with table.col: cast on PostgreSQL typed
// columns. False means v cannot be a value of the column, so nothing matches.
func (a *applier) bind(table, col string, v any) (any, bool) {
	typ := a.pgType(table, col)
	if typ == "" {
		return v, true
	}
	if !Castable(typ, v) {
		return nil, false
	}
	return Typed(typ, v), true
}

// binds is bind for a list; members that cannot match are dropped.
func (a *applier) binds(table, col string, vs []any) []any {
	out := make([]any, 0, len(vs))
	for _, v := range vs {
		if b, ok := a.bind(table, col, v); ok {
			out = append(out, b)
		}
	}
	return out
}

const never = "1 = 0"

// Apply turns a Spec into conditions, projection and ordering on q. Every
// column name comes from the schema, never from the request; values are bound.
// PostgreSQL-only operators (and the regex family off MySQL/MariaDB/PostgreSQL)
// answer 422 / 10004 on other dialects.
func Apply(ctx context.Context, q *db.Query, spec *Spec, table *schema.TableSchema, opts ...ApplyOption) (*db.Query, *envelope.Error) {
	a := &applier{ctx: ctx, d: db.From(ctx).Dialect(), table: table}
	for _, o := range opts {
		o(a)
	}

	q = a.search(q, spec)
	if len(spec.Select) > 0 {
		cols := make([]string, len(spec.Select))
		for i, c := range spec.Select {
			cols[i] = table.Name() + "." + c
		}
		q = q.Select(cols...)
	}
	if spec.SortColumn != "" {
		dir := db.Desc
		if spec.Order == "asc" {
			dir = db.Asc
		}
		q = q.OrderByDirection(table.Name()+"."+spec.SortColumn, dir)
	}
	for _, node := range spec.Filters {
		q = a.node(q, node)
	}
	if a.err != nil {
		return nil, a.err
	}
	return q, nil
}

func (a *applier) fail(op Operator) {
	if a.err == nil {
		a.err = invalid(fmt.Sprintf("Operator '%s' is not supported on current driver '%s'.", op, a.d), "", "")
	}
}

func (a *applier) node(q *db.Query, n Node) *db.Query {
	switch n := n.(type) {
	case Group:
		return q.WhereGroup(func(g *db.Query) *db.Query { return a.groupBody(g, n) })
	case Condition:
		if n.Relation != "" {
			return a.relation(q, n)
		}
		return a.condition(q, a.table, n.Columns, n.Op, n.Value, n.Modifier)
	}
	return q
}

func (a *applier) groupBody(g *db.Query, n Group) *db.Query {
	for i, child := range n.Children {
		child := child
		build := func(s *db.Query) *db.Query { return a.node(s, child) }
		if n.Logic == "or" && i > 0 {
			g = g.OrWhereGroup(build)
		} else {
			g = g.WhereGroup(build)
		}
	}
	return g
}

// relation adds `EXISTS (select 1 from related where <link> and <condition>)`.
func (a *applier) relation(q *db.Query, c Condition) *db.Query {
	related, rel, ok := a.table.Related(c.Relation)
	if !ok {
		return q
	}
	here, there := a.table.Name(), related.Name()
	sub := db.Table(there).SelectRaw("1")
	switch rel.Kind {
	case schema.KindBelongsTo:
		sub = sub.WhereColumn(there+"."+orID(rel.OwnerKey), "=", here+"."+rel.ForeignKey)
	case schema.KindHasMany, schema.KindHasOne:
		sub = sub.WhereColumn(there+"."+rel.ForeignKey, "=", here+"."+orID(rel.LocalKey))
	case schema.KindBelongsToMany:
		sub = sub.Join(rel.Pivot, rel.Pivot+"."+rel.RelatedPivotKey, "=", there+"."+orID(rel.OwnerKey)).
			WhereColumn(rel.Pivot+"."+rel.ForeignPivotKey, "=", here+"."+orID(rel.LocalKey))
	default:
		return q
	}
	sub = a.condition(sub, related, c.Columns, c.Op, c.Value, c.Modifier)
	if a.tenant != "" && related.Tenant() != "" {
		if v, ok := a.bind(there, related.Tenant(), a.tenant); ok {
			sub = sub.WhereEq(there+"."+related.Tenant(), v)
		} else {
			sub = sub.WhereRaw(never)
		}
	}
	if related.HasSoftDeletes() {
		sub = sub.WhereNull(there + ".deleted_at")
	}
	if a.related != nil {
		col, val, deny := a.related(related)
		switch {
		case deny:
			sub = sub.WhereRaw(never)
		case col != "":
			sub = sub.WhereEq(there+"."+col, val)
		}
	}
	return q.WhereExists(sub)
}

func orID(s string) string {
	if s == "" {
		return "id"
	}
	return s
}

// condition applies one operator to one or more columns (any of them), and to
// every value of an (any)/(all) modifier.
func (a *applier) condition(q *db.Query, tbl *schema.TableSchema, cols []string, op Operator, val *string, modifier string) *db.Query {
	if val == nil && op != "is" && op != "is_not" && op != "empty" && op != "not_empty" {
		return q
	}
	if modifier != "" {
		vals := modifierValues(val)
		if len(vals) == 0 {
			return q
		}
		return q.WhereGroup(func(g *db.Query) *db.Query {
			for i, mv := range vals {
				build := func(s *db.Query) *db.Query { return a.condition(s, tbl, cols, op, &mv, "") }
				if modifier == "any" && i > 0 {
					g = g.OrWhereGroup(build)
				} else {
					g = g.WhereGroup(build)
				}
			}
			return g
		})
	}
	if len(cols) == 1 {
		return a.leaf(q, tbl, cols[0], op, val)
	}
	return q.WhereGroup(func(g *db.Query) *db.Query {
		for _, col := range cols {
			g = g.OrWhereGroup(func(s *db.Query) *db.Query { return a.leaf(s, tbl, col, op, val) })
		}
		return g
	})
}

// coerce gives a bound value the Go type of its column family, so PostgreSQL
// compares numbers and booleans natively. Anything that does not parse stays a
// string, which the database then compares (or rejects) itself.
func coerce(tbl *schema.TableSchema, col, v string) any {
	def, _ := tbl.ColumnDef(col)
	switch def.Type {
	case schema.TypeNumber:
		if i, err := strconv.ParseInt(v, 10, 64); err == nil {
			return i
		}
		if decimalRe.MatchString(v) {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				return f
			}
		}
	case schema.TypeBoolean:
		switch strings.ToLower(v) {
		case "true", "1", "t", "yes", "on":
			return true
		case "false", "0", "f", "no", "off":
			return false
		}
	}
	return v
}

var decimalRe = regexp.MustCompile(`^-?\d+\.\d+$`)

func coerceAll(tbl *schema.TableSchema, col string, vs []string) []any {
	out := make([]any, len(vs))
	for i, v := range vs {
		out[i] = coerce(tbl, col, v)
	}
	return out
}

func isTextFamily(t schema.ColumnType) bool {
	return t == schema.TypeText || t == schema.TypeUUID || t == schema.TypeJSON
}

// leaf is QueryBuilderFiltersUtils::applyOperator for a single column.
func (a *applier) leaf(q *db.Query, tbl *schema.TableSchema, col string, op Operator, val *string) *db.Query {
	full := tbl.Name() + "." + col
	quoted := a.d.Quote(full)
	var v string
	if val != nil {
		v = *val
	}

	switch op.family() {
	case familyRegex:
		if a.d == db.SQLite {
			a.fail(op)
			return q
		}
		return a.regex(q, quoted, op, v)
	case familyPostgres:
		if a.d != db.Postgres {
			a.fail(op)
			return q
		}
		return a.postgres(q, quoted, op, v)
	}

	typ := a.pgType(tbl.Name(), col)
	// compare is Where for a typed column: the value is cast, and one that
	// cannot be a value of the column matches nothing.
	compare := func(operator string, raw any) *db.Query {
		bound, ok := a.bind(tbl.Name(), col, raw)
		if !ok {
			return q.WhereRaw(never)
		}
		if typ == "json" {
			// json has no comparison operators: compare as jsonb.
			return q.WhereRaw("CAST("+quoted+" AS jsonb) "+operator+" CAST(? AS jsonb)", raw)
		}
		return q.Where(full, operator, bound)
	}
	// member is IN / NOT IN for a typed column.
	member := func(negated bool, raws []any) *db.Query {
		if typ == "json" {
			marks := make([]string, len(raws))
			for i := range raws {
				marks[i] = "CAST(? AS jsonb)"
			}
			not := ""
			if negated {
				not = "NOT "
			}
			if len(raws) == 0 {
				return q.WhereRaw(map[bool]string{true: "1 = 1", false: never}[negated])
			}
			return q.WhereRaw("CAST("+quoted+" AS jsonb) "+not+"IN ("+strings.Join(marks, ", ")+")", raws...)
		}
		bound := a.binds(tbl.Name(), col, raws)
		if negated {
			if len(bound) == 0 && len(raws) > 0 {
				return q.WhereNotNull(full) // no member can equal a value of this column
			}
			return q.WhereNotIn(full, bound)
		}
		return q.WhereIn(full, bound)
	}
	// like runs a text pattern against a column that is not text on PostgreSQL.
	like := func(not, pattern string) *db.Query {
		if typ != "" && IsCastType(typ) {
			return q.WhereRaw(quoted+"::text "+not+"like ?", pattern)
		}
		return q.Where(full, not+"like", pattern)
	}

	switch op {
	case "is", "is_not":
		return a.is(q, quoted, full, op == "is_not", val)
	case "eq", "neq":
		single, list, isList := equalityOperand(v)
		switch {
		case op == "eq" && isList:
			return member(false, coerceAll(tbl, col, list))
		case op == "eq":
			return compare("=", coerce(tbl, col, single))
		case isList:
			return member(true, coerceAll(tbl, col, list))
		}
		if _, ok := a.bind(tbl.Name(), col, coerce(tbl, col, single)); !ok {
			return q.WhereNotNull(full) // differs from every value of the column
		}
		return compare("!=", coerce(tbl, col, single))
	case "like", "contains":
		return like("", "%"+v+"%")
	case "not_like":
		return like("not ", "%"+v+"%")
	case "ilike":
		if typ != "" && IsCastType(typ) {
			return q.WhereRaw(quoted+"::text ilike ?", "%"+strings.ReplaceAll(v, "*", "%")+"%")
		}
		return q.WhereLike(full, "%"+strings.ReplaceAll(v, "*", "%")+"%", false)
	case "not_ilike":
		if typ != "" && IsCastType(typ) {
			return q.WhereRaw(quoted+"::text not ilike ?", "%"+strings.ReplaceAll(v, "*", "%")+"%")
		}
		return q.WhereNotLike(full, "%"+strings.ReplaceAll(v, "*", "%")+"%", false)
	case "gt":
		return compare(">", coerce(tbl, col, v))
	case "lt":
		return compare("<", coerce(tbl, col, v))
	case "gte":
		return compare(">=", coerce(tbl, col, v))
	case "lte":
		return compare("<=", coerce(tbl, col, v))
	case "between", "not_between":
		parts := strings.SplitN(v, ",", 2)
		if len(parts) != 2 {
			return q
		}
		lo, hi := coerce(tbl, col, strings.TrimSpace(parts[0])), coerce(tbl, col, strings.TrimSpace(parts[1]))
		blo, okLo := a.bind(tbl.Name(), col, lo)
		bhi, okHi := a.bind(tbl.Name(), col, hi)
		if !okLo || !okHi {
			if op == "between" {
				return q.WhereRaw(never)
			}
			return q.WhereNotNull(full)
		}
		if op == "between" {
			return q.WhereBetween(full, blo, bhi)
		}
		return q.WhereRaw(quoted+" not between ? and ?", blo, bhi)
	case "in":
		return member(false, coerceAll(tbl, col, listItems(v)))
	case "not_in":
		return member(true, coerceAll(tbl, col, listItems(v)))
	case "starts_with":
		return like("", v+"%")
	case "ends_with":
		return like("", "%"+v)
	case "not_starts_with":
		return like("not ", v+"%")
	case "not_ends_with":
		return like("not ", "%"+v)
	case "date_eq":
		return q.WhereDate(full, "=", v)
	case "date_neq":
		return q.WhereDate(full, "!=", v)
	case "date_gt":
		return q.WhereDate(full, ">", v)
	case "date_lt":
		return q.WhereDate(full, "<", v)
	case "date_gte":
		return q.WhereDate(full, ">=", v)
	case "date_lte":
		return q.WhereDate(full, "<=", v)
	case "empty":
		def, _ := tbl.ColumnDef(col)
		if isTextFamily(def.Type) && !IsCastType(typ) {
			return q.WhereGroup(func(g *db.Query) *db.Query { return g.WhereNull(full).OrWhereEq(full, "") })
		}
		return q.WhereNull(full)
	case "not_empty":
		def, _ := tbl.ColumnDef(col)
		if isTextFamily(def.Type) && !IsCastType(typ) {
			return q.WhereGroup(func(g *db.Query) *db.Query { return g.WhereNotNull(full).WhereNe(full, "") })
		}
		return q.WhereNotNull(full)
	}
	return q
}

// is handles `is.null`, `is.true`, `is.false` and `is.not_null`, and their
// `is_not` mirror.
func (a *applier) is(q *db.Query, quoted, full string, negated bool, val *string) *db.Query {
	if val == nil {
		if negated {
			return q.WhereNotNull(full)
		}
		return q.WhereNull(full)
	}
	not := ""
	if negated {
		not = "not "
	}
	switch strings.ToLower(*val) {
	case "true":
		return q.WhereRaw(quoted + " is " + not + "true")
	case "false":
		return q.WhereRaw(quoted + " is " + not + "false")
	case "not_null":
		if negated {
			return q.WhereNull(full)
		}
		return q.WhereNotNull(full)
	}
	return q
}

func (a *applier) regex(q *db.Query, quoted string, op Operator, v string) *db.Query {
	if a.d == db.Postgres {
		pg := map[Operator]string{
			"regex": "~", "match": "~", "imatch": "~*",
			"not_regex": "!~", "not_match": "!~", "not_imatch": "!~*",
		}[op]
		return q.WhereRaw(quoted+" "+pg+" ?", v)
	}
	// MySQL and MariaDB.
	negated := op == "not_regex" || op == "not_match" || op == "not_imatch"
	if op == "imatch" || op == "not_imatch" {
		v = strings.ToLower(v)
	}
	if negated {
		return q.WhereRaw("LOWER("+quoted+") NOT REGEXP ?", v)
	}
	return q.WhereRaw(quoted+" REGEXP ?", v)
}

func (a *applier) postgres(q *db.Query, quoted string, op Operator, v string) *db.Query {
	negated := strings.HasPrefix(string(op), "not_")
	base := strings.TrimPrefix(string(op), "not_")
	not := ""
	if negated {
		not = "NOT "
	}
	if fn, ok := map[string]string{
		"fts": "to_tsquery", "plfts": "plainto_tsquery", "phfts": "phraseto_tsquery", "wfts": "websearch_to_tsquery",
	}[base]; ok {
		return q.WhereRaw(not+"to_tsvector('simple', COALESCE("+quoted+"::text, '')) @@ "+fn+"('simple', ?)", v)
	}
	native := map[string]string{
		"cs": "@>", "cd": "<@", "ov": "&&", "sl": "<<", "sr": ">>", "nxl": "&<", "nxr": "&>", "adj": "-|-",
	}[base]
	return q.WhereRaw(not+quoted+" "+native+" ?", v)
}

var numericRe = regexp.MustCompile(`^\s*[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?\s*$`)

// search applies `search` (the table's Searchable columns) and `s` (every text
// column, plus every number column when the keyword is numeric).
func (a *applier) search(q *db.Query, spec *Spec) *db.Query {
	like := func(g *db.Query, col, kw string) *db.Query {
		full := a.table.Name() + "." + col
		if a.d == db.Postgres {
			return g.OrWhereLike(full, "%"+kw+"%", false)
		}
		return g.OrWhere(full, "like", "%"+kw+"%")
	}
	if spec.S != nil {
		kw := *spec.S
		var text, number []string
		for _, c := range a.table.FilterableColumns() {
			def, _ := a.table.ColumnDef(c)
			switch {
			case isTextFamily(def.Type):
				text = append(text, c)
			case def.Type == schema.TypeNumber:
				number = append(number, c)
			}
		}
		numeric := numericRe.MatchString(kw)
		if len(text) > 0 || (numeric && len(number) > 0) {
			q = q.WhereGroup(func(g *db.Query) *db.Query {
				for _, c := range text {
					g = like(g, c, kw)
				}
				if numeric {
					for _, c := range number {
						if b, ok := a.bind(a.table.Name(), c, strings.TrimSpace(kw)); ok {
							g = g.OrWhere(a.table.Name()+"."+c, "=", b)
						}
					}
				}
				return g
			})
		}
	}
	if spec.Search != "" {
		cols := a.table.SearchColumns()
		if len(cols) > 0 {
			kw := spec.Search
			if a.d == db.Postgres {
				kw = strings.ReplaceAll(kw, "*", "%")
			}
			q = q.WhereGroup(func(g *db.Query) *db.Query {
				for _, c := range cols {
					g = like(g, c, kw)
				}
				return g
			})
		}
	}
	return q
}
