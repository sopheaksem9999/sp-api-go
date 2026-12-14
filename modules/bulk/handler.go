// Package bulk runs batches of writes: every batch is one transaction, so one
// failing item undoes the whole batch. The HTTP layer (package handlers) reads
// the body and renders the result; this package owns the rules.
package bulk

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Op is a bulk operation.
type Op string

const (
	Create Op = "create"
	Update Op = "update"
	Delete Op = "delete"
	Upsert Op = "upsert"
)

// Service runs bulk batches on the record service.
type Service struct {
	Records *crud.Service
	Max     int // SP_API_BULK_MAX
}

// Result is the `data` and `meta` of the success envelope.
type Result struct {
	Data any
	Meta map[string]any
}

func fieldError(message string, fields map[string][]string) *envelope.Error {
	return envelope.ValidationError(message, fields)
}

func itemsError(message string) *envelope.Error {
	return fieldError("Validation failed", map[string][]string{"items": {message}})
}

// envelopeKeys are the keys that wrap the item list (PHP BULK_ENVELOPE_KEYS).
var (
	envelopeKeys       = []string{"data", "items"}
	deleteEnvelopeKeys = []string{"ids", "data", "items"}
)

// unwrap takes the list out of `{"data": [...]}` (or `items`, and `ids` for
// delete) when that key is the payload's only one and the table has no column
// of that name; a table with a real `data` column owns the key.
func unwrap(payload any, t *schema.TableSchema, keys []string) any {
	m, ok := payload.(map[string]any)
	if !ok || len(m) != 1 {
		return payload
	}
	for _, key := range keys {
		v, has := m[key]
		if !has || t.HasColumn(key) {
			continue
		}
		if list, isList := v.([]any); isList {
			return list
		}
	}
	return payload
}

// listOf is PHP's "one object means one item": a list stays, a non-empty object
// becomes a one-item list, anything else is no items.
func listOf(payload any) []any {
	switch v := payload.(type) {
	case []any:
		return v
	case map[string]any:
		if len(v) > 0 {
			return []any{v}
		}
	case nil:
		return nil
	default:
		return []any{v}
	}
	return nil
}

// items parses a typed route's payload: 1..Max items.
func (s *Service) items(t *schema.TableSchema, payload any, keys []string) ([]any, *envelope.Error) {
	list := listOf(unwrap(payload, t, keys))
	switch {
	case len(list) == 0:
		return nil, itemsError("Payload must be an array")
	case len(list) > s.Max:
		return nil, itemsError(fmt.Sprintf("Maximum %d items allowed", s.Max))
	}
	return list, nil
}

// objects requires every item to be an object.
func objects(list []any) ([]map[string]any, *envelope.Error) {
	out := make([]map[string]any, len(list))
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fieldError("Validation failed", map[string][]string{fmt.Sprintf("items.%d", i): {"Each item must be an object"}})
		}
		out[i] = m
	}
	return out, nil
}

func present(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	}
	return true
}

func idString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func without(m map[string]any, keys ...string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if !slices.Contains(keys, k) {
			out[k] = v
		}
	}
	return out
}

// atItem attaches the item index to a failure: field errors move under
// `items.N.<field>`, so the client can tell which item broke the batch.
func atItem(err error, index int) error {
	var env *envelope.Error
	if !errors.As(err, &env) || env.Status != http.StatusUnprocessableEntity || len(env.Errors) == 0 {
		return err
	}
	out := *env
	out.Errors = make(map[string]any, len(env.Errors))
	for k, v := range env.Errors {
		if k == "current_record" {
			out.Errors[k] = v
			continue
		}
		out.Errors[fmt.Sprintf("items.%d.%s", index, k)] = v
	}
	return &out
}

func isNotFound(err error) bool {
	var env *envelope.Error
	return errors.As(err, &env) && env.Status == http.StatusNotFound
}

// Typed runs `bulk/create`, `bulk/update`, `bulk/delete` or `bulk/upsert`.
// matchOn is the upsert's `match_on` query value.
func (s *Service) Typed(ctx context.Context, t *schema.TableSchema, c crud.Caller, op Op, payload any, query url.Values) (*Result, error) {
	switch op {
	case Create:
		return s.create(ctx, t, c, payload)
	case Update:
		return s.update(ctx, t, c, payload)
	case Delete:
		return s.delete(ctx, t, c, payload)
	case Upsert:
		return s.upsert(ctx, t, c, payload, query)
	}
	return nil, envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, "Resource not found")
}

// Prepare is the validation a typed create, update or delete does before it
// opens its transaction (PHP validates, then either dispatches the async job or
// writes). It returns the items to queue; a delete yields `{pk: id}` objects.
func (s *Service) Prepare(t *schema.TableSchema, op Op, payload any) ([]any, *envelope.Error) {
	switch op {
	case Create:
		list, verr := s.items(t, payload, envelopeKeys)
		if verr != nil {
			return nil, verr
		}
		_, verr = objects(list)
		return list, verr
	case Update:
		list, verr := s.items(t, payload, envelopeKeys)
		if verr != nil {
			return nil, verr
		}
		rows, verr := objects(list)
		if verr != nil {
			return nil, verr
		}
		return list, requirePrimaryKeys(t, rows)
	case Delete:
		list, verr := s.items(t, payload, deleteEnvelopeKeys)
		if verr != nil {
			return nil, verr
		}
		ids, verr := deleteIDs(t, list)
		if verr != nil {
			return nil, verr
		}
		out := make([]any, len(ids))
		for i, id := range ids {
			out[i] = map[string]any{t.Key(): id}
		}
		return out, nil
	}
	return nil, envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, "Resource not found")
}

func requirePrimaryKeys(t *schema.TableSchema, rows []map[string]any) *envelope.Error {
	pk := t.Key()
	for i, row := range rows {
		if !present(row[pk]) {
			return fieldError("Validation failed", map[string][]string{
				fmt.Sprintf("items.%d.%s", i, pk): {fmt.Sprintf("Primary key (%s) is required for update operation", pk)}})
		}
	}
	return nil
}

// deleteIDs reads the ids of a bulk delete, first occurrence wins.
func deleteIDs(t *schema.TableSchema, list []any) ([]any, *envelope.Error) {
	pk := t.Key()
	var ids []any
	seen := map[string]bool{}
	for i, item := range list {
		var id any = item
		if m, ok := item.(map[string]any); ok {
			if !present(m[pk]) {
				return nil, fieldError("Validation failed", map[string][]string{
					fmt.Sprintf("items.%d.%s", i, pk): {fmt.Sprintf("Primary key (%s) is required for delete operation", pk)}})
			}
			id = m[pk]
		} else if !present(item) {
			return nil, fieldError("Validation failed", map[string][]string{fmt.Sprintf("items.%d", i): {"ID value cannot be empty"}})
		}
		if key := idString(id); !seen[key] {
			seen[key] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (s *Service) create(ctx context.Context, t *schema.TableSchema, c crud.Caller, payload any) (*Result, error) {
	list, verr := s.items(t, payload, envelopeKeys)
	if verr != nil {
		return nil, verr
	}
	rows, verr := objects(list)
	if verr != nil {
		return nil, verr
	}
	pk := t.Key()
	out := make([]map[string]any, 0, len(rows))
	err := db.Transaction(ctx, func(ctx context.Context) error {
		for i, row := range rows {
			if present(row[pk]) {
				return fieldError("Validation failed", map[string][]string{
					fmt.Sprintf("items.%d.%s", i, pk): {"Primary key should not be provided for create operation"}})
			}
			created, err := s.Records.Create(ctx, t, c, row)
			if err != nil {
				return atItem(err, i)
			}
			out = append(out, created)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &Result{Data: out, Meta: map[string]any{"affected": len(out)}}, nil
}

func (s *Service) update(ctx context.Context, t *schema.TableSchema, c crud.Caller, payload any) (*Result, error) {
	list, verr := s.items(t, payload, envelopeKeys)
	if verr != nil {
		return nil, verr
	}
	rows, verr := objects(list)
	if verr != nil {
		return nil, verr
	}
	if verr := requirePrimaryKeys(t, rows); verr != nil {
		return nil, verr
	}
	pk := t.Key()
	out := make([]map[string]any, 0, len(rows))
	err := db.Transaction(ctx, func(ctx context.Context) error {
		for i, row := range rows {
			fields := without(row, pk)
			if len(fields) == 0 {
				return fieldError("Validation failed", map[string][]string{
					fmt.Sprintf("items.%d", i): {"At least one field besides the primary key must be provided for update"}})
			}
			// expected_version stays in the item: the record service checks it,
			// so a stale item is 409 and undoes the batch. There is no If-Match
			// on a batch item.
			updated, err := s.Records.Update(ctx, t, c, idString(row[pk]), fields, "")
			if err != nil {
				if isNotFound(err) {
					return fieldError("Validation failed", map[string][]string{
						fmt.Sprintf("items.%d.%s", i, pk): {fmt.Sprintf("Record with %s '%s' not found or no changes detected", pk, idString(row[pk]))}})
				}
				return atItem(err, i)
			}
			out = append(out, updated)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &Result{Data: out, Meta: map[string]any{"affected": len(out)}}, nil
}

func (s *Service) delete(ctx context.Context, t *schema.TableSchema, c crud.Caller, payload any) (*Result, error) {
	list, verr := s.items(t, payload, deleteEnvelopeKeys)
	if verr != nil {
		return nil, verr
	}
	ids, verr := deleteIDs(t, list)
	if verr != nil {
		return nil, verr
	}
	pk := t.Key()
	deleted := make([]map[string]any, 0, len(ids))
	err := db.Transaction(ctx, func(ctx context.Context) error {
		for _, id := range ids {
			n, err := s.Records.Delete(ctx, t, c, idString(id))
			switch {
			case err != nil && isNotFound(err):
				continue // PHP: an absent row is not counted, not an error
			case err != nil:
				return err
			case n > 0:
				deleted = append(deleted, map[string]any{pk: id})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &Result{Data: deleted, Meta: map[string]any{"affected": len(deleted)}}, nil
}

func (s *Service) upsert(ctx context.Context, t *schema.TableSchema, c crud.Caller, payload any, query url.Values) (*Result, error) {
	matchOn := crud.SplitMatchOn(query.Get("match_on"))
	if len(matchOn) == 0 {
		return nil, fieldError("match_on query parameter is required", nil)
	}
	list, verr := s.items(t, payload, envelopeKeys)
	if verr != nil {
		if len(listOf(unwrap(payload, t, envelopeKeys))) > s.Max {
			return nil, fieldError("Bulk limit exceeded", nil)
		}
		return nil, verr
	}
	rows, verr := objects(list)
	if verr != nil {
		return nil, verr
	}
	for i, row := range rows {
		for _, col := range matchOn {
			if _, ok := row[col]; !ok {
				return nil, fieldError(fmt.Sprintf("Item at index %d missing required matching column: %s", i, col), nil)
			}
		}
	}
	batch := make([]any, len(rows))
	for i, row := range rows {
		batch[i] = row
	}
	if _, err := s.Records.Upsert(ctx, t, c, matchOn, batch); err != nil {
		return nil, err
	}
	return &Result{Data: map[string]any{"count": len(rows)}, Meta: map[string]any{}}, nil
}

// MixedTooLarge is the 413 of the mixed route.
func MixedTooLarge(max int) *envelope.Error {
	return envelope.NewError(http.StatusRequestEntityTooLarge, envelope.GeneralError, fmt.Sprintf("Batch too large, max %d", max))
}

// Mixed runs `POST /{table}/bulk`: each item names its operation with
// `operation`, or it is inferred (no primary key: create; a key and fields:
// update; a key alone: delete). The response lists the created, then the
// updated, then the upserted rows; deletes are done but neither listed nor
// counted, and an update or delete of an absent row is skipped (PHP).
func (s *Service) Mixed(ctx context.Context, t *schema.TableSchema, c crud.Caller, payload any, query url.Values) (*Result, error) {
	var list []any
	if m, ok := payload.(map[string]any); ok {
		if v, isList := m["items"].([]any); isList {
			list = v
		} else if v, isList := m["data"].([]any); isList && !t.HasColumn("data") {
			list = v
		}
	}
	if list == nil {
		list = listOf(payload)
	}
	if len(list) == 0 {
		return nil, fieldError("Data array required", nil)
	}
	if len(list) > s.Max {
		return nil, MixedTooLarge(s.Max)
	}
	rows, verr := objects(list)
	if verr != nil {
		return nil, verr
	}
	pk := t.Key()
	matchOn := crud.SplitMatchOn(query.Get("match_on"))

	var created, updated, upserted []map[string]any
	err := db.Transaction(ctx, func(ctx context.Context) error {
		for i, row := range rows {
			op, _ := row["operation"].(string)
			if op == "" {
				switch hasFields := len(without(row, pk)) > 0; {
				case !present(row[pk]):
					op = string(Create)
				case hasFields:
					op = string(Update)
				default:
					op = string(Delete)
				}
			}
			item := without(row, "operation")
			switch Op(strings.ToLower(op)) {
			case Create:
				out, err := s.Records.Create(ctx, t, c, item)
				if err != nil {
					return atItem(err, i)
				}
				created = append(created, out)
			case Update:
				if !present(item[pk]) {
					return fieldError("Primary key required for update", nil)
				}
				out, err := s.Records.Update(ctx, t, c, idString(item[pk]), without(item, pk), "")
				switch {
				case err != nil && isNotFound(err):
				case err != nil:
					return atItem(err, i)
				default:
					updated = append(updated, out)
				}
			case Delete:
				if !present(item[pk]) {
					return fieldError("Primary key required for delete", nil)
				}
				if _, err := s.Records.Delete(ctx, t, c, idString(item[pk])); err != nil && !isNotFound(err) {
					return err
				}
			case Upsert:
				res, err := s.Records.Upsert(ctx, t, c, matchOn, item)
				if err != nil {
					return atItem(err, i)
				}
				one, _ := res.(map[string]any)
				row, err := s.Records.Show(ctx, t, c, idString(one["id"]), nil)
				if err != nil {
					return err
				}
				upserted = append(upserted, row)
			default:
				return fieldError("Validation failed", map[string][]string{
					fmt.Sprintf("items.%d.operation", i): {"Unknown operation '" + op + "'"}})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	data := make([]map[string]any, 0, len(created)+len(updated)+len(upserted))
	data = append(append(append(data, created...), updated...), upserted...)
	return &Result{Data: data, Meta: map[string]any{"affected": len(data)}}, nil
}

// Allowed reports whether a table takes bulk writes.
func Allowed(t *schema.TableSchema) bool { return t.AllowsBulk() }
