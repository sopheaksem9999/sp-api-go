// Package crud is the record service: list, read and every write, on the
// framework's db.Table builder. Every write runs in db.Transaction and reads its
// result back inside the same transaction.
package crud

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/str"

	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/events"
	"github.com/sopheaksem9999/sp-api-go/query"
	"github.com/sopheaksem9999/sp-api-go/schema"
	"github.com/sopheaksem9999/sp-api-go/triggers"
)

// Service reads and writes the tables of a registry.
type Service struct {
	tables        *schema.TableRegistry
	query         query.Options
	tenantEnabled bool
	types         typeCache
	triggers      *triggers.Registry
	readHooks     map[string]ReadHook
}

// ReadHook decorates the rows a list, a show or an include returns for one
// table (PHP afterRead trigger). It runs on the rows of one request at once and
// edits them in place; its error fails the read.
type ReadHook func(ctx context.Context, c Caller, rows []map[string]any) error

// WithReadHook sets the read hook of a table. Call it while the package starts;
// the service is read-only afterwards.
func (s *Service) WithReadHook(table string, h ReadHook) *Service {
	if s.readHooks == nil {
		s.readHooks = map[string]ReadHook{}
	}
	s.readHooks[table] = h
	return s
}

func (s *Service) afterRead(ctx context.Context, t *schema.TableSchema, c Caller, rows []map[string]any) error {
	if h := s.readHooks[t.Name()]; h != nil && len(rows) > 0 {
		return h(ctx, c, rows)
	}
	return nil
}

// NewService builds the record service. tenantEnabled is SP_ENABLE_TENANT_ID.
func NewService(tables *schema.TableRegistry, opts query.Options, tenantEnabled bool) *Service {
	return &Service{tables: tables, query: opts, tenantEnabled: tenantEnabled}
}

// WithTriggers sets the triggers the writes run. Call it while the package
// starts; the service is read-only afterwards.
func (s *Service) WithTriggers(r *triggers.Registry) *Service {
	s.triggers = r
	return s
}

// TenantScoped reports whether reads of t are scoped to the request's tenant
// (tenancy is on and the table has a tenant column).
func (s *Service) TenantScoped(t *schema.TableSchema) bool {
	return s.tenantEnabled && t.Tenant() != ""
}

// Tables is the registry the service serves.
func (s *Service) Tables() *schema.TableRegistry { return s.tables }

// ListLimit is the maximum number of rows returned by a limit-only read.
func (s *Service) ListLimit() int { return s.query.LimitMax }

// Caller is who is acting: the tenant from the request and the authenticated
// principal (empty when anonymous).
type Caller struct {
	TenantID string
	ActorID  string
	// Own restricts the caller to the rows they own on one table (own-records
	// scoping). The HTTP layer sets it for a viewOwn holder; host code calling the
	// service directly leaves it nil and is trusted.
	Own *OwnerScope
	// ReadGuard authorizes and scopes the related tables a `with=` include reads.
	// Nil is trusted (host code).
	ReadGuard ReadGuard
}

// OwnerScope is an own-records restriction: on Table, only rows whose Column
// equals Owner are reachable (read, update, delete, restore).
type OwnerScope struct {
	Table  string
	Column string
	Owner  string
}

// DefaultOwnerColumns are the owner column candidates after the table's own
// (PHP `record.own_records_owner_columns`).
var DefaultOwnerColumns = []string{"created_by_id", "created_by"}

// OwnerColumn resolves the column own-records scoping filters on: the table's
// explicit owner column, then the first of fallbacks the table declares. ""
// means the table has none and scoping is skipped (PHP).
func OwnerColumn(t *schema.TableSchema, fallbacks []string) string {
	for _, c := range append([]string{t.Owner()}, fallbacks...) {
		if c != "" && t.HasColumn(c) {
			return c
		}
	}
	return ""
}

// WithActor records the authenticated principal's id on ctx; the HTTP layer
// reads it back with ActorFrom to stamp userstamps. It is access.WithActor, the
// id the default principal source reads.
func WithActor(ctx context.Context, id string) context.Context { return access.WithActor(ctx, id) }

// ActorFrom returns the principal id set by WithActor, or "".
func ActorFrom(ctx context.Context) string { return access.ActorFrom(ctx) }

// ListResult is one page of a list request.
type ListResult struct {
	Rows    []map[string]any
	Meta    map[string]any
	Headers map[string]string
}

type trashed int

const (
	trashedNone trashed = iota
	trashedWith
	trashedOnly
)

func trashedFrom(values url.Values) trashed {
	switch {
	case isTrue(values.Get("only_trashed")):
		return trashedOnly
	case isTrue(values.Get("with_trashed")):
		return trashedWith
	}
	return trashedNone
}

func isTrue(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

type tenantScope struct {
	applies bool
	column  string
	value   any
	// ownColumn / ownValue are the own-records filter (empty: none).
	ownColumn string
	ownValue  any
}

// tenantFor resolves the row scope of a table: the tenant filter, which applies
// when tenancy is enabled and the table has a tenant column, and the caller's
// own-records filter.
func (s *Service) tenantFor(t *schema.TableSchema, c Caller) (tenantScope, *envelope.Error) {
	ts, err := s.tenantOnly(t, c)
	if err != nil {
		return tenantScope{}, err
	}
	if c.Own != nil && c.Own.Table == t.Name() && c.Own.Column != "" && t.HasColumn(c.Own.Column) {
		ts.ownColumn, ts.ownValue = c.Own.Column, ownerValue(t, c.Own.Column, c.Own.Owner)
	}
	return ts, nil
}

func ownerValue(t *schema.TableSchema, column, owner string) any {
	if col, ok := t.ColumnDef(column); ok && col.Type == schema.TypeNumber {
		if n, err := strconv.ParseInt(owner, 10, 64); err == nil {
			return n
		}
	}
	return owner
}

func (s *Service) tenantOnly(t *schema.TableSchema, c Caller) (tenantScope, *envelope.Error) {
	if !s.tenantEnabled || t.Tenant() == "" {
		return tenantScope{}, nil
	}
	if c.TenantID == "" {
		return tenantScope{}, envelope.NewError(http.StatusBadRequest, envelope.InvalidTenantID, "Tenant ID is required")
	}
	col, _ := t.ColumnDef(t.Tenant())
	var value any = c.TenantID
	if col.Type == schema.TypeNumber {
		n, err := strconv.ParseInt(strings.TrimSpace(c.TenantID), 10, 64)
		if err != nil {
			return tenantScope{}, envelope.NewError(http.StatusBadRequest, envelope.InvalidTenantID, "Tenant ID is not valid for this table")
		}
		value = n
	}
	if !tenantTypeOK(col, c.TenantID) {
		return tenantScope{}, envelope.NewError(http.StatusBadRequest, envelope.InvalidTenantID, "Tenant ID is not valid for this table")
	}
	return tenantScope{applies: true, column: t.Tenant(), value: value}, nil
}

func notFound() *envelope.Error {
	return envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, "Not found")
}

// keyOf converts a path id to the primary key's type. False means no row can
// have this key (so the answer is 404, not a database error).
func keyOf(t *schema.TableSchema, id string) (any, bool) {
	switch t.KeyType() {
	case schema.IDInt:
		n, err := strconv.ParseInt(id, 10, 64)
		return n, err == nil
	case schema.IDUUID:
		if uuidPattern.MatchString(id) {
			return strings.ToLower(id), true
		}
		return nil, false
	}
	return id, id != ""
}

func (s *Service) table(ctx context.Context, t *schema.TableSchema, ts tenantScope) *db.Query {
	q := db.Table(t.Name())
	if ts.applies {
		q = s.eq(ctx, q, t.Name(), ts.column, ts.value)
	}
	if ts.ownColumn != "" {
		q = s.eq(ctx, q, t.Name(), ts.ownColumn, ts.ownValue)
	}
	return q
}

func withTrashed(t *schema.TableSchema, q *db.Query, mode trashed) *db.Query {
	if !t.HasSoftDeletes() {
		return q
	}
	switch mode {
	case trashedOnly:
		return q.WhereNotNull(t.Name() + ".deleted_at")
	case trashedNone:
		return q.WhereNull(t.Name() + ".deleted_at")
	}
	return q
}

// visibleColumns are the declared, non-hidden columns (plus the version column,
// which clients need for If-Match): a select that never reads an undeclared
// column keeps it from leaking.
func visibleColumns(t *schema.TableSchema) []string {
	var out []string
	for _, c := range t.Columns() {
		if c.Name != "deleted_at" && !t.IsHidden(c.Name) {
			out = append(out, c.Name)
		}
	}
	if v := t.Version(); v != "" && !t.HasColumn(v) && !t.IsHidden(v) {
		out = append(out, v)
	}
	return out
}

func qualified(t *schema.TableSchema, cols []string) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = t.Name() + "." + c
	}
	return out
}

// List serves GET /{table}: cursor pages, limit-only subsets, soft-delete and
// tenant scoping.
func (s *Service) List(ctx context.Context, t *schema.TableSchema, c Caller, values url.Values) (*ListResult, error) {
	ts, terr := s.tenantFor(t, c)
	if terr != nil {
		return nil, terr
	}
	mode, merr := query.SelectMode(values)
	if merr != nil {
		return nil, merr
	}
	spec, perr := query.ParseRequest(values, t)
	if perr != nil {
		return nil, perr
	}
	if mode == query.ModeAggregate {
		if len(spec.Aggregates) > 0 {
			return s.aggregate(ctx, t, c, ts, spec, values)
		}
		// PHP: no usable aggregate token (`aggregate=,`) is the plain list.
		mode = query.ModeCursor
		if _, hasLimit := values["limit"]; hasLimit {
			if _, hasPer := values["per_page"]; !hasPer {
				mode = query.ModeLimit
			}
		}
	}
	if len(spec.Select) == 0 {
		spec.Select = visibleColumns(t)
	}
	nodes, ierr := parseIncludes(values, t)
	if ierr != nil {
		return nil, ierr
	}
	var added []string
	spec.Select, added = withKeys(spec.Select, nodes)

	var res *ListResult
	err := s.readTx(ctx, c, func(ctx context.Context) error {
		var lerr error
		res, lerr = s.list(ctx, t, c, ts, mode, spec, values)
		if lerr != nil {
			return lerr
		}
		return s.attachIncludes(ctx, t, c, res.Rows, nodes, added)
	})
	if err != nil {
		return nil, err
	}
	if err := s.afterRead(ctx, t, c, res.Rows); err != nil {
		return nil, err
	}
	return res, nil
}

// readTx runs a read. On PostgreSQL with tenancy it runs in a transaction that
// starts with the tenant statement, like every write, so row-level security
// sees the caller's tenant; elsewhere it just runs.
func (s *Service) readTx(ctx context.Context, c Caller, fn func(ctx context.Context) error) error {
	if s.tenantEnabled && db.From(ctx).Dialect() == db.Postgres {
		return s.Transaction(ctx, c, fn)
	}
	return fn(ctx)
}

func (s *Service) list(ctx context.Context, t *schema.TableSchema, c Caller, ts tenantScope, mode query.Mode, spec *query.Spec, values url.Values) (*ListResult, error) {
	ctx = query.WithRowTypes(ctx, s.pgTypes(ctx, t.Name()))
	q := withTrashed(t, s.table(ctx, t, ts), trashedFrom(values))
	applyOpts := []query.ApplyOption{query.WithColumnTypes(s.typeLookup()), query.WithRelatedScope(s.relatedScope(ctx, c))}
	if ts.applies {
		applyOpts = append(applyOpts, query.WithTenant(c.TenantID))
	}
	q, aerr := query.Apply(ctx, q, spec, t, applyOpts...)
	if aerr != nil {
		return nil, aerr
	}

	res := &ListResult{Headers: map[string]string{}}
	var err error
	switch mode {
	case query.ModeLimit:
		var headers map[string]string
		res.Rows, res.Meta, headers, err = query.LimitPage(ctx, q, query.Limit(values, s.query), query.IncludeLimitedTotal(values))
		for k, v := range headers {
			res.Headers[k] = v
		}
	default:
		cursor, cerr := query.ParseCursor(values, t, spec, s.query)
		if cerr != nil {
			return nil, cerr
		}
		types := s.pgTypes(ctx, t.Name())
		cursor.ColumnPG, cursor.KeyPG = types[cursor.Column], types[cursor.PrimaryKey]
		var xCursor string
		res.Rows, res.Meta, xCursor, err = query.CursorPage(ctx, q, cursor)
		res.Headers["X-Cursor"] = xCursor
		if err == nil && !cursor.SkipTotal {
			res.Headers["X-Total-Count"] = strconv.Itoa(asInt(res.Meta["total"]))
		}
	}
	if err != nil {
		return nil, err
	}
	res.Rows = PresentAll(t, res.Rows)
	return res, nil
}

// relatedScope is the own-records restriction of the tables a relation filter
// reaches. A guard that refuses the table (401 / 403) adds no restriction: PHP
// does not check read permission for a relation filter, it only scopes it. Any
// other guard failure matches nothing.
func (s *Service) relatedScope(ctx context.Context, c Caller) query.RelatedScope {
	if c.ReadGuard == nil {
		return nil
	}
	return func(rt *schema.TableSchema) (string, any, bool) {
		scope, err := c.ReadGuard(ctx, rt)
		if err != nil {
			var ee *envelope.Error
			return "", nil, !errors.As(err, &ee)
		}
		if scope == nil || scope.Column == "" || !rt.HasColumn(scope.Column) {
			return "", nil, false
		}
		return scope.Column, ownerValue(rt, scope.Column, scope.Owner), false
	}
}

// aggregate serves `aggregate=` (with `group_by=`): the filtered rows reduced to
// the group columns plus one `{func}_{column}` value per token, like PHP's
// applyAggregateAndGroupBy. Sort, select, limit and pagination do not apply.
func (s *Service) aggregate(ctx context.Context, t *schema.TableSchema, c Caller, ts tenantScope, spec *query.Spec, values url.Values) (*ListResult, error) {
	var res *ListResult
	err := s.readTx(ctx, c, func(ctx context.Context) error {
		ctx = query.WithRowTypes(ctx, s.pgTypes(ctx, t.Name()))
		plain := *spec
		plain.Select, plain.SortColumn = nil, ""
		opts := []query.ApplyOption{query.WithColumnTypes(s.typeLookup()), query.WithRelatedScope(s.relatedScope(ctx, c))}
		if ts.applies {
			opts = append(opts, query.WithTenant(c.TenantID))
		}
		q, aerr := query.Apply(ctx, withTrashed(t, s.table(ctx, t, ts), trashedFrom(values)), &plain, t, opts...)
		if aerr != nil {
			return aerr
		}
		d := db.From(ctx).Dialect()
		for _, col := range spec.GroupBy {
			q = q.Select(t.Name() + "." + col)
		}
		meta := make([]map[string]any, 0, len(spec.Aggregates))
		for _, a := range spec.Aggregates {
			target := "*"
			var column any
			if a.Column != "" {
				target, column = d.Quote(t.Name())+"."+d.Quote(a.Column), a.Column
			}
			q = q.SelectRaw(strings.ToUpper(a.Func) + "(" + target + ") as " + d.Quote(a.Alias))
			meta = append(meta, map[string]any{"function": a.Func, "column": column, "alias": a.Alias})
		}
		if len(spec.GroupBy) > 0 {
			q = q.GroupBy(qualified(t, spec.GroupBy)...)
		}
		rows, ferr := query.FetchRows(ctx, q)
		if ferr != nil {
			return ferr
		}
		res = &ListResult{
			Rows:    PresentAll(t, rows),
			Meta:    map[string]any{"total": len(rows), "aggregate": meta},
			Headers: map[string]string{"X-Total-Count": strconv.Itoa(len(rows))},
		}
		if len(spec.GroupBy) > 0 {
			res.Meta["group_by"] = spec.GroupBy
		}
		return nil
	})
	return res, err
}

func fetchRows(ctx context.Context, q *db.Query) ([]map[string]any, error) {
	return query.FetchRows(ctx, q)
}

func asInt(v any) int {
	n, _ := v.(int)
	return n
}

// Show serves GET /{table}/{id}.
func (s *Service) Show(ctx context.Context, t *schema.TableSchema, c Caller, id string, values url.Values) (map[string]any, error) {
	ts, terr := s.tenantFor(t, c)
	if terr != nil {
		return nil, terr
	}
	key, ok := keyOf(t, id)
	if !ok {
		return nil, notFound()
	}
	cols := visibleColumns(t)
	if _, has := values["select"]; has {
		spec, perr := query.ParseRequest(url.Values{"select": values["select"]}, t)
		if perr != nil {
			return nil, perr
		}
		if len(spec.Select) > 0 {
			cols = spec.Select
		}
	}
	nodes, ierr := parseIncludes(values, t)
	if ierr != nil {
		return nil, ierr
	}
	cols, added := withKeys(cols, nodes)
	var rows []map[string]any
	err := s.readTx(ctx, c, func(ctx context.Context) error {
		ctx = query.WithRowTypes(ctx, s.pgTypes(ctx, t.Name()))
		q := withTrashed(t, s.eq(ctx, s.table(ctx, t, ts), t.Name(), t.Key(), key), trashedFrom(values)).
			Select(qualified(t, cols)...).Limit(1)
		var ferr error
		rows, ferr = query.FetchRows(ctx, q)
		if ferr != nil {
			return ferr
		}
		return s.attachIncludes(ctx, t, c, rows, nodes, added)
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, notFound()
	}
	shown := Present(t, rows[0])
	if err := s.afterRead(ctx, t, c, []map[string]any{shown}); err != nil {
		return nil, err
	}
	return shown, nil
}

// read loads one row inside a write's transaction, whatever its soft-delete
// state, for the response.
func (s *Service) read(ctx context.Context, t *schema.TableSchema, ts tenantScope, key any) (map[string]any, error) {
	q := s.eq(ctx, s.table(ctx, t, ts), t.Name(), t.Key(), key).Select(qualified(t, visibleColumns(t))...).Limit(1)
	rows, err := query.FetchRows(query.WithRowTypes(ctx, s.pgTypes(ctx, t.Name())), q)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, notFound()
	}
	return Present(t, rows[0]), nil
}

// stamp adds the server-owned values: tenant, timestamps and userstamps. A
// value the client was allowed to override (override_timestamps) is kept.
func (s *Service) stamp(ctx context.Context, t *schema.TableSchema, c Caller, ts tenantScope, values map[string]any, act action) {
	set := func(col string, v any) {
		if t.HasColumn(col) {
			if _, present := values[col]; !present {
				values[col] = v
			}
		}
	}
	now := date.Now(ctx).UTC()
	if act != actUpdate {
		set("created_at", now)
	}
	set("updated_at", now)
	if t.HasUserstamps() && c.ActorID != "" {
		actor := actorValue(t, c.ActorID)
		if act != actUpdate {
			set("created_by", actor)
		}
		set("updated_by", actor)
	}
	if act == actCreate {
		for col, v := range t.Defaults() {
			set(col, v)
		}
	}
	if act != actUpdate && ts.applies {
		values[ts.column] = ts.value
	}
}

func actorValue(t *schema.TableSchema, id string) any {
	if col, ok := t.ColumnDef("created_by"); ok && col.Type == schema.TypeNumber {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			return n
		}
	}
	return id
}

// classify turns a failed write into what the client sees: envelope errors pass
// through, constraint violations are 422, and anything else is returned for the
// error pipeline to render as a generic 500 (never the SQL).
func classify(err error) error {
	if err == nil {
		return nil
	}
	var env *envelope.Error
	if errors.As(err, &env) {
		return env
	}
	switch db.FailureOf(err) {
	case db.UniqueViolation:
		return envelope.ValidationError("Validation failed", map[string][]string{"record": {"The record conflicts with an existing record."}})
	case db.ForeignKeyViolation:
		return envelope.ValidationError("Validation failed", map[string][]string{"record": {"The record references a record that does not exist, or is still referenced by another record."}})
	case db.CheckViolation:
		return envelope.ValidationError("Validation failed", map[string][]string{"record": {"The record violates a constraint."}})
	}
	return err
}

// insert writes one row and returns its primary key.
func (s *Service) insert(ctx context.Context, t *schema.TableSchema, values map[string]any) (any, error) {
	pk := t.Key()
	q := db.Table(t.Name())
	if v, has := values[pk]; has && v != nil {
		if err := q.Insert(ctx, s.typed(ctx, t.Name(), values)); err != nil {
			return nil, err
		}
		return v, nil
	}
	switch t.KeyType() {
	case schema.IDUUID:
		id := str.UUID()
		values[pk] = id
		return id, q.Insert(ctx, s.typed(ctx, t.Name(), values))
	case schema.IDString:
		return nil, bad(http.StatusUnprocessableEntity, "The "+pk+" field is required.")
	}
	delete(values, pk)
	if pk == "id" {
		id, err := q.InsertGetID(ctx, s.typed(ctx, t.Name(), values))
		return id, err
	}
	return q.Select(pk).InsertReturning[int64](ctx, s.typed(ctx, t.Name(), values))
}

// Create serves POST /{table}.
func (s *Service) Create(ctx context.Context, t *schema.TableSchema, c Caller, payload map[string]any) (map[string]any, error) {
	ts, terr := s.tenantFor(t, c)
	if terr != nil {
		return nil, terr
	}
	p, perr := prepare(t, payload, actCreate, ts)
	if perr != nil {
		return nil, perr
	}
	s.stamp(ctx, t, c, ts, p.values, actCreate)
	if rerr := requireOnCreate(t, p.values); rerr != nil {
		return nil, rerr
	}
	// Creating is not restricted to the caller's own rows (PHP): the row they
	// create may belong to someone else, and the read-back must still find it.
	ts.ownColumn = ""
	var out map[string]any
	err := s.Transaction(ctx, c, func(ctx context.Context) error {
		tc := triggerContext(t, c, nil, false)
		if err := s.runTriggers(t, func(tr triggers.RecordTrigger) error { return tr.BeforeCreate(ctx, tc, p.values) }); err != nil {
			return err
		}
		key, err := s.insert(ctx, t, p.values)
		if err != nil {
			return err
		}
		if err := s.writeNested(ctx, t, c, ts, key, p.nested); err != nil {
			return err
		}
		if out, err = s.read(ctx, t, ts, key); err != nil {
			return err
		}
		if err := s.runTriggers(t, func(tr triggers.RecordTrigger) error { return tr.AfterCreate(ctx, tc, out) }); err != nil {
			return err
		}
		return s.emit(ctx, t, c, events.Created, out, nil, false)
	})
	if err != nil {
		return nil, classify(err)
	}
	return out, nil
}

// Update serves PUT and PATCH /{table}/{id}. ifMatch is the If-Match header.
func (s *Service) Update(ctx context.Context, t *schema.TableSchema, c Caller, id string, payload map[string]any, ifMatch string) (map[string]any, error) {
	ts, terr := s.tenantFor(t, c)
	if terr != nil {
		return nil, terr
	}
	var expected ExpectedVersion
	if t.Version() != "" {
		claim := payload["expected_version"]
		if claim == nil {
			claim = payload["_version"]
		}
		var verr *envelope.Error
		if expected, verr = ResolveExpectedVersion(ifMatch, claim); verr != nil {
			return nil, verr
		}
	}
	p, perr := prepare(t, payload, actUpdate, ts)
	if perr != nil {
		return nil, perr
	}
	key, ok := keyOf(t, id)
	if !ok {
		return nil, notFound()
	}
	s.stamp(ctx, t, c, ts, p.values, actUpdate)

	var out map[string]any
	err := s.Transaction(ctx, c, func(ctx context.Context) error {
		row := withTrashed(t, s.eq(ctx, s.table(ctx, t, ts), t.Name(), t.Key(), key), trashedNone)
		before, err := s.loadOne(ctx, t, row, true)
		if err != nil {
			return err
		}
		tc := triggerContext(t, c, before, false)
		if err := s.runTriggers(t, func(tr triggers.RecordTrigger) error { return tr.BeforeUpdate(ctx, tc, p.values) }); err != nil {
			return err
		}
		sets := s.typed(ctx, t.Name(), p.values)
		guarded := row
		if v := t.Version(); v != "" {
			sets[v] = db.Raw("coalesce(" + db.From(ctx).Dialect().Quote(v) + ", 0) + 1")
			if expected.Set {
				guarded = s.eq(ctx, row, t.Name(), v, expected.Value)
			}
		}
		if len(sets) > 0 {
			n, err := guarded.Update(ctx, sets)
			if err != nil {
				return err
			}
			if n == 0 && expected.Set {
				return s.conflict(ctx, t, ts, key)
			}
		}
		if err := s.writeNested(ctx, t, c, ts, key, p.nested); err != nil {
			return err
		}
		if out, err = s.read(ctx, t, ts, key); err != nil {
			return err
		}
		if err := s.runTriggers(t, func(tr triggers.RecordTrigger) error { return tr.AfterUpdate(ctx, tc, out) }); err != nil {
			return err
		}
		return s.emit(ctx, t, c, events.Updated, out, before, false)
	})
	if err != nil {
		return nil, classify(err)
	}
	return out, nil
}

// conflict builds the 409 with the stored record as it stands.
func (s *Service) conflict(ctx context.Context, t *schema.TableSchema, ts tenantScope, key any) error {
	current, err := s.read(ctx, t, ts, key)
	if err != nil {
		return err
	}
	return versionConflict(t.Name(), current)
}

// Delete serves DELETE /{table}/{id}: a soft delete when the table has soft
// deletes, else a hard delete.
func (s *Service) Delete(ctx context.Context, t *schema.TableSchema, c Caller, id string) (int64, error) {
	ts, terr := s.tenantFor(t, c)
	if terr != nil {
		return 0, terr
	}
	key, ok := keyOf(t, id)
	if !ok {
		return 0, notFound()
	}
	var n int64
	err := s.Transaction(ctx, c, func(ctx context.Context) error {
		q := s.eq(ctx, s.table(ctx, t, ts), t.Name(), t.Key(), key)
		before, err := s.loadOne(ctx, t, q, false)
		if err != nil {
			return err
		}
		tc := triggerContext(t, c, before, false)
		if err := s.runTriggers(t, func(tr triggers.RecordTrigger) error { return tr.BeforeDelete(ctx, tc) }); err != nil {
			return err
		}
		if t.HasSoftDeletes() {
			sets := map[string]any{"deleted_at": date.Now(ctx).UTC()}
			if t.HasUserstamps() && c.ActorID != "" && t.HasColumn("deleted_by") {
				sets["deleted_by"] = actorValue(t, c.ActorID)
			}
			n, err = q.Update(ctx, s.typed(ctx, t.Name(), sets))
		} else {
			n, err = q.Delete(ctx)
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return notFound()
		}
		if err := s.runTriggers(t, func(tr triggers.RecordTrigger) error { return tr.AfterDelete(ctx, tc, before) }); err != nil {
			return err
		}
		return s.emit(ctx, t, c, events.Deleted, before, nil, false)
	})
	return n, classify(err)
}

// Restore serves POST /{table}/{id}/restore.
func (s *Service) Restore(ctx context.Context, t *schema.TableSchema, c Caller, id string) (int64, error) {
	if !t.HasSoftDeletes() {
		return 0, envelope.NewError(http.StatusBadRequest, envelope.GeneralError, "Resource not restorable")
	}
	ts, terr := s.tenantFor(t, c)
	if terr != nil {
		return 0, terr
	}
	key, ok := keyOf(t, id)
	if !ok {
		return 0, notFound()
	}
	var n int64
	err := s.Transaction(ctx, c, func(ctx context.Context) error {
		target := s.eq(ctx, s.table(ctx, t, ts), t.Name(), t.Key(), key).WhereNotNull(t.Name() + ".deleted_at")
		before, err := s.loadOne(ctx, t, target, false)
		if err != nil {
			return err
		}
		tc := triggerContext(t, c, before, false)
		if err := s.runTriggers(t, func(tr triggers.RecordTrigger) error { return tr.BeforeRestore(ctx, tc) }); err != nil {
			return err
		}
		sets := db.Values{"deleted_at": nil}
		if t.HasUserstamps() && t.HasColumn("deleted_by") {
			sets["deleted_by"] = nil
		}
		n, err = target.Update(ctx, sets)
		if err != nil {
			return err
		}
		if n == 0 {
			return notFound()
		}
		restored, err := s.read(ctx, t, ts, key)
		if err != nil {
			return err
		}
		if err := s.runTriggers(t, func(tr triggers.RecordTrigger) error { return tr.AfterRestore(ctx, tc, restored) }); err != nil {
			return err
		}
		return s.emit(ctx, t, c, events.Restored, restored, before, false)
	})
	return n, classify(err)
}

// ForceDelete serves DELETE /{table}/{id}/force and `?force=true`: it removes
// the row for good, whatever its soft-delete state.
func (s *Service) ForceDelete(ctx context.Context, t *schema.TableSchema, c Caller, id string) (int64, error) {
	ts, terr := s.tenantFor(t, c)
	if terr != nil {
		return 0, terr
	}
	key, ok := keyOf(t, id)
	if !ok {
		return 0, notFound()
	}
	var n int64
	err := s.Transaction(ctx, c, func(ctx context.Context) error {
		target := s.eq(ctx, s.table(ctx, t, ts), t.Name(), t.Key(), key)
		before, err := s.loadOne(ctx, t, target, false)
		if err != nil {
			return err
		}
		tc := triggerContext(t, c, before, true)
		if err := s.runTriggers(t, func(tr triggers.RecordTrigger) error { return tr.BeforeDelete(ctx, tc) }); err != nil {
			return err
		}
		n, err = target.Delete(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return notFound()
		}
		if err := s.runTriggers(t, func(tr triggers.RecordTrigger) error { return tr.AfterDelete(ctx, tc, before) }); err != nil {
			return err
		}
		return s.emit(ctx, t, c, events.Deleted, before, nil, true)
	})
	return n, classify(err)
}
