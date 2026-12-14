package crud

import (
	"context"
	"fmt"
	"net/http"
	"sort"

	"go.laravel.com/date"
	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// writeNested applies the relation keys of a payload inside the parent's
// transaction, so a failure anywhere rolls back the parent too. hasMany and
// hasOne children are created, updated or removed (`_delete` / `_destroy`);
// belongsToMany links and unlinks existing rows by id; belongsTo keys are
// ignored (a GET -> PUT round trip echoes them).
func (s *Service) writeNested(ctx context.Context, t *schema.TableSchema, c Caller, ts tenantScope, parentKey any, nested map[string]any) error {
	names := make([]string, 0, len(nested))
	for name, value := range nested {
		if value != nil {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		target, rel, ok := t.Related(name)
		if !ok {
			return bad(http.StatusUnprocessableEntity, fmt.Sprintf(
				"Relationship '%s' on table '%s' cannot be written: its table is not registered.", name, t.Name()))
		}
		var err error
		switch rel.Kind {
		case schema.KindHasMany, schema.KindHasOne:
			err = s.writeChildren(ctx, t, target, rel, c, parentKey, nested[name])
		case schema.KindBelongsToMany:
			err = s.writeLinks(ctx, t, target, rel, c, parentKey, nested[name])
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// items reads a relation value: a list, or a single object. Scalars and null
// carry nothing to write.
func items(value any) []any {
	switch v := value.(type) {
	case []any:
		return v
	case map[string]any:
		return []any{v}
	}
	return nil
}

// parentValue is the parent's value of the column the relation hangs on.
func (s *Service) parentValue(ctx context.Context, t *schema.TableSchema, ts tenantScope, parentKey any, column string) (any, error) {
	if column == "" || column == t.Key() {
		return parentKey, nil
	}
	rows, err := s.fetchOne(ctx, s.eq(ctx, s.table(ctx, t, ts), t.Name(), t.Key(), parentKey).Select(t.Name()+"."+column))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, notFound()
	}
	return rows[0][column], nil
}

func (s *Service) fetchOne(ctx context.Context, q *db.Query) ([]map[string]any, error) {
	return fetchRows(ctx, q.Limit(1))
}

func truthy(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return isTrue(b)
	}
	if n, ok := boolean(v); ok {
		return n
	}
	return false
}

func (s *Service) writeChildren(ctx context.Context, t, target *schema.TableSchema, rel schema.Relation, c Caller, parentKey any, value any) error {
	parent, err := s.parentValue(ctx, t, tenantScope{}, parentKey, rel.LocalKey)
	if err != nil {
		return err
	}
	cts, terr := s.tenantFor(target, c)
	if terr != nil {
		return terr
	}
	cts = s.childOwnScope(ctx, target, c, cts)
	pk := target.Key()
	for _, raw := range items(value) {
		item, isObject := raw.(map[string]any)
		if !isObject {
			return bad(http.StatusUnprocessableEntity, fmt.Sprintf(
				"Relationship '%s' on table '%s' expects objects, got scalar %v. Send {\"%s\": ...} to update a child or {...fields} to create one.",
				rel.Name, t.Name(), raw, pk))
		}
		scoped := func(key any) *db.Query {
			return s.eq(ctx, s.eq(ctx, s.table(ctx, target, cts), target.Name(), pk, key), target.Name(), rel.ForeignKey, parent)
		}
		idRaw, hasPK := item[pk]
		hasPK = hasPK && idRaw != nil
		var childKey any
		if hasPK {
			var ok bool
			if childKey, ok = keyOf(target, fmt.Sprint(idRaw)); !ok {
				return relatedNotFound(rel, t, idRaw)
			}
		}

		if truthy(item["_delete"]) || truthy(item["_destroy"]) {
			if !hasPK {
				return bad(http.StatusUnprocessableEntity, fmt.Sprintf(
					"Cannot delete item in relationship '%s' for table '%s': '_delete' requires the related '%s' primary key.", rel.Name, t.Name(), pk))
			}
			q := scoped(childKey)
			if target.HasSoftDeletes() {
				_, err = q.Update(ctx, s.typed(ctx, target.Name(), map[string]any{"deleted_at": date.Now(ctx).UTC()}))
			} else {
				_, err = q.Delete(ctx)
			}
			if err != nil {
				return err
			}
			continue
		}

		known := map[string]any{}
		for key, v := range item {
			if target.HasColumn(key) {
				known[key] = v
			}
		}
		act := actCreate
		if hasPK {
			act = actUpdate
			delete(known, pk)
		}
		p, perr := prepare(target, known, act, cts)
		if perr != nil {
			return perr
		}
		s.stamp(ctx, target, c, cts, p.values, act)
		p.values[rel.ForeignKey] = parent

		if hasPK {
			found, err := s.fetchOne(ctx, scoped(childKey).Select(target.Name()+"."+pk))
			if err != nil {
				return err
			}
			if len(found) == 0 {
				return relatedNotFound(rel, t, idRaw)
			}
			if _, err := scoped(childKey).Update(ctx, s.typed(ctx, target.Name(), p.values)); err != nil {
				return err
			}
			continue
		}
		if rerr := requireOnCreate(target, p.values); rerr != nil {
			return rerr
		}
		if _, err := s.insert(ctx, target, p.values); err != nil {
			return err
		}
	}
	return nil
}

// childOwnScope narrows a child table's row scope by the caller's own-records
// restriction on it, as PHP's nested writes do (OwnRecordsScope on the child). A
// guard that refuses the table adds nothing: the write's own permission check
// already ran on the parent, and PHP only scopes here. Any other guard failure
// matches no row.
func (s *Service) childOwnScope(ctx context.Context, target *schema.TableSchema, c Caller, ts tenantScope) tenantScope {
	if c.ReadGuard == nil || ts.ownColumn != "" {
		return ts
	}
	col, val, deny := s.relatedScope(ctx, c)(target)
	switch {
	case deny:
		// a column that never matches
		ts.ownColumn, ts.ownValue = target.Key(), nil
	case col != "":
		ts.ownColumn, ts.ownValue = col, val
	}
	return ts
}

func relatedNotFound(rel schema.Relation, t *schema.TableSchema, id any) *envelope.Error {
	return bad(http.StatusUnprocessableEntity, fmt.Sprintf(
		"Related record '%v' not found for relationship '%s' on table '%s'.", id, rel.Name, t.Name()))
}

func (s *Service) writeLinks(ctx context.Context, t, target *schema.TableSchema, rel schema.Relation, c Caller, parentKey any, value any) error {
	parent, err := s.parentValue(ctx, t, tenantScope{}, parentKey, rel.LocalKey)
	if err != nil {
		return err
	}
	cts, terr := s.tenantFor(target, c)
	if terr != nil {
		return terr
	}
	cts = s.childOwnScope(ctx, target, c, cts)
	owner := rel.OwnerKey
	if owner == "" {
		owner = target.Key()
	}
	ownerCol, _ := target.ColumnDef(owner)
	for _, raw := range items(value) {
		var idRaw any
		remove := false
		switch v := raw.(type) {
		case map[string]any:
			idRaw = v[owner]
			if idRaw == nil && owner != target.Key() {
				idRaw = v[target.Key()]
			}
			remove = truthy(v["_delete"]) || truthy(v["_destroy"])
			for key := range v {
				if key != owner && key != target.Key() && key != "_delete" && key != "_destroy" {
					return bad(http.StatusUnprocessableEntity, fmt.Sprintf(
						"Relationship '%s' on table '%s' only links existing records by id; create or update '%s' records through their own endpoint.",
						rel.Name, t.Name(), target.Name()))
				}
			}
		default:
			idRaw = raw
		}
		if idRaw == nil || idRaw == "" {
			return bad(http.StatusUnprocessableEntity, fmt.Sprintf(
				"Relationship '%s' on table '%s' got an empty value; send a record id or an object.", rel.Name, t.Name()))
		}
		id, problem := bindValue(ownerCol, idRaw)
		if problem != "" {
			return relatedNotFound(rel, t, idRaw)
		}
		pivot := func() *db.Query {
			return s.eq(ctx, s.eq(ctx, db.Table(rel.Pivot), rel.Pivot, rel.ForeignPivotKey, parent), rel.Pivot, rel.RelatedPivotKey, id)
		}
		if remove {
			if _, err := pivot().Delete(ctx); err != nil {
				return err
			}
			continue
		}
		visible, err := s.fetchOne(ctx, withTrashed(target, s.eq(ctx, s.table(ctx, target, cts), target.Name(), owner, id), trashedNone).Select(target.Name()+"."+owner))
		if err != nil {
			return err
		}
		if len(visible) == 0 {
			return relatedNotFound(rel, t, idRaw)
		}
		linked, err := s.fetchOne(ctx, pivot().Select(rel.Pivot+"."+rel.ForeignPivotKey))
		if err != nil {
			return err
		}
		if len(linked) > 0 {
			continue
		}
		if err := db.Table(rel.Pivot).Insert(ctx, s.typed(ctx, rel.Pivot, map[string]any{rel.ForeignPivotKey: parent, rel.RelatedPivotKey: id})); err != nil {
			return err
		}
	}
	return nil
}
