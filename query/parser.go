package query

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/sopheak/sp-api-go/envelope"
	"github.com/sopheak/sp-api-go/schema"
)

// Node is a filter tree node: a Condition or a Group.
type Node interface{ isNode() }

// Group joins its children with AND or OR.
type Group struct {
	Logic    string // "and" | "or"
	Children []Node
}

// Condition is one `column=operator.value` filter. Columns have already been
// checked against the schema, so every name is safe to hand to the query
// builder. More than one column means "any of them" (`a,b=like.x`).
type Condition struct {
	Relation string // relation alias for `relation.column=...`, else ""
	Columns  []string
	Op       Operator
	Value    *string // nil when the value was absent or the literal `null`
	Modifier string  // "", "any" or "all"
}

func (Group) isNode()     {}
func (Condition) isNode() {}

// Aggregate is one `aggregate=` token.
type Aggregate struct {
	Func   string // count | sum | avg | min | max
	Column string // "" for count(*)
	Alias  string
}

// Spec is a parsed list request, free of any database state.
type Spec struct {
	Filters    []Node // ANDed together
	Search     string // `search`: the table's Searchable columns, OR-ed
	S          *string
	Select     []string // main-table columns; nil means every column
	SortColumn string
	Order      string // "asc" | "desc"
	Aggregates []Aggregate
	GroupBy    []string
}

func invalid(message string, field string, detail string) *envelope.Error {
	if field == "" {
		return envelope.ValidationError(message, nil)
	}
	return envelope.ValidationError(message, map[string][]string{field: {detail}})
}

// ParseRequest reads filters, search, select, sort and aggregates from a query
// string. It never reads pagination parameters (see SelectMode).
//
// Like the PHP engine, a filter on a column the table does not expose is
// ignored; unlike it, a filter, sort, select, group_by or aggregate that names
// a hidden column is rejected with 422 / 10004, so a client cannot probe one.
func ParseRequest(values url.Values, table *schema.TableSchema) (*Spec, *envelope.Error) {
	spec := &Spec{}
	p := &parser{table: table}

	if err := nestedFilterError(values); err != nil {
		return nil, err
	}

	for _, logic := range []string{"and", "or"} {
		for _, raw := range values[logic] {
			raw = strings.TrimSpace(raw)
			if !strings.HasPrefix(raw, "(") || !strings.HasSuffix(raw, ")") {
				continue
			}
			node, err := p.groupNode(logic, raw)
			if err != nil {
				return nil, err
			}
			if node != nil {
				spec.Filters = append(spec.Filters, node)
			}
		}
	}

	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, baseKey(k))
	}
	sort.Strings(keys)
	keys = uniq(keys)
	for _, key := range keys {
		if key == "and" || key == "or" || key == "search" || key == "lazy" {
			continue
		}
		for _, raw := range valuesOf(values, key) {
			if key == "total" && isBooleanLike(raw) {
				continue
			}
			expr, ok, err := parseOperatorExpression(raw)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			cond, err := p.condition(key, expr)
			if err != nil {
				return nil, err
			}
			if cond != nil {
				spec.Filters = append(spec.Filters, *cond)
			}
		}
	}

	if kw := strings.TrimSpace(values.Get("search")); kw != "" {
		spec.Search = kw
	}
	if _, has := values["s"]; has {
		s := values.Get("s")
		spec.S = &s
	}

	var err *envelope.Error
	if spec.Select, err = parseSelect(values.Get("select"), table); err != nil {
		return nil, err
	}
	if spec.SortColumn, spec.Order, err = resolveSort(values, table); err != nil {
		return nil, err
	}
	if spec.Aggregates, spec.GroupBy, err = parseAggregates(values, table); err != nil {
		return nil, err
	}
	return spec, nil
}

type parser struct{ table *schema.TableSchema }

func baseKey(k string) string {
	if i := strings.IndexByte(k, '['); i > 0 {
		return k[:i]
	}
	return k
}

func valuesOf(values url.Values, key string) []string {
	var out []string
	for k, vs := range values {
		if baseKey(k) == key {
			out = append(out, vs...)
		}
	}
	sort.Strings(out)
	return out
}

func uniq(sorted []string) []string {
	out := sorted[:0]
	for i, s := range sorted {
		if i == 0 || s != sorted[i-1] {
			out = append(out, s)
		}
	}
	return out
}

// nestedFilterError mirrors the PHP guard against `filter[col][op]=v`: a key
// nested two levels deep can only be a mistaken bracket-style filter.
func nestedFilterError(values url.Values) *envelope.Error {
	keys := make([]string, 0, len(values))
	for k := range values {
		if strings.Count(k, "[") >= 2 {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	name := baseKey(keys[0])
	return invalid(
		fmt.Sprintf("Invalid filter for '%s': bracket-style filters (e.g. %s[operator]=value or %s[column][operator]=value) are not supported. Pass filters as '{column}={operator}.{value}' query parameters instead, e.g. created_at=gte.2026-08-01T00:00:00.000.", name, name, name),
		name, "bracket-style filters are not supported")
}

// operatorExpr is a parsed `operator.value` string.
type operatorExpr struct {
	op       Operator
	value    *string
	modifier string
}

var (
	notExprRe = regexp.MustCompile(`(?i)^not\.([a-z_]+(?:\((?:any|all)\))?)\.(.+)$`)
	exprRe    = regexp.MustCompile(`(?i)^([a-z_]+(?:\((?:any|all)\))?)\.(.+)$`)
	opNameRe  = regexp.MustCompile(`(?i)^([a-z_]+)(?:\((any|all)\))?$`)
)

// parseOperatorExpression is QueryBuilderFiltersUtils::parseOperatorExpression.
// ok is false for anything that is not an operator expression, which the engine
// skips. A `not.` on an operator without a negated form is an error.
func parseOperatorExpression(raw string) (expr operatorExpr, ok bool, err *envelope.Error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return expr, false, nil
	}
	switch raw {
	case "is", "is_not", "empty", "not_empty":
		return operatorExpr{op: Operator(raw)}, true, nil
	}
	negated := false
	m := notExprRe.FindStringSubmatch(raw)
	if m != nil {
		negated = true
	} else if m = exprRe.FindStringSubmatch(raw); m == nil {
		return expr, false, nil
	}
	name, modifier, valid := splitOperatorName(m[1])
	if !valid {
		return expr, false, nil
	}
	if negated {
		neg, has := name.Negate()
		if !has {
			return expr, false, invalid(
				fmt.Sprintf("Operator '%s' has no negated form; 'not.%s' is not supported.", name, name), "", "")
		}
		name = neg
	}
	expr = operatorExpr{op: name, modifier: modifier}
	if m[2] != "null" {
		v := m[2]
		expr.value = &v
	}
	return expr, true, nil
}

func splitOperatorName(raw string) (Operator, string, bool) {
	m := opNameRe.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return "", "", false
	}
	op := Operator(strings.ToLower(m[1]))
	if !op.Known() {
		return "", "", false
	}
	return op, strings.ToLower(m[2]), true
}

// resolveColumns turns a filter key (`name`, `a,b`, `table.name`) into allowed
// column names. Hidden columns are an error; unknown ones are dropped.
func (p *parser) resolveColumns(table *schema.TableSchema, key, field string) ([]string, *envelope.Error) {
	var out []string
	for _, c := range strings.Split(key, ",") {
		c = strings.TrimSpace(c)
		if i := strings.IndexByte(c, '.'); i >= 0 {
			c = strings.SplitN(c, ".", 3)[1]
		}
		if table.IsHidden(c) {
			return nil, invalid("Invalid filter", field, fmt.Sprintf("The column '%s' cannot be filtered", c))
		}
		if table.IsFilterable(c) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (p *parser) condition(key string, expr operatorExpr) (*Condition, *envelope.Error) {
	if strings.Contains(key, ".") {
		return p.relationCondition(key, expr)
	}
	cols, err := p.resolveColumns(p.table, key, key)
	if err != nil || len(cols) == 0 {
		return nil, err
	}
	if err := checkValue(expr); err != nil {
		return nil, err
	}
	return &Condition{Columns: cols, Op: expr.op, Value: expr.value, Modifier: expr.modifier}, nil
}

func (p *parser) relationCondition(key string, expr operatorExpr) (*Condition, *envelope.Error) {
	alias, column, _ := strings.Cut(key, ".")
	related, _, ok := p.table.Related(alias)
	if !ok {
		return nil, nil
	}
	if related.IsHidden(column) {
		return nil, invalid("Invalid filter", key, fmt.Sprintf("The column '%s' cannot be filtered", column))
	}
	if !related.IsFilterable(column) {
		return nil, nil
	}
	if err := checkValue(expr); err != nil {
		return nil, err
	}
	return &Condition{Relation: alias, Columns: []string{column}, Op: expr.op, Value: expr.value, Modifier: expr.modifier}, nil
}

// checkValue rejects the one value the engine cannot interpret: an `is` test
// against anything but null, true, false or not_null.
func checkValue(expr operatorExpr) *envelope.Error {
	if expr.op != "is" && expr.op != "is_not" {
		return nil
	}
	if expr.value == nil {
		return nil
	}
	switch strings.ToLower(*expr.value) {
	case "true", "false", "not_null":
		return nil
	}
	return invalid(fmt.Sprintf("Operator '%s' only accepts null, not_null, true or false.", expr.op), "", "")
}

func isBooleanLike(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "0", "true", "false", "yes", "no", "on", "off":
		return true
	}
	return false
}

// groupNode parses `and=(...)` / `or=(...)`. Malformed parts are skipped, as in
// PHP; a group left with no children disappears.
func (p *parser) groupNode(logic, raw string) (Node, *envelope.Error) {
	inner := strings.TrimSpace(raw[1 : len(raw)-1])
	if inner == "" {
		return nil, nil
	}
	group := Group{Logic: logic}
	for _, part := range splitGroupParts(inner) {
		child, err := p.groupExpression(part)
		if err != nil {
			return nil, err
		}
		if child != nil {
			group.Children = append(group.Children, child)
		}
	}
	if len(group.Children) == 0 {
		return nil, nil
	}
	return group, nil
}

var (
	nestedGroupRe = regexp.MustCompile(`(?i)^(and|or)\((.*)\)$`)
	groupCondRe   = regexp.MustCompile(`^(.+?)\.(.+)$`)
	groupRelRe    = regexp.MustCompile(`^([A-Za-z_]\w*\.[A-Za-z_]\w*)\.(.+)$`)
)

func (p *parser) groupExpression(expression string) (Node, *envelope.Error) {
	expression = strings.TrimSpace(expression)
	if expression == "" {
		return nil, nil
	}
	if m := nestedGroupRe.FindStringSubmatch(expression); m != nil {
		return p.groupNode(strings.ToLower(m[1]), "("+m[2]+")")
	}
	m := groupCondRe.FindStringSubmatch(expression)
	if m == nil {
		return nil, nil
	}
	column := strings.TrimSpace(m[1])
	expr, ok, err := parseOperatorExpression(strings.TrimSpace(m[2]))
	if err != nil {
		return nil, err
	}
	if !ok {
		// `alias.column.operator.value`: the first-dot split read `column` as the operator.
		if rm := groupRelRe.FindStringSubmatch(expression); rm != nil {
			column = rm[1]
			if expr, ok, err = parseOperatorExpression(strings.TrimSpace(rm[2])); err != nil {
				return nil, err
			}
		}
	}
	if !ok {
		return nil, nil
	}
	cond, err := p.condition(column, expr)
	if err != nil || cond == nil {
		return nil, err
	}
	return *cond, nil
}

// splitGroupParts splits on top-level commas, keeping double-quoted items
// (`"Acme, Inc."`) and nested parentheses intact.
func splitGroupParts(value string) []string {
	var parts []string
	var buf strings.Builder
	depth, inQuotes := 0, false
	flush := func() {
		if s := strings.TrimSpace(buf.String()); s != "" {
			parts = append(parts, s)
		}
		buf.Reset()
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if inQuotes {
			buf.WriteByte(c)
			if c == '\\' && i+1 < len(value) {
				i++
				buf.WriteByte(value[i])
			} else if c == '"' {
				inQuotes = false
			}
			continue
		}
		switch {
		case c == '"':
			inQuotes = true
		case c == '(':
			depth++
		case c == ')' && depth > 0:
			depth--
		case c == ',' && depth == 0:
			flush()
			continue
		}
		buf.WriteByte(c)
	}
	flush()
	return parts
}

// SplitList splits a comma-separated list. Items are trimmed; an item wrapped
// in double quotes keeps commas and parentheses, with `\"` and `\\` as escapes
// (PostgREST syntax: `"Acme, Inc.",B`). It is QueryBuilderFiltersUtils::splitList.
func SplitList(value string) []string {
	var items []string
	var cur strings.Builder
	quoted, inQuotes := false, false
	finish := func() {
		if quoted {
			items = append(items, cur.String())
		} else {
			items = append(items, strings.TrimSpace(cur.String()))
		}
		cur.Reset()
		quoted = false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case inQuotes:
			if c == '\\' && i+1 < len(value) && (value[i+1] == '"' || value[i+1] == '\\') {
				i++
				cur.WriteByte(value[i])
			} else if c == '"' {
				inQuotes = false
			} else {
				cur.WriteByte(c)
			}
		case c == '"' && strings.TrimSpace(cur.String()) == "" && !quoted:
			cur.Reset()
			quoted, inQuotes = true, true
		case c == ',':
			finish()
		case !quoted || strings.TrimSpace(string(c)) != "":
			cur.WriteByte(c)
		}
	}
	finish()
	return items
}

// listItems is the item list of `in` / `not_in`, with or without parentheses.
func listItems(value string) []string {
	v := strings.TrimSpace(value)
	if len(v) >= 2 && strings.HasPrefix(v, "(") && strings.HasSuffix(v, ")") {
		v = v[1 : len(v)-1]
	}
	return SplitList(v)
}

// equalityOperand is the operand of `eq` / `neq`: the whole value as one
// string, or a list only for an explicit parenthesised list (`eq.(a,b)`).
func equalityOperand(value string) (single string, list []string, isList bool) {
	v := strings.TrimSpace(value)
	if len(v) >= 2 && strings.HasPrefix(v, "(") && strings.HasSuffix(v, ")") {
		items := SplitList(v[1 : len(v)-1])
		if len(items) == 1 {
			return items[0], nil, false
		}
		return "", items, true
	}
	if strings.HasPrefix(v, `"`) {
		items := SplitList(v)
		if len(items) == 1 {
			return items[0], nil, false
		}
		return "", items, true
	}
	return v, nil, false
}

// modifierValues reads the `{a,b}` list that an (any)/(all) modifier takes.
func modifierValues(value *string) []string {
	if value == nil {
		return nil
	}
	v := strings.TrimSpace(*value)
	if !strings.HasPrefix(v, "{") || !strings.HasSuffix(v, "}") || len(v) < 2 {
		return nil
	}
	var out []string
	for _, part := range strings.Split(v[1:len(v)-1], ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// splitMain returns the segments of a select list, splitting on commas outside
// parentheses.
func splitMain(selectParam string) []string {
	var parts []string
	var buf strings.Builder
	depth := 0
	for _, c := range selectParam {
		switch {
		case c == '(':
			depth++
		case c == ')' && depth > 0:
			depth--
		case c == ',' && depth == 0:
			parts = append(parts, buf.String())
			buf.Reset()
			continue
		}
		buf.WriteRune(c)
	}
	return append(parts, buf.String())
}

var relationSegmentRe = regexp.MustCompile(`^\w+(?::\w+)?\(.*\)$`)

// parseSelect returns the main-table columns of `select=`; relation segments
// (`rel(id,title)`) belong to the include resolver and are skipped. nil means
// all columns. A hidden column is a 422; an unknown one is dropped.
func parseSelect(param string, table *schema.TableSchema) ([]string, *envelope.Error) {
	if strings.TrimSpace(param) == "" || param == "0" {
		return nil, nil
	}
	var cols []string
	for _, seg := range splitMain(param) {
		seg = strings.TrimSpace(seg)
		seg = strings.TrimPrefix(seg, "with=")
		if seg == "" || relationSegmentRe.MatchString(seg) {
			continue
		}
		if seg == "*" {
			return nil, nil
		}
		if i := strings.IndexByte(seg, '.'); i >= 0 {
			seg = strings.SplitN(seg, ".", 3)[1]
		}
		if table.IsHidden(seg) {
			return nil, invalid("Invalid select", "select", fmt.Sprintf("The column '%s' cannot be selected", seg))
		}
		if table.IsFilterable(seg) && !contains(cols, seg) {
			cols = append(cols, seg)
		}
	}
	return cols, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// resolveSort is QueryBuilderFiltersUtils::resolveSort: `created_at` when the
// table sorts on it, else the primary key; an unusable `sortby` falls back to
// that default, except a hidden column, which is a 422.
func resolveSort(values url.Values, table *schema.TableSchema) (column, order string, err *envelope.Error) {
	order = strings.ToLower(values.Get("order"))
	if order != "asc" && order != "desc" {
		order = "desc"
	}
	fallback := table.Key()
	if table.IsSortable("created_at") {
		fallback = "created_at"
	}
	requested := strings.TrimSpace(values.Get("sortby"))
	if requested == "" || requested == "0" {
		return fallback, order, nil
	}
	if i := strings.LastIndexByte(requested, '.'); i >= 0 {
		requested = requested[i+1:]
	}
	if table.IsHidden(requested) {
		return "", "", invalid("Invalid sort", "sortby", fmt.Sprintf("The column '%s' cannot be sorted", requested))
	}
	if !table.IsSortable(requested) {
		if !table.IsSortable(fallback) {
			if cols := table.FilterableColumns(); len(cols) > 0 {
				fallback = cols[0]
			}
		}
		return fallback, order, nil
	}
	return requested, order, nil
}

// parseAggregates validates `aggregate=` and `group_by=`. Aggregation itself is
// run by the list handler; this only reads the tokens and guards the columns.
func parseAggregates(values url.Values, table *schema.TableSchema) ([]Aggregate, []string, *envelope.Error) {
	param := values.Get("aggregate")
	if strings.TrimSpace(param) == "" || param == "0" {
		return nil, nil, nil
	}
	var groupBy []string
	for _, c := range strings.Split(values.Get("group_by"), ",") {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if i := strings.LastIndexByte(c, '.'); i >= 0 {
			c = c[i+1:]
		}
		if table.IsHidden(c) {
			return nil, nil, invalid("Invalid group_by", "group_by", fmt.Sprintf("The column '%s' cannot be grouped", c))
		}
		if table.IsFilterable(c) && !contains(groupBy, c) {
			groupBy = append(groupBy, c)
		}
	}
	var aggs []Aggregate
	for _, token := range splitMain(param) {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		fn, col := token, ""
		switch {
		case strings.Contains(token, "("):
			open := strings.IndexByte(token, '(')
			fn, col = token[:open], strings.TrimSuffix(token[open+1:], ")")
		case strings.Contains(token, ":"):
			fn, col, _ = strings.Cut(token, ":")
		case strings.Contains(token, "."):
			fn, col, _ = strings.Cut(token, ".")
		}
		fn = strings.ToLower(fn)
		col = strings.TrimSpace(col)
		if col == "*" {
			col = ""
		}
		switch fn {
		case "count", "sum", "avg", "min", "max":
		default:
			return nil, nil, invalid(fmt.Sprintf("Unsupported aggregate function '%s' in '%s'. Use count, sum, avg, min or max.", fn, token), "aggregate", "unsupported function")
		}
		if i := strings.LastIndexByte(col, '.'); i >= 0 {
			col = col[i+1:]
		}
		if col != "" {
			if table.IsHidden(col) {
				return nil, nil, invalid("Invalid aggregate", "aggregate", fmt.Sprintf("The column '%s' cannot be aggregated", col))
			}
			if !table.IsFilterable(col) {
				return nil, nil, invalid(fmt.Sprintf("Unknown column '%s' in aggregate '%s'.", col, token), "aggregate", "unknown column")
			}
		}
		if fn != "count" && col == "" {
			return nil, nil, invalid(fmt.Sprintf("Aggregate '%s' needs a column, e.g. '%s:column'.", token, fn), "aggregate", "missing column")
		}
		alias := fn
		if col != "" {
			alias += "_" + col
		}
		aggs = append(aggs, Aggregate{Func: fn, Column: col, Alias: alias})
	}
	return aggs, groupBy, nil
}
