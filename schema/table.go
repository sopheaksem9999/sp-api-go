// Package schema describes the tables the API exposes. It is pure: it imports
// nothing from the framework, so the query engine and the tests can use it
// without an application.
package schema

import (
	"slices"
	"strings"
)

// IDType is the primary key's kind. It decides how cursor values are read back.
type IDType string

const (
	IDInt    IDType = "int"
	IDUUID   IDType = "uuid"
	IDString IDType = "string"
)

// ColumnType is a column's family. The families match the filter operator
// catalogue of the PHP package (text, number, temporal, ...).
type ColumnType string

const (
	TypeText     ColumnType = "text"
	TypeNumber   ColumnType = "number"
	TypeTemporal ColumnType = "temporal"
	TypeBoolean  ColumnType = "boolean"
	TypeJSON     ColumnType = "json"
	TypeUUID     ColumnType = "uuid"
	TypeArray    ColumnType = "array"
	TypeRange    ColumnType = "range"
	TypeOther    ColumnType = "other"
)

// Column is one declared column.
type Column struct {
	Name string
	Type ColumnType
	Info ColumnInfo
}

// ColumnInfo is optional documentation metadata (the OpenAPI document, the
// typegen clients). Nothing in the query engine depends on it.
type ColumnInfo struct {
	// DBType is the database spelling (`bigint`, `decimal`, `datetime`, ...). Empty
	// derives one from the family.
	DBType string
	// NotNull marks a column that cannot be null. Required columns are not null
	// too. Columns are nullable unless declared otherwise (PHP default).
	NotNull     bool
	Enum        []string
	MaxLength   int
	Description string
	Example     any
	// Undocumented leaves the column out of the OpenAPI document (schemas, filter
	// parameters, sortby). The column is still served: it is for a column PHP's
	// config does not declare, such as the tenant column of a built-in table.
	Undocumented bool
}

// TableSchema is the explicit description of one table. Build it with the
// fluent methods; read it with the accessors. Builder methods mutate and return
// the receiver, so a schema is configured once at startup and then read-only.
type TableSchema struct {
	name        string
	primaryKey  string
	idType      IDType
	columns     []Column
	relations   []Relation
	hidden      []string
	tenant      string
	version     string
	softDeletes bool
	userstamps  bool
	searchable  []string
	filterable  []string
	sortable    []string
	mcp         bool
	mcpSet      bool
	mcpActions  []string
	bulk        bool
	required    []string
	readOnly    []string
	override    bool
	disabled    []string
	defaults    map[string]any
	cache       bool
	cacheTTL    int
	noBroadcast bool

	pms         []string
	permissions map[string][]string
	authRead    bool
	authWrite   bool
	owner       string

	registry *TableRegistry
}

// NewTable starts a schema for the named table. The primary key defaults to
// `id` and its type to IDInt.
func NewTable(name string) *TableSchema {
	return &TableSchema{name: name, primaryKey: "id", idType: IDInt, bulk: true, authRead: true, authWrite: true}
}

// PrimaryKey sets the primary key column.
func (t *TableSchema) PrimaryKey(column string) *TableSchema { t.primaryKey = column; return t }

// IDType sets the primary key's kind.
func (t *TableSchema) IDType(kind IDType) *TableSchema { t.idType = kind; return t }

// Column declares a column, replacing an earlier declaration of the same name.
func (t *TableSchema) Column(name string, typ ColumnType) *TableSchema {
	for i := range t.columns {
		if t.columns[i].Name == name {
			t.columns[i].Type = typ
			return t
		}
	}
	t.columns = append(t.columns, Column{Name: name, Type: typ})
	return t
}

// Detail attaches documentation metadata to a declared column; an undeclared
// name is ignored.
func (t *TableSchema) Detail(column string, info ColumnInfo) *TableSchema {
	for i := range t.columns {
		if t.columns[i].Name == column {
			t.columns[i].Info = info
			return t
		}
	}
	return t
}

// ColumnInfoOf returns the documentation metadata of a column, with the database
// type derived from the family when none was given.
func (t *TableSchema) ColumnInfoOf(name string) ColumnInfo {
	c, ok := t.ColumnDef(name)
	if !ok {
		return ColumnInfo{}
	}
	info := c.Info
	if info.DBType == "" {
		switch {
		case name == t.primaryKey && t.idType == IDInt:
			info.DBType = "bigint"
		case name == t.primaryKey && t.idType == IDUUID:
			info.DBType = "uuid"
		default:
			info.DBType = map[ColumnType]string{
				TypeText: "string", TypeNumber: "numeric", TypeTemporal: "datetime", TypeBoolean: "boolean",
				TypeJSON: "json", TypeUUID: "uuid", TypeArray: "array", TypeRange: "range",
			}[c.Type]
			if info.DBType == "" {
				info.DBType = "string"
			}
		}
	}
	if name == t.primaryKey || t.IsRequired(name) {
		info.NotNull = true
	}
	return info
}

// Relation declares a relation, replacing an earlier one of the same name.
func (t *TableSchema) Relation(rel Relation) *TableSchema {
	for i := range t.relations {
		if t.relations[i].Name == rel.Name {
			t.relations[i] = rel
			return t
		}
	}
	t.relations = append(t.relations, rel)
	return t
}

// Hidden marks columns that are never filterable, sortable, selectable or
// returned.
func (t *TableSchema) Hidden(columns ...string) *TableSchema {
	t.hidden = append(t.hidden, columns...)
	return t
}

// TenantColumn names the column that scopes rows to a tenant.
func (t *TableSchema) TenantColumn(column string) *TableSchema { t.tenant = column; return t }

// VersionColumn names the optimistic-concurrency column.
func (t *TableSchema) VersionColumn(column string) *TableSchema { t.version = column; return t }

// SoftDeletes turns soft deletes (a `deleted_at` column) on or off.
func (t *TableSchema) SoftDeletes(on bool) *TableSchema { t.softDeletes = on; return t }

// Userstamps turns created_by / updated_by / deleted_by bookkeeping on or off.
func (t *TableSchema) Userstamps(on bool) *TableSchema { t.userstamps = on; return t }

// Searchable lists the columns the `search` parameter matches.
func (t *TableSchema) Searchable(columns ...string) *TableSchema {
	t.searchable = slices.Clone(columns)
	return t
}

// Filterable restricts the filterable columns. Without it every declared,
// non-hidden column is filterable (the PHP behaviour).
func (t *TableSchema) Filterable(columns ...string) *TableSchema {
	t.filterable = slices.Clone(columns)
	return t
}

// Sortable restricts the sortable columns. Without it every declared,
// non-hidden column is sortable.
func (t *TableSchema) Sortable(columns ...string) *TableSchema {
	t.sortable = slices.Clone(columns)
	return t
}

// Required lists the columns a create must supply (and an update may not null).
func (t *TableSchema) Required(columns ...string) *TableSchema {
	t.required = append(t.required, columns...)
	return t
}

// ReadOnly lists columns the API returns but never writes (PHP
// `columnWriteDisabled`). A write that names one is ignored.
func (t *TableSchema) ReadOnly(columns ...string) *TableSchema {
	t.readOnly = append(t.readOnly, columns...)
	return t
}

// OverrideTimestamps lets a client set the protected timestamp and userstamp
// columns (created_at, updated_at, deleted_at, created_by, updated_by,
// deleted_by) on writes. Off by default: they are stripped from payloads.
func (t *TableSchema) OverrideTimestamps(on bool) *TableSchema { t.override = on; return t }

// MCP says whether MCP agents may see the table: false hides it (also with
// SP_MCP_MODE=all), true opts it in (required under SP_MCP_MODE=allowlist). A
// table that never calls MCP is neither: `all` mode shows it, `allowlist` hides
// it (PHP `mcp` null).
func (t *TableSchema) MCP(on bool) *TableSchema { t.mcp, t.mcpSet = on, true; return t }

// MCPActions limits which actions of the table MCP agents may call: any of
// `list`, `read`, `create`, `update`, `delete`. Without it every action the
// table allows is exposed (PHP `mcpActions`).
func (t *TableSchema) MCPActions(actions ...string) *TableSchema {
	t.mcpActions = slices.Clone(actions)
	if t.mcpActions == nil {
		t.mcpActions = []string{}
	}
	return t
}

// BulkOperations allows the bulk endpoints on the table (on by default).
func (t *TableSchema) BulkOperations(on bool) *TableSchema { t.bulk = on; return t }

// PmsName names the resource the table's permissions are built from
// (`view:invoice`, `update:invoice`, ...). Several names are aliases: holding
// any one of them is enough. A table without one needs authentication only.
func (t *TableSchema) PmsName(names ...string) *TableSchema {
	t.pms = nil
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" && !slices.Contains(t.pms, n) {
			t.pms = append(t.pms, n)
		}
	}
	return t
}

// Permissions overrides the permissions an action needs (PHP `permissions`):
// action is `read`, `create`, `update`, `delete`, `restore` or `force_delete`,
// and the caller needs one of names.
func (t *TableSchema) Permissions(action string, names ...string) *TableSchema {
	if t.permissions == nil {
		t.permissions = map[string][]string{}
	}
	t.permissions[action] = slices.Clone(names)
	return t
}

// AuthRead says whether reads need an authenticated caller (on by default).
// Off makes list and show public.
func (t *TableSchema) AuthRead(on bool) *TableSchema { t.authRead = on; return t }

// AuthWrite says whether writes (create, update, delete, restore, force delete,
// upsert, bulk) need an authenticated caller (on by default).
func (t *TableSchema) AuthWrite(on bool) *TableSchema { t.authWrite = on; return t }

// Public makes the whole table public: AuthRead and AuthWrite off.
func (t *TableSchema) Public() *TableSchema { t.authRead, t.authWrite = false, false; return t }

// OwnerColumn names the column own-records scoping filters on (PHP
// `ownerColumn`). Without it the first of the configured owner columns the
// table declares is used.
func (t *TableSchema) OwnerColumn(column string) *TableSchema { t.owner = column; return t }

// Default sets the value a create gives a column the client left out (PHP
// RecordColumnType `default`), for a column the database has no default for.
func (t *TableSchema) Default(column string, value any) *TableSchema {
	if t.defaults == nil {
		t.defaults = map[string]any{}
	}
	t.defaults[column] = value
	return t
}

// Defaults returns the create-time column defaults.
func (t *TableSchema) Defaults() map[string]any { return t.defaults }

// Cache opts the table into the query cache (PHP `disableCache` defaults to
// true, so caching is per table). ttlSeconds overrides the global TTL when > 0.
func (t *TableSchema) Cache(on bool, ttlSeconds ...int) *TableSchema {
	t.cache = on
	if len(ttlSeconds) > 0 {
		t.cacheTTL = ttlSeconds[0]
	}
	return t
}

// IsCached reports whether the table is cached, and its TTL override in seconds.
func (t *TableSchema) IsCached() (bool, int) { return t.cache, t.cacheTTL }

// DisableBroadcast keeps the table's writes out of the realtime channel (PHP
// `disableBroadcast`).
func (t *TableSchema) DisableBroadcast(off bool) *TableSchema { t.noBroadcast = off; return t }

// BroadcastDisabled reports whether the table opted out of realtime broadcasts.
func (t *TableSchema) BroadcastDisabled() bool { return t.noBroadcast }

// Disable turns write actions off for everyone (PHP canCreate / canUpdate /
// canDelete = false): action is `create`, `update`, `delete` (also force
// delete), or `restore`. A disabled action answers 403 before any permission
// check; upsert and bulk need create and update, so they are off with either.
func (t *TableSchema) Disable(actions ...string) *TableSchema {
	t.disabled = append(t.disabled, actions...)
	return t
}

// IsDisabled reports whether the action was turned off with Disable.
func (t *TableSchema) IsDisabled(action string) bool { return slices.Contains(t.disabled, action) }

// Name is the table name.
func (t *TableSchema) Name() string { return t.name }

// Key is the primary key column.
func (t *TableSchema) Key() string { return t.primaryKey }

// KeyType is the primary key's kind.
func (t *TableSchema) KeyType() IDType { return t.idType }

// Tenant is the tenant column, or "".
func (t *TableSchema) Tenant() string { return t.tenant }

// Version is the optimistic-concurrency column, or "".
func (t *TableSchema) Version() string { return t.version }

// HasSoftDeletes reports whether soft deletes are on.
func (t *TableSchema) HasSoftDeletes() bool { return t.softDeletes }

// HasUserstamps reports whether userstamps are on.
func (t *TableSchema) HasUserstamps() bool { return t.userstamps }

// PmsNames returns the permission resource names.
func (t *TableSchema) PmsNames() []string { return slices.Clone(t.pms) }

// PermissionOverride returns the permissions set for an action.
func (t *TableSchema) PermissionOverride(action string) ([]string, bool) {
	names, ok := t.permissions[action]
	return slices.Clone(names), ok
}

// RequiresAuthRead reports whether reads need an authenticated caller.
func (t *TableSchema) RequiresAuthRead() bool { return t.authRead }

// RequiresAuthWrite reports whether writes need an authenticated caller.
func (t *TableSchema) RequiresAuthWrite() bool { return t.authWrite }

// Owner is the explicit owner column, or "".
func (t *TableSchema) Owner() string { return t.owner }

// IsMCP reports whether the table was opted in to MCP with MCP(true).
func (t *TableSchema) IsMCP() bool { return t.mcp && t.mcpSet }

// MCPSetting is the MCP switch: on is its value and set says whether MCP() was
// called at all (an unset table follows the exposure mode).
func (t *TableSchema) MCPSetting() (on, set bool) { return t.mcp, t.mcpSet }

// MCPActionList is the actions MCPActions limited the table to; nil means all.
func (t *TableSchema) MCPActionList() []string {
	if t.mcpActions == nil {
		return nil
	}
	return slices.Clone(t.mcpActions)
}

// AllowsBulk reports whether bulk operations are allowed.
func (t *TableSchema) AllowsBulk() bool { return t.bulk }

// IsRequired reports whether a create must supply the column.
func (t *TableSchema) IsRequired(column string) bool { return slices.Contains(t.required, column) }

// IsReadOnly reports whether the column is never written by the API.
func (t *TableSchema) IsReadOnly(column string) bool { return slices.Contains(t.readOnly, column) }

// AllowsOverrideTimestamps reports whether clients may set protected stamps.
func (t *TableSchema) AllowsOverrideTimestamps() bool { return t.override }

// RequiredColumns returns the required column names.
func (t *TableSchema) RequiredColumns() []string { return slices.Clone(t.required) }

// Relations returns the declared relations in declaration order.
func (t *TableSchema) Relations() []Relation { return slices.Clone(t.relations) }

// HiddenColumns returns the hidden column names.
func (t *TableSchema) HiddenColumns() []string { return slices.Clone(t.hidden) }

// IsHidden reports whether a column is hidden.
func (t *TableSchema) IsHidden(column string) bool { return slices.Contains(t.hidden, column) }

// Columns returns the declared columns with the primary key first, even when it
// was not declared (its type follows IDType).
func (t *TableSchema) Columns() []Column {
	out := make([]Column, 0, len(t.columns)+1)
	if _, declared := t.declared(t.primaryKey); !declared {
		out = append(out, Column{Name: t.primaryKey, Type: t.keyColumnType()})
	}
	return append(out, t.columns...)
}

func (t *TableSchema) declared(name string) (Column, bool) {
	for _, c := range t.columns {
		if c.Name == name {
			return c, true
		}
	}
	return Column{}, false
}

func (t *TableSchema) keyColumnType() ColumnType {
	switch t.idType {
	case IDUUID:
		return TypeUUID
	case IDString:
		return TypeText
	}
	return TypeNumber
}

// ColumnDef returns a column's definition. The primary key always exists.
func (t *TableSchema) ColumnDef(name string) (Column, bool) {
	if c, ok := t.declared(name); ok {
		return c, true
	}
	if name == t.primaryKey {
		return Column{Name: name, Type: t.keyColumnType()}, true
	}
	return Column{}, false
}

// HasColumn reports whether the column is declared (or is the primary key).
func (t *TableSchema) HasColumn(name string) bool {
	_, ok := t.ColumnDef(name)
	return ok
}

// IsFilterable reports whether clients may filter on the column.
func (t *TableSchema) IsFilterable(name string) bool {
	if !t.HasColumn(name) || t.IsHidden(name) {
		return false
	}
	return t.filterable == nil || slices.Contains(t.filterable, name)
}

// IsSortable reports whether clients may sort on the column.
func (t *TableSchema) IsSortable(name string) bool {
	if !t.HasColumn(name) || t.IsHidden(name) {
		return false
	}
	return t.sortable == nil || slices.Contains(t.sortable, name)
}

// SearchColumns returns the columns the `search` parameter matches, limited to
// the filterable ones.
func (t *TableSchema) SearchColumns() []string {
	out := make([]string, 0, len(t.searchable))
	for _, c := range t.searchable {
		if t.IsFilterable(c) {
			out = append(out, c)
		}
	}
	return out
}

// FilterableColumns returns the filterable column names in declaration order.
func (t *TableSchema) FilterableColumns() []string {
	var out []string
	for _, c := range t.Columns() {
		if t.IsFilterable(c.Name) {
			out = append(out, c.Name)
		}
	}
	return out
}

// RelationDef returns a relation by name.
func (t *TableSchema) RelationDef(name string) (Relation, bool) {
	for _, r := range t.relations {
		if r.Name == name {
			return r, true
		}
	}
	return Relation{}, false
}

// Related resolves a relation to the schema of the table it points at. It is
// false when the relation is unknown or its table is not registered.
func (t *TableSchema) Related(name string) (*TableSchema, Relation, bool) {
	rel, ok := t.RelationDef(name)
	if !ok || t.registry == nil {
		return nil, Relation{}, false
	}
	target, ok := t.registry.Get(rel.Table)
	if !ok {
		return nil, Relation{}, false
	}
	return target, rel, true
}
