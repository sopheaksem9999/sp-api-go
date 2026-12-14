package crud

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/str"

	"github.com/sopheaksem9999/sp-api-go/events"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// createAuditColumns keep their author when an upsert updates an existing row.
var createAuditColumns = []string{"created_by", "created_by_id"}

// Upsert serves POST /{table}/upsert?match_on=a,b. payload is one object or a
// list of objects; the result is `{id, payload}` for an object and a list of
// them for a list, all written in one transaction. The match columns must be
// covered by a unique index.
func (s *Service) Upsert(ctx context.Context, t *schema.TableSchema, c Caller, matchOn []string, payload any) (any, error) {
	ts, terr := s.tenantFor(t, c)
	if terr != nil {
		return nil, terr
	}
	if len(matchOn) == 0 {
		return nil, bad(http.StatusUnprocessableEntity, "match_on query parameter is required")
	}
	for _, col := range matchOn {
		if !t.HasColumn(col) {
			return nil, bad(http.StatusUnprocessableEntity, "Unknown match_on column: "+col)
		}
	}
	var list []map[string]any
	single := false
	switch v := payload.(type) {
	case map[string]any:
		list, single = []map[string]any{v}, true
	case []any:
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, bad(http.StatusUnprocessableEntity, "Upsert payload must be a JSON object or a list of objects")
			}
			list = append(list, m)
		}
	default:
		return nil, bad(http.StatusUnprocessableEntity, "Upsert payload must be a JSON object or a list of objects")
	}
	if len(list) == 0 {
		return nil, bad(http.StatusUnprocessableEntity, "Upsert payload is empty")
	}

	match := slices.Clone(matchOn)
	if ts.applies && !slices.Contains(match, ts.column) {
		match = append([]string{ts.column}, match...)
	}

	batch := make([]*prepared, len(list))
	for i, item := range list {
		for _, col := range matchOn {
			if _, ok := item[col]; !ok {
				return nil, bad(http.StatusUnprocessableEntity, "Missing required matching column: "+col)
			}
		}
		p, perr := prepare(t, item, actUpsert, ts)
		if perr != nil {
			return nil, perr
		}
		s.stamp(ctx, t, c, ts, p.values, actUpsert)
		for _, col := range match {
			if v, ok := p.values[col]; !ok || v == nil {
				return nil, bad(http.StatusUnprocessableEntity, "Missing required matching column: "+col)
			}
		}
		if v, has := p.values[t.Key()]; !has || v == nil {
			switch t.KeyType() {
			case schema.IDUUID:
				p.values[t.Key()] = str.UUID()
			case schema.IDString:
				return nil, bad(http.StatusUnprocessableEntity, "The "+t.Key()+" field is required.")
			default:
				delete(p.values, t.Key())
			}
		}
		batch[i] = p
	}

	// The own-records filter cannot ride on ON CONFLICT: it is enforced by probing
	// the keys first, and lifted for the statements that follow (the row written
	// may carry another owner).
	guard := ts
	ts.ownColumn = ""
	results := make([]map[string]any, 0, len(list))
	err := s.Transaction(ctx, c, func(ctx context.Context) error {
		if guard.ownColumn != "" {
			if err := s.assertNoForeignMatches(ctx, t, guard, matchOn, batch); err != nil {
				return err
			}
		}
		for _, p := range batch {
			if err := s.upsertOne(ctx, t, ts, match, p.values); err != nil {
				return err
			}
			id, err := s.matchedKey(ctx, t, ts, match, p.values)
			if err != nil {
				return err
			}
			results = append(results, map[string]any{"id": id, "payload": upsertPayload(t, p.values)})
		}
		keys := make([]map[string]any, len(batch))
		for i, p := range batch {
			keys[i] = map[string]any{}
			for _, col := range matchOn {
				if !t.IsHidden(col) {
					keys[i][col] = p.values[col]
				}
			}
		}
		return s.emit(ctx, t, c, events.Upserted, map[string]any{"count": len(batch), "match_on": matchOn, "keys": keys}, nil, false)
	})
	if err != nil {
		return nil, classify(err)
	}
	if single {
		return results[0], nil
	}
	return results, nil
}

func (s *Service) upsertOne(ctx context.Context, t *schema.TableSchema, ts tenantScope, match []string, values map[string]any) error {
	excluded := append(slices.Clone(match), t.Key(), "id", "created_at", "deleted_at")
	excluded = append(excluded, createAuditColumns...)
	var columns []string
	for col := range values {
		if !slices.Contains(excluded, col) {
			columns = append(columns, col)
		}
	}
	if len(columns) == 0 {
		if _, ok := values["updated_at"]; ok {
			columns = []string{"updated_at"}
		}
	}
	sort.Strings(columns)
	set := db.Values{}
	for _, col := range columns {
		set[col] = db.Excluded(col)
	}
	if v := t.Version(); v != "" {
		d := db.From(ctx).Dialect()
		set[v] = db.Raw("coalesce(" + d.Quote(t.Name()) + "." + d.Quote(v) + ", 0) + 1")
	}
	_, err := db.Table(t.Name()).UpsertSet(ctx, []db.Values{s.typed(ctx, t.Name(), values)}, match, set)
	return err
}

// matchedKey finds the primary key of the row the upsert wrote.
func (s *Service) matchedKey(ctx context.Context, t *schema.TableSchema, ts tenantScope, match []string, values map[string]any) (any, error) {
	if v, ok := values[t.Key()]; ok && v != nil && !s.keyMayDiffer(match, t) {
		return v, nil
	}
	q := s.table(ctx, t, ts)
	for _, col := range match {
		q = s.eq(ctx, q, t.Name(), col, values[col])
	}
	rows, err := fetchRows(ctx, q.Select(t.Name()+"."+t.Key()).Limit(1))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, notFound()
	}
	return rows[0][t.Key()], nil
}

// keyMayDiffer is true when the supplied key is not authoritative: an existing
// row matched on other columns keeps its own key.
func (s *Service) keyMayDiffer(match []string, t *schema.TableSchema) bool {
	return !slices.Contains(match, t.Key())
}

// upsertPayload is what was written, as the client would read it back.
func upsertPayload(t *schema.TableSchema, values map[string]any) map[string]any {
	out := make(map[string]any, len(values))
	for k, v := range values {
		if ts, ok := v.(time.Time); ok {
			v = ts.Format("2006-01-02 15:04:05")
		}
		out[k] = v
	}
	return SanitizeRecord(t, out)
}

// SplitMatchOn splits the `match_on` query value.
func SplitMatchOn(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
