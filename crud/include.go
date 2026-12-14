package crud

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/query"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// maxIncludeDepth is PHP's `record.max_depth`.
const maxIncludeDepth = 10

// ReadGuard decides whether the caller may read a related table and, when they
// hold only the view-own permission there, which rows. It returns an
// *envelope.Error (401 / 403) to refuse the include; a nil scope means no
// own-records restriction. The HTTP layer sets it on the Caller; host code
// calling the service directly leaves it nil and is trusted.
type ReadGuard func(ctx context.Context, t *schema.TableSchema) (*OwnerScope, error)

// includeNode is one relation of a `with=` / `select=rel(...)` request.
type includeNode struct {
	rel      schema.Relation
	table    *schema.TableSchema
	cols     []string // requested columns; nil = every visible column
	filters  url.Values
	children []*includeNode
}

var segmentRe = regexp.MustCompile(`^([A-Za-z_]\w*)\s*\((.*)\)$`)

// splitTop splits on commas outside parentheses and double quotes.
func splitTop(s string) []string {
	var parts []string
	depth, start, quoted := 0, 0, false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && quoted:
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == ',' && depth == 0:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

func includeError(detail string) *envelope.Error {
	return envelope.ValidationError("Invalid include", map[string][]string{"with": {detail}})
}

// parseIncludes reads the relations requested by `with=` (names, dotted paths
// and `rel(cols, nested(...), col=op.value)`, or a JSON array of those) and by
// the relation segments of `select=`. Several requests for one relation merge.
func parseIncludes(values url.Values, t *schema.TableSchema) ([]*includeNode, *envelope.Error) {
	var segments []string
	for _, raw := range values["with"] {
		raw = strings.TrimSpace(raw)
		if strings.HasPrefix(raw, "[") {
			var list []string
			if err := json.Unmarshal([]byte(raw), &list); err == nil {
				segments = append(segments, list...)
				continue
			}
		}
		segments = append(segments, splitTop(raw)...)
	}
	for _, raw := range values["select"] {
		for _, seg := range splitTop(raw) {
			seg = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(seg), "with="))
			if segmentRe.MatchString(seg) {
				segments = append(segments, seg)
			}
		}
	}
	var nodes []*includeNode
	for _, seg := range segments {
		seg = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(seg), "with="))
		if seg == "" {
			continue
		}
		var err *envelope.Error
		if nodes, err = mergeSegment(nodes, t, seg, 1); err != nil {
			return nil, err
		}
	}
	return nodes, nil
}

// mergeSegment parses one segment (`name`, `a.b.c`, `name(args)`) under parent
// table t and merges it into nodes.
func mergeSegment(nodes []*includeNode, t *schema.TableSchema, seg string, depth int) ([]*includeNode, *envelope.Error) {
	if depth > maxIncludeDepth {
		return nil, includeError(fmt.Sprintf("Relationship depth exceeds the maximum of %d", maxIncludeDepth))
	}
	name, args, hasArgs := seg, "", false
	if m := segmentRe.FindStringSubmatch(seg); m != nil {
		name, args, hasArgs = m[1], m[2], true
	}
	rest := ""
	if !hasArgs {
		name, rest, _ = strings.Cut(seg, ".")
	}
	name = strings.TrimSpace(name)
	related, rel, ok := t.Related(name)
	if !ok {
		return nil, includeError(fmt.Sprintf("Unknown relationship '%s' on table '%s'", name, t.Name()))
	}
	var node *includeNode
	for _, n := range nodes {
		if n.rel.Name == rel.Name {
			node = n
		}
	}
	if node == nil {
		node = &includeNode{rel: rel, table: related}
		nodes = append(nodes, node)
	}
	if rest != "" {
		var err *envelope.Error
		node.children, err = mergeSegment(node.children, related, rest, depth+1)
		return nodes, err
	}
	if !hasArgs {
		return nodes, nil
	}
	var cols []string
	star := false
	for _, arg := range splitTop(args) {
		arg = strings.TrimSpace(arg)
		switch {
		case arg == "":
		case arg == "*":
			star = true
		case segmentRe.MatchString(arg):
			var err *envelope.Error
			if node.children, err = mergeSegment(node.children, related, arg, depth+1); err != nil {
				return nil, err
			}
		case strings.Contains(arg, "="):
			col, val, _ := strings.Cut(arg, "=")
			if node.filters == nil {
				node.filters = url.Values{}
			}
			if !strings.Contains(val, ".") {
				val = "eq." + val
			}
			node.filters.Add(strings.TrimSpace(col), val)
		default:
			// PHP selects a hidden column and strips it on output, so it is
			// neither an error nor returned.
			if related.HasColumn(arg) && !related.IsHidden(arg) {
				cols = append(cols, arg)
			}
		}
	}
	if !star && len(cols) > 0 {
		node.cols = cols
	} else if star {
		node.cols = nil
	}
	return nodes, nil
}

// parentKey is the column of the parent row a relation reads.
func parentKey(rel schema.Relation) string {
	if rel.Kind == schema.KindBelongsTo {
		return rel.ForeignKey
	}
	return orID(rel.LocalKey)
}

func orID(s string) string {
	if s == "" {
		return "id"
	}
	return s
}

// withKeys adds to cols the parent columns the includes need to find their
// rows, and returns the ones added so they can be dropped after loading.
func withKeys(cols []string, nodes []*includeNode) ([]string, []string) {
	if len(cols) == 0 {
		return cols, nil
	}
	var added []string
	for _, n := range nodes {
		key := parentKey(n.rel)
		if !containsStr(cols, key) {
			cols = append(cols, key)
			added = append(added, key)
		}
	}
	return cols, added
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func keyString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case []byte:
		return string(x)
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprintf("%d", int64(x))
		}
	}
	return fmt.Sprint(v)
}

// attachIncludes loads every include onto rows (raw rows, before Present) and
// then removes the key columns that were only fetched for the match. The
// related rows are tenant scoped, own-records scoped through c.ReadGuard, never
// soft-deleted, and carry no hidden column.
func (s *Service) attachIncludes(ctx context.Context, t *schema.TableSchema, c Caller, rows []map[string]any, nodes []*includeNode, added []string) error {
	if len(nodes) == 0 || len(rows) == 0 {
		return nil
	}
	if err := s.loadNodes(ctx, c, rows, nodes); err != nil {
		return err
	}
	for _, row := range rows {
		for _, col := range added {
			delete(row, col)
		}
	}
	return nil
}

func (s *Service) loadNodes(ctx context.Context, c Caller, rows []map[string]any, nodes []*includeNode) error {
	for _, n := range nodes {
		if err := s.loadNode(ctx, c, rows, n); err != nil {
			return err
		}
	}
	return nil
}

// childKeys are the columns of the related rows the load itself needs.
func childKeys(n *includeNode) []string {
	keys := []string{}
	switch n.rel.Kind {
	case schema.KindBelongsTo:
		keys = append(keys, orID(n.rel.OwnerKey))
	case schema.KindHasOne, schema.KindHasMany:
		keys = append(keys, n.rel.ForeignKey)
	case schema.KindBelongsToMany:
		keys = append(keys, orID(n.rel.OwnerKey))
	}
	for _, child := range n.children {
		keys = append(keys, parentKey(child.rel))
	}
	return keys
}

func (s *Service) loadNode(ctx context.Context, c Caller, rows []map[string]any, n *includeNode) error {
	key := parentKey(n.rel)
	var wanted []any
	seen := map[string]bool{}
	for _, row := range rows {
		v := row[key]
		if v == nil {
			continue
		}
		if k := keyString(v); !seen[k] {
			seen[k] = true
			wanted = append(wanted, v)
		}
	}
	// the relation's own value for a parent with no match
	empty := func() any {
		if n.rel.Kind == schema.KindBelongsTo || n.rel.Kind == schema.KindHasOne {
			return nil
		}
		return []map[string]any{}
	}
	var guardScope *OwnerScope
	if c.ReadGuard != nil {
		var err error
		if guardScope, err = c.ReadGuard(ctx, n.table); err != nil {
			return err
		}
	}
	related, err := s.fetchRelated(ctx, c, n, wanted, guardScope)
	if err != nil {
		return err
	}
	// PHP decorates an embedded row as it does a listed one (an attachment
	// gets its URLs); the keys it adds are copied by shape below.
	if err := s.afterRead(ctx, n.table, c, related.rows); err != nil {
		return err
	}
	// pivot links for belongsToMany: parent key -> related keys
	var links map[string][]string
	if n.rel.Kind == schema.KindBelongsToMany && len(related.rows) > 0 {
		links = related.links
	}

	matchCol := orID(n.rel.OwnerKey)
	if n.rel.Kind == schema.KindHasOne || n.rel.Kind == schema.KindHasMany {
		matchCol = n.rel.ForeignKey
	}
	byMatch := map[string][]map[string]any{}
	for _, r := range related.rows {
		k := keyString(r[matchCol])
		byMatch[k] = append(byMatch[k], r)
	}
	byOwner := map[string]map[string]any{}
	if n.rel.Kind == schema.KindBelongsToMany {
		for _, r := range related.rows {
			byOwner[keyString(r[orID(n.rel.OwnerKey)])] = r
		}
	}

	// nested includes run on the raw related rows, before they are shaped
	if len(n.children) > 0 {
		if err := s.loadNodes(ctx, c, related.rows, n.children); err != nil {
			return err
		}
	}
	shape := func(r map[string]any) map[string]any {
		out := make(map[string]any, len(r))
		for k, v := range r {
			if related.extra[k] {
				continue
			}
			out[k] = v
		}
		return PresentNested(n.table, out)
	}

	for _, row := range rows {
		pk := keyString(row[key])
		var value any = empty()
		switch n.rel.Kind {
		case schema.KindBelongsTo, schema.KindHasOne:
			if matches := byMatch[pk]; len(matches) > 0 && row[key] != nil {
				value = shape(matches[0])
			}
		case schema.KindHasMany:
			list := []map[string]any{}
			if row[key] != nil {
				for _, r := range byMatch[pk] {
					list = append(list, shape(r))
				}
			}
			value = list
		case schema.KindBelongsToMany:
			list := []map[string]any{}
			for _, rk := range links[pk] {
				if r, ok := byOwner[rk]; ok {
					list = append(list, shape(r))
				}
			}
			value = list
		}
		row[n.rel.Name] = value
	}
	return nil
}

type relatedRows struct {
	rows  []map[string]any
	extra map[string]bool // columns fetched only to match
	links map[string][]string
}

// fetchRelated reads the related rows for the parent key values.
func (s *Service) fetchRelated(ctx context.Context, c Caller, n *includeNode, wanted []any, own *OwnerScope) (*relatedRows, error) {
	out := &relatedRows{extra: map[string]bool{}}
	if len(wanted) == 0 {
		return out, nil
	}
	rt := n.table
	want := n.cols
	if want == nil {
		want = visibleColumns(rt)
	}
	fetch := append([]string(nil), want...)
	for _, k := range childKeys(n) {
		if !containsStr(fetch, k) {
			fetch = append(fetch, k)
			out.extra[k] = true
		}
	}

	// the keys to look the related table up by
	matchCol, lookup := "", wanted
	switch n.rel.Kind {
	case schema.KindBelongsTo:
		matchCol = orID(n.rel.OwnerKey)
	case schema.KindHasOne, schema.KindHasMany:
		matchCol = n.rel.ForeignKey
	case schema.KindBelongsToMany:
		matchCol = orID(n.rel.OwnerKey)
		links, relatedKeys, err := s.pivotLinks(ctx, n, wanted)
		if err != nil {
			return nil, err
		}
		out.links = links
		lookup = relatedKeys
	default:
		return out, nil
	}
	if len(lookup) == 0 {
		return out, nil
	}

	q := db.Table(rt.Name())
	ts, terr := s.tenantOnly(rt, c)
	if terr != nil {
		return nil, terr
	}
	if ts.applies {
		q = s.eq(ctx, q, rt.Name(), ts.column, ts.value)
	}
	if own != nil && own.Column != "" && rt.HasColumn(own.Column) {
		q = s.eq(ctx, q, rt.Name(), own.Column, ownerValue(rt, own.Column, own.Owner))
	}
	if rt.HasSoftDeletes() {
		q = q.WhereNull(rt.Name() + ".deleted_at")
	}
	bound := make([]any, 0, len(lookup))
	for _, v := range lookup {
		if b, ok := s.bind(ctx, rt.Name(), matchCol, v); ok {
			bound = append(bound, b)
		}
	}
	if len(bound) == 0 {
		return out, nil
	}
	q = q.WhereIn(rt.Name()+"."+matchCol, bound)
	if len(n.filters) > 0 {
		spec, perr := query.ParseRequest(n.filters, rt)
		if perr != nil {
			return nil, perr
		}
		spec.Select, spec.SortColumn = nil, ""
		opts := []query.ApplyOption{query.WithColumnTypes(s.typeLookup())}
		if ts.applies {
			opts = append(opts, query.WithTenant(c.TenantID))
		}
		var aerr *envelope.Error
		if q, aerr = query.Apply(ctx, q, spec, rt, opts...); aerr != nil {
			return nil, aerr
		}
	}
	q = q.Select(qualified(rt, fetch)...).OrderBy(rt.Name() + "." + rt.Key())
	rows, err := query.FetchRows(query.WithRowTypes(ctx, s.pgTypes(ctx, rt.Name())), q)
	if err != nil {
		return nil, err
	}
	out.rows = rows
	return out, nil
}

// pivotLinks reads the pivot rows of the parents: parent key -> related keys.
func (s *Service) pivotLinks(ctx context.Context, n *includeNode, parents []any) (map[string][]string, []any, error) {
	rel := n.rel
	bound := make([]any, 0, len(parents))
	for _, v := range parents {
		if b, ok := s.bind(ctx, rel.Pivot, rel.ForeignPivotKey, v); ok {
			bound = append(bound, b)
		}
	}
	links := map[string][]string{}
	if len(bound) == 0 {
		return links, nil, nil
	}
	q := db.Table(rel.Pivot).WhereIn(rel.Pivot+"."+rel.ForeignPivotKey, bound).
		Select(rel.Pivot+"."+rel.ForeignPivotKey, rel.Pivot+"."+rel.RelatedPivotKey)
	rows, err := query.FetchRows(query.WithRowTypes(ctx, s.pgTypes(ctx, rel.Pivot)), q)
	if err != nil {
		return nil, nil, err
	}
	var relatedKeys []any
	seen := map[string]bool{}
	for _, r := range rows {
		pk, rk := keyString(r[rel.ForeignPivotKey]), keyString(r[rel.RelatedPivotKey])
		links[pk] = append(links[pk], rk)
		if !seen[rk] && r[rel.RelatedPivotKey] != nil {
			seen[rk] = true
			relatedKeys = append(relatedKeys, r[rel.RelatedPivotKey])
		}
	}
	return links, relatedKeys, nil
}
