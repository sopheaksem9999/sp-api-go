package query

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"go.laravel.com/db"

	"github.com/sopheak/sp-api-go/envelope"
	"github.com/sopheak/sp-api-go/schema"
)

// ApplyOption tunes Apply.
type ApplyOption func(*applier)

// WithTenant scopes relation EXISTS subqueries to a tenant: a related table
// that has a tenant column only matches rows of that tenant, so a relation
// filter cannot reveal rows of another tenant.
func WithTenant(id string) ApplyOption {
	return func(a *applier) { a.tenant = id }
}

type applier struct {
	d      db.Dialect
	table  *schema.TableSchema
	tenant string
	err    *envelope.Error
}

// Apply turns a Spec into conditions, projection and ordering on q. Every
// column name comes from the schema, never from the request; values are bound.
// PostgreSQL-only operators (and the regex family off MySQL/MariaDB/PostgreSQL)
// answer 422 / 10004 on other dialects.
func Apply(ctx context.Context, q *db.Query, spec *Spec, table *schema.TableSchema, opts ...ApplyOption) (*db.Query, *envelope.Error) {
	a := &applier{d: db.From(ctx).Dialect(), table: table}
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
		sub = sub.WhereEq(there+"."+related.Tenant(), a.tenant)
	}
	if related.HasSoftDeletes() {
		sub = sub.WhereNull(there + ".deleted_at")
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

	switch op {
	case "is", "is_not":
		return a.is(q, quoted, full, op == "is_not", val)
	case "eq", "neq":
		single, list, isList := equalityOperand(v)
		switch {
		case op == "eq" && isList:
			return q.WhereIn(full, coerceAll(tbl, col, list))
		case op == "eq":
			return q.WhereEq(full, coerce(tbl, col, single))
		case isList:
			return q.WhereNotIn(full, coerceAll(tbl, col, list))
		}
		return q.WhereNe(full, coerce(tbl, col, single))
	case "like", "contains":
		return q.Where(full, "like", "%"+v+"%")
	case "not_like":
		return q.Where(full, "not like", "%"+v+"%")
	case "ilike":
		return q.WhereLike(full, "%"+strings.ReplaceAll(v, "*", "%")+"%", false)
	case "not_ilike":
		return q.WhereNotLike(full, "%"+strings.ReplaceAll(v, "*", "%")+"%", false)
	case "gt":
		return q.Where(full, ">", coerce(tbl, col, v))
	case "lt":
		return q.Where(full, "<", coerce(tbl, col, v))
	case "gte":
		return q.Where(full, ">=", coerce(tbl, col, v))
	case "lte":
		return q.Where(full, "<=", coerce(tbl, col, v))
	case "between", "not_between":
		parts := strings.SplitN(v, ",", 2)
		if len(parts) != 2 {
			return q
		}
		lo, hi := coerce(tbl, col, strings.TrimSpace(parts[0])), coerce(tbl, col, strings.TrimSpace(parts[1]))
		if op == "between" {
			return q.WhereBetween(full, lo, hi)
		}
		return q.WhereRaw(quoted+" not between ? and ?", lo, hi)
	case "in":
		return q.WhereIn(full, coerceAll(tbl, col, listItems(v)))
	case "not_in":
		return q.WhereNotIn(full, coerceAll(tbl, col, listItems(v)))
	case "starts_with":
		return q.Where(full, "like", v+"%")
	case "ends_with":
		return q.Where(full, "like", "%"+v)
	case "not_starts_with":
		return q.Where(full, "not like", v+"%")
	case "not_ends_with":
		return q.Where(full, "not like", "%"+v)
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
		if isTextFamily(def.Type) {
			return q.WhereGroup(func(g *db.Query) *db.Query { return g.WhereNull(full).OrWhereEq(full, "") })
		}
		return q.WhereNull(full)
	case "not_empty":
		def, _ := tbl.ColumnDef(col)
		if isTextFamily(def.Type) {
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
						g = g.OrWhere(a.table.Name()+"."+c, "=", strings.TrimSpace(kw))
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
