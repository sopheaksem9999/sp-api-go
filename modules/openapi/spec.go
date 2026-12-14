// Package openapi generates the OpenAPI document, llms.txt and the docs routes
// (PHP OpenApiService, routes/api.php and routes/web.php).
//
// The document is built from the same registries the routes use, so it
// describes the routes that exist. PHP is the contract owner: the version
// (3.0.3), component names (`{Name}`, `{Name}Read`, `{Name}Write`), operations
// and parameters follow it, because the JS and Dart typegens read them. It
// never contains hidden columns, row data, secrets or file paths.
package openapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/sopheaksem9999/sp-api-go/modules/rpc"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Version is the OpenAPI version the document declares (PHP: 3.0.3).
const Version = "3.0.3"

// Settings is what the document needs from the configuration.
type Settings struct {
	AppName      string
	ContactEmail string
	// ServerURL is `servers[0].url`, without a trailing slash.
	ServerURL string
	// APIPrefix and RPCPrefix are the route prefixes without slashes.
	APIPrefix, RPCPrefix string

	TenantEnabled              bool
	TenantHeader, TenantColumn string

	PerPageMax, DefaultPerPage int
	MaxDepth                   int
	// IDType is PHP record.id_type: `integer` or `uuid`.
	IDType           string
	BulkOperations   bool
	SkipTotalDefault bool
	// PaginationMode, CursorColumn and CursorComposite describe the paging
	// defaults (Go pages by cursor only).
	PaginationMode  string
	CursorColumn    string
	CursorComposite bool
	// FilterDocumentationURL links the filter reference from list operations.
	FilterDocumentationURL string
}

func (s Settings) withDefaults() Settings {
	if s.AppName == "" {
		s.AppName = "Laravel"
	}
	if s.TenantHeader == "" {
		s.TenantHeader = "X-Tenant-ID"
	}
	if s.TenantColumn == "" {
		s.TenantColumn = "tenant_id"
	}
	if s.PerPageMax == 0 {
		s.PerPageMax = 10000
	}
	if s.DefaultPerPage == 0 {
		s.DefaultPerPage = 25
	}
	if s.MaxDepth == 0 {
		s.MaxDepth = 10
	}
	if s.IDType == "" {
		s.IDType = "integer"
	}
	if s.PaginationMode == "" {
		s.PaginationMode = "cursor"
	}
	if s.CursorColumn == "" {
		s.CursorColumn = "id"
	}
	s.APIPrefix = strings.Trim(s.APIPrefix, "/")
	s.RPCPrefix = strings.Trim(s.RPCPrefix, "/")
	s.ServerURL = strings.TrimRight(s.ServerURL, "/")
	return s
}

// Source is everything the document is generated from.
type Source struct {
	Tables     []*schema.TableSchema
	Dispatcher *rpc.Dispatcher
	Settings   Settings
	// TableFunctions lists, per table, functions that are documented but not
	// dispatched (the attachment routes are served by a table hook). They are
	// documented after the dispatcher's own.
	TableFunctions map[string][]*rpc.Function
}

// exposed lists the tables that have routes: a table named like a reserved
// prefix (`docs`, `mcp`, the RPC prefix) answers 404 and is left out.
func (s Source) exposed() []*schema.TableSchema {
	set := s.Settings.withDefaults()
	var out []*schema.TableSchema
	for _, t := range s.Tables {
		switch t.Name() {
		case "", "docs", "mcp", set.RPCPrefix:
			continue
		}
		if strings.Contains(t.Name(), "/") {
			continue
		}
		out = append(out, t)
	}
	return out
}

func (s Source) globalFunctions() []*rpc.Function {
	if s.Dispatcher == nil {
		return nil
	}
	return s.Dispatcher.Functions(rpc.Global, "")
}

// Generate builds the OpenAPI document (PHP generateInternal).
func Generate(src Source) map[string]any {
	set := src.Settings.withDefaults()
	g := &generator{src: src, s: set}
	tables := src.exposed()

	schemas := M{}
	for _, t := range tables {
		name := SchemaName(t.Name())
		schemas[name] = g.tableSchema(t)
		schemas[name+"Read"] = g.tableSchemaRead(t)
		schemas[name+"Write"] = g.tableSchemaWrite(t)
	}
	paths := M{}
	for _, t := range tables {
		g.tablePaths(paths, t)
	}
	g.rpcPaths(paths, tables)

	return M{
		"openapi": Version,
		"info": M{
			"title":       set.AppName + " - Internal Documentation",
			"version":     "2.0.0",
			"description": g.description(),
			"contact": M{
				"name":  set.AppName + " Development Team",
				"email": nullIfEmpty(set.ContactEmail),
			},
			"license": M{"name": "Proprietary - Internal Use Only"},
		},
		"servers": A{M{"url": set.ServerURL, "description": "Primary API server (Internal)"}},
		"tags":    g.tags(tables),
		"paths":   paths,
		"components": M{
			"schemas": schemas,
			"securitySchemes": M{"bearerAuth": M{
				"type": "http", "scheme": "bearer", "bearerFormat": "JWT",
				"description": "Use `Authorization: Bearer <token>` - Internal team access only",
			}},
		},
		"security": A{M{"bearerAuth": A{}}},
	}
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

type generator struct {
	src Source
	s   Settings
}

func (g *generator) tags(tables []*schema.TableSchema) A {
	tags := A{}
	for _, t := range tables {
		name := formatName(t.Name())
		tags = append(tags, M{"name": name, "description": fmt.Sprintf("Operations for `%s` records", name)})
	}
	return append(tags, M{"name": "RPC", "description": "Global RPC functions"})
}

// ---- schemas ---------------------------------------------------------------

func mapColumn(dbType string, info schema.ColumnInfo) M {
	if len(info.Enum) > 0 {
		values := make(A, len(info.Enum))
		for i, v := range info.Enum {
			values[i] = v
		}
		return M{"type": "string", "enum": values}
	}
	t := strings.ToLower(dbType)
	switch {
	case strings.HasPrefix(t, "enum("):
		values := A{}
		inner := strings.TrimSuffix(t[5:], ")")
		for _, raw := range strings.Split(inner, ",") {
			values = append(values, strings.Trim(strings.TrimSpace(raw), `'"`))
		}
		return M{"type": "string", "enum": values}
	case strings.HasPrefix(t, "tinyint(1)"):
		return M{"type": "boolean"}
	case strings.HasPrefix(t, "int"), strings.HasPrefix(t, "smallint"):
		return M{"type": "integer", "format": "int32"}
	case strings.HasPrefix(t, "bigint"):
		return M{"type": "integer", "format": "int64"}
	case strings.HasPrefix(t, "decimal"), strings.HasPrefix(t, "numeric"):
		return M{"type": "number", "format": "decimal"}
	case strings.HasPrefix(t, "double"), strings.HasPrefix(t, "float"):
		return M{"type": "number", "format": "double"}
	case t == "date":
		return M{"type": "string", "format": "date"}
	case t == "datetime", t == "timestamp":
		return M{"type": "string", "format": "date-time"}
	case t == "json":
		return M{"type": "object"}
	}
	return M{"type": "string"}
}

func columnProperty(t *schema.TableSchema, name string) M {
	info := t.ColumnInfoOf(name)
	p := mapColumn(info.DBType, info)
	if info.Description != "" {
		p["description"] = info.Description
	}
	if info.Example != nil {
		p["example"] = info.Example
	}
	if info.MaxLength > 0 {
		p["maxLength"] = info.MaxLength
	}
	return p
}

func inSet(name string, set ...string) bool {
	for _, s := range set {
		if name == s {
			return true
		}
	}
	return false
}

// buildSchema walks the columns once: skip decides which are left out and tweak
// adjusts a property.
func buildSchema(t *schema.TableSchema, skip func(name string) bool, tweak func(name string, p M) M) (*orderedProps, A) {
	props, required := &orderedProps{vals: M{}}, A{}
	for _, c := range t.Columns() {
		if skip(c.Name) || c.Info.Undocumented {
			continue
		}
		p := columnProperty(t, c.Name)
		if tweak != nil {
			p = tweak(c.Name, p)
		}
		props.set(c.Name, p)
		if t.ColumnInfoOf(c.Name).NotNull && !inSet(c.Name, "id", "created_at", "updated_at", "deleted_at") {
			required = append(required, c.Name)
		}
	}
	return props, required
}

// orderedProps is a schema's `properties` object. It serializes in column order,
// as PHP does: the generated clients (typegen) emit fields in document order, so
// an alphabetical object would reorder every class.
type orderedProps struct {
	keys []string
	vals M
}

func (o *orderedProps) set(name string, p M) {
	o.keys = append(o.keys, name)
	o.vals[name] = p
}

// MarshalJSON writes the properties in the order they were declared.
func (o *orderedProps) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		val, err := json.Marshal(o.vals[k])
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(val)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (g *generator) tableSchema(t *schema.TableSchema) M {
	props, required := buildSchema(t, func(n string) bool { return n == "deleted_at" || t.IsHidden(n) }, nil)
	hidden := ""
	if len(t.HiddenColumns()) > 0 {
		hidden = " and columns hidden via `columnHiddens`"
	}
	return M{"type": "object", "properties": props, "required": required,
		"description": fmt.Sprintf("Schema for table `%s` (excludes soft delete field%s)", t.Name(), hidden)}
}

func (g *generator) tableSchemaRead(t *schema.TableSchema) M {
	props, required := buildSchema(t, func(n string) bool {
		return inSet(n, "created_at", "updated_at", "deleted_at") || t.IsHidden(n)
	}, nil)
	hidden := ""
	if len(t.HiddenColumns()) > 0 {
		hidden = ", and columns hidden via `columnHiddens`"
	}
	return M{"type": "object", "properties": props, "required": required,
		"description": fmt.Sprintf("Read schema for table `%s` (excludes system timestamps, soft delete%s)", t.Name(), hidden)}
}

func (g *generator) tableSchemaWrite(t *schema.TableSchema) M {
	uuid := g.s.IDType == "uuid"
	writeDisabled := false
	props, required := buildSchema(t, func(n string) bool {
		// Hidden columns are left out here too: PHP lists them (a deviation, the
		// public document must not name them).
		return inSet(n, "created_at", "updated_at", "deleted_at") || (!uuid && n == "id") || t.IsHidden(n)
	}, func(n string, p M) M {
		if t.IsReadOnly(n) {
			writeDisabled = true
			p["readOnly"] = true
			const note = "Write-disabled (columnWriteDisabled): sending this field is ignored (silent no-op)."
			if d, ok := p["description"].(string); ok {
				p["description"] = d + " " + note
			} else {
				p["description"] = note
			}
		}
		if uuid && n == "id" {
			return M{"type": "string", "format": "uuid"}
		}
		return p
	})
	disabled := ""
	if writeDisabled {
		disabled = "; marks `columnWriteDisabled` fields as read-only"
	}
	idNote := " `id` is a UUID; omit it to have the server generate one."
	if !uuid {
		idNote = " `id` is auto-increment and must not be sent."
	}
	return M{"type": "object", "properties": props, "required": required,
		"description": fmt.Sprintf("Write schema for table `%s` (excludes system-managed fields%s).%s", t.Name(), disabled, idNote)}
}
