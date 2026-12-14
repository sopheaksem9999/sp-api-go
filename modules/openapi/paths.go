package openapi

import (
	"fmt"
	"strings"

	"github.com/sopheaksem9999/sp-api-go/schema"
)

func (g *generator) tenantHeaderParameters(t *schema.TableSchema) A {
	if !g.s.TenantEnabled || t.Tenant() == "" {
		return A{}
	}
	return A{g.tenantHeaderParameter()}
}

func (g *generator) tenantHeaderParameter() M {
	return M{
		"name": g.s.TenantHeader, "in": "header", "required": true, "schema": M{"type": "string"},
		"description": fmt.Sprintf("Tenant identifier header. Used to filter records by `%s` when multi-tenant mode is enabled.", g.s.TenantColumn),
	}
}

func (g *generator) pathIDParameter() M {
	if g.s.IDType == "integer" {
		return M{"name": "id", "in": "path", "required": true,
			"schema":      M{"type": "integer", "format": "int64"},
			"description": "Primary key of the record (auto-increment integer; governed by `record.id_type`)."}
	}
	return M{"name": "id", "in": "path", "required": true,
		"schema":      M{"type": "string", "format": "uuid"},
		"description": "Primary key of the record (UUID string; governed by `record.id_type`)."}
}

func appendNote(op M, note string) M {
	d, _ := op["description"].(string)
	if d == "" {
		op["description"] = note
	} else {
		op["description"] = d + "\n\n" + note
	}
	return op
}

// appendAuthDocs is PHP appendAuthDocs: the Authorization block of the
// description and the machine-readable `x-sp-auth`.
func appendAuthDocs(op M, mode, flag string, flagValue, public bool, source string, permissions []string, tenant bool) M {
	modeLabel := mode + " auth"
	if mode == "function" {
		modeLabel = "function call"
	}
	fv := "false"
	if flagValue {
		fv = "true"
	}
	var lines []string
	if public {
		lines = append(lines, fmt.Sprintf("**Authorization:** Public — no authentication required (`%s=%s` in %s)", flag, fv, source))
	} else {
		lines = append(lines, fmt.Sprintf("**Authorization:** Bearer token required — %s (`%s=%s` in %s)", modeLabel, flag, fv, source))
	}
	scopes := A{}
	if len(permissions) > 0 {
		quoted := make([]string, len(permissions))
		for i, p := range permissions {
			quoted[i] = "`" + p + "`"
			scopes = append(scopes, p)
		}
		lines = append(lines, "**Permission scope(s):** "+strings.Join(quoted, ", "))
	}
	op = appendNote(op, strings.Join(lines, "\n"))
	auth := "bearer"
	if public {
		auth = "public"
	}
	op["x-sp-auth"] = M{
		"auth": auth, "mode": mode, "flag": flag, "flag_value": flagValue, "public": public,
		"permissions": scopes, "middleware": A{}, "tenant": tenant, "source": source,
	}
	return op
}

func tableSource(name string) string { return "sp-api table `" + name + "`" }

func (g *generator) tableOperationDocs(op M, t *schema.TableSchema, action string, isRead, tenant bool) M {
	flag, value := "isAuthWrite", t.RequiresAuthWrite()
	mode := "write"
	if isRead {
		flag, value, mode = "isAuthRead", t.RequiresAuthRead(), "read"
	}
	permAction := action
	if action == "list" || action == "show" {
		permAction = "read"
	}
	var perms []string
	if names, ok := t.PermissionOverride(permAction); ok {
		for _, n := range names {
			if n = strings.TrimSpace(n); n != "" {
				perms = append(perms, n)
			}
		}
	}
	return appendAuthDocs(op, mode, flag, value, !value, tableSource(t.Name()), perms, tenant)
}

func (g *generator) paginationDefaultNote() string {
	return fmt.Sprintf("**Pagination:** Default mode: `%s` (config `record.pagination.default_mode`); cursor pagination via `cursor` parameter (default cursor column `%s`).",
		g.s.PaginationMode, g.s.CursorColumn)
}

func (g *generator) paginationParameters() A {
	skip := g.s.SkipTotalDefault
	skipText := "false"
	if skip {
		skipText = "true"
	}
	return A{
		M{"name": "page", "in": "query", "required": false,
			"description": "Page number (offset pagination, default: 1). Not used when `cursor` is provided.",
			"schema":      M{"type": "integer", "minimum": 1, "default": 1}},
		M{"name": "per_page", "in": "query", "required": false,
			"description": fmt.Sprintf("Items per page (default: %d, max: %d)", g.s.DefaultPerPage, g.s.PerPageMax),
			"schema":      M{"type": "integer", "minimum": 1, "maximum": g.s.PerPageMax, "default": g.s.DefaultPerPage}},
		M{"name": "cursor", "in": "query", "required": false,
			"description": "Cursor value for cursor-based pagination. When present, `page` is ignored. See [pagination docs](#description/-pagination).",
			"schema":      M{"type": "string"}},
		M{"name": "direction", "in": "query", "required": false,
			"description": "Cursor direction (default: `next`). Only used with `cursor`.",
			"schema":      M{"type": "string", "enum": A{"next", "prev"}, "default": "next"}},
		M{"name": "cursor_column", "in": "query", "required": false,
			"description": fmt.Sprintf("Column to use for cursor pagination. Defaults to the column the list is sorted by (whatever `sortby` resolves to — `created_at` when the table has one, otherwise the primary key), so the cursor always continues the applied ordering. Falls back to the configured `%s` when neither applies.", g.s.CursorColumn),
			"schema":      M{"type": "string"}},
		M{"name": "total", "in": "query", "required": false,
			"description": "Include total count metadata. Use `total=false` to skip the COUNT(*) query for performance, or `total=true` to include totals even when `pagination.skip_total_default=true`. Only boolean-like values are treated as this control; non-boolean values such as `total=gte.100` remain normal column filters.",
			"schema":      M{"type": "boolean", "default": !skip}},
		M{"name": "skip_total", "in": "query", "required": false, "deprecated": true,
			"description": "Legacy alias for `total=false`. Skip the total count query for performance (default: " + skipText + ", configurable via `pagination.skip_total_default`).",
			"schema":      M{"type": "boolean", "default": skip}},
	}
}

func visibleColumns(t *schema.TableSchema) []string {
	var out []string
	for _, c := range t.Columns() {
		if !t.IsHidden(c.Name) && !c.Info.Undocumented {
			out = append(out, c.Name)
		}
	}
	return out
}

func columnFilterExample(dbType string) string {
	switch dbType {
	case "integer", "bigint", "smallint", "tinyint", "int", "decimal", "float", "double", "numeric", "unsigned":
		return "gte.100"
	case "datetime", "date", "timestamp", "time":
		return "gte.2026-01-01"
	case "boolean", "bool":
		return "eq.true"
	}
	return "eq.value"
}

func (g *generator) queryShapeParameters(t *schema.TableSchema) A {
	selectExample := "*"
	if rels := t.Relations(); len(rels) > 0 {
		selectExample = "*," + rels[0].Name + "(*)"
	}
	sortSchema := M{"type": "string"}
	if cols := visibleColumns(t); len(cols) > 0 {
		enum := make(A, len(cols))
		for i, c := range cols {
			enum[i] = c
		}
		sortSchema = M{"type": "string", "enum": enum}
	}
	search := "Search across this table's configured searchable fields (none configured)."
	if s := t.SearchColumns(); len(s) > 0 {
		search = "Search across this table's configured searchable fields: " + strings.Join(s, ", ") + "."
	}
	return A{
		M{"name": "select", "in": "query", "required": false,
			"description": "Comma-separated columns to return. Embed relationships with parentheses: `relation(cols)`. Use `*` for all main-table columns.",
			"schema":      M{"type": "string"}, "example": selectExample},
		M{"name": "sortby", "in": "query", "required": false, "description": "Column to sort by.", "schema": sortSchema},
		M{"name": "order", "in": "query", "required": false, "description": "Sort direction.",
			"schema": M{"type": "string", "enum": A{"asc", "desc"}, "default": "desc"}},
		M{"name": "search", "in": "query", "required": false, "description": search, "schema": M{"type": "string"}},
		M{"name": "lazy", "in": "query", "required": false,
			"description": "Defer query execution for performance: filters are stored and executed only when the query actually runs (batching + caching). Use `lazy=true` for large datasets or complex multi-filter queries.",
			"schema":      M{"type": "boolean", "enum": A{true, false}, "default": false}},
	}
}

func (g *generator) columnFilterParameters(t *schema.TableSchema) A {
	out := A{}
	for _, name := range visibleColumns(t) {
		out = append(out, M{
			"name": name, "in": "query", "required": false,
			"description": fmt.Sprintf("Filter value for `%s`; use `{operator}.{value}` syntax.", name),
			"schema":      M{"type": "string"},
			"example":     columnFilterExample(t.ColumnInfoOf(name).DBType),
		})
	}
	return out
}

func relationshipDescription(t *schema.TableSchema) string {
	rels := t.Relations()
	if len(rels) == 0 {
		return ""
	}
	var arrayRows, fkRows []string
	for _, r := range rels {
		switch r.Kind {
		case schema.KindBelongsTo:
			fk := r.ForeignKey
			if fk == "" {
				fk = strings.TrimRight(r.Name, "s") + "_id"
			}
			fkRows = append(fkRows, fmt.Sprintf("| `%s` | `%s` |", r.Name, fk))
		case schema.KindHasMany, schema.KindBelongsToMany:
			arrayRows = append(arrayRows, fmt.Sprintf("| `%s` | `%s` | `array<id|object>` |", r.Name, r.Kind))
		}
	}
	lines := []string{"**Relationship payload guide (write endpoints):**"}
	if len(arrayRows) > 0 {
		lines = append(lines, "**Array relationship keys accepted in payload:**", "| Alias | Type | Payload shape |", "|---|---|---|")
		lines = append(lines, arrayRows...)
	} else {
		lines = append(lines, "- Array relationship keys accepted in payload: _none_")
	}
	lines = append(lines, "")
	if len(fkRows) > 0 {
		lines = append(lines, "**FK relationship input (belongsTo):**", "| Relationship alias | Use scalar FK field |", "|---|---|")
		lines = append(lines, fkRows...)
	} else {
		lines = append(lines, "- FK relationship input (belongsTo): _none_")
	}
	lines = append(lines, "",
		"**Payload examples:**",
		"- FK (belongsTo): `{\"customer_id\": 10}`",
		"- hasMany: `{\"items\": [{\"name\":\"Line A\"},{\"id\": 15,\"_delete\": true}]}`",
		"- belongsToMany/morphToMany: `{\"roles\": [1, {\"id\": 2}]}`",
		"- Full relationship type examples: [Relationship Write Payload Guide](#relationship-write-payload-guide)",
		"",
		"**Unknown fields are rejected:** every top-level payload key must be a real column or one of the relationship aliases above — an invented or misspelled key returns `422` naming it and listing the valid columns/relationships, instead of being silently dropped.",
		"",
		"These rules align with docs/api-documentation.md relationship sections.")
	return strings.Join(lines, "\n")
}

func listMetaProperties() M {
	return M{
		"request_id":    M{"type": "string"},
		"total":         M{"type": "integer", "description": "Total records. Omitted when total=false or skip_total=true."},
		"per_page":      M{"type": "integer"},
		"current_page":  M{"type": "integer", "description": "Current page (offset pagination). Omitted during cursor pagination."},
		"last_page":     M{"type": "integer", "description": "Last page number (offset pagination). Omitted during cursor pagination, total=false, or skip_total=true."},
		"from":          M{"type": "integer", "description": "Starting record number (offset pagination). Omitted during cursor pagination, total=false, or skip_total=true."},
		"to":            M{"type": "integer", "description": "Ending record number (offset pagination). Omitted during cursor pagination, total=false, or skip_total=true."},
		"cursor":        M{"type": "string", "description": "Next cursor value (cursor pagination). Omitted during offset pagination."},
		"direction":     M{"type": "string", "description": "Cursor direction (cursor pagination). Omitted during offset pagination."},
		"cursor_column": M{"type": "string", "description": "Cursor column used (cursor pagination). Omitted during offset pagination."},
		"first_cursor":  M{"type": "string", "description": "Cursor to jump to first page (cursor pagination). Omitted when total=false or skip_total=true."},
		"last_cursor":   M{"type": "string", "description": "Cursor to jump to last page (cursor pagination). Omitted when total=false or skip_total=true."},
	}
}

func bodyRef(name string) M {
	return M{"required": true, "content": jsonContent(ref(name))}
}

func nonEmpty(a A) bool { return len(a) > 0 }

func (g *generator) tablePaths(paths M, t *schema.TableSchema) {
	name := t.Name()
	formatted := formatName(name)
	sn := SchemaName(name)
	schemaRef, schemaRead, schemaWrite := ref(sn), ref(sn+"Read"), ref(sn+"Write")
	tenantParams := g.tenantHeaderParameters(t)
	canRead := true
	canCreate, canUpdate, canDelete := !t.IsDisabled("create"), !t.IsDisabled("update"), !t.IsDisabled("delete")
	canUpsert := canCreate && canUpdate
	tenantScoped := t.Tenant() != ""
	relDesc := relationshipDescription(t)
	base := "/" + g.s.APIPrefix + "/" + name

	getParams := append(append(g.paginationParameters(), g.queryShapeParameters(t)...), g.columnFilterParameters(t)...)

	item := M{}
	if nonEmpty(tenantParams) {
		item["parameters"] = tenantParams
	}
	if canRead {
		get := M{
			"tags": A{formatted}, "summary": "List " + formatted,
			"description": "Retrieve " + formatted + " records with comprehensive query capabilities:\n\n**Advanced Filtering:** Multiple operators ([Filter](#description/-getting-started))\n\n" + relDesc,
			"parameters":  getParams,
			"responses": M{"200": response("Successful response", envelope200(
				M{"type": "array", "items": schemaRead},
				M{"type": "object", "properties": listMetaProperties()}))},
			"security": security(t.RequiresAuthRead()),
		}
		if g.s.FilterDocumentationURL != "" {
			get["externalDocs"] = M{"description": "Filter syntax and supported operators", "url": g.s.FilterDocumentationURL}
		}
		get = appendNote(g.tableOperationDocs(get, t, "list", true, tenantScoped), g.paginationDefaultNote())
		item["get"] = get
	}
	if canCreate {
		post := M{
			"tags": A{formatted}, "summary": "Create " + formatted,
			"description": "Create a new " + formatted + " record with comprehensive validation:\n\n**Advanced Validation:** Multiple rules ([Validation](#description/-getting-started))\n\n" + relDesc,
			"requestBody": bodyRef(sn + "Write"),
			"responses":   M{"201": response("Created", envelope200(schemaRef, metaWithRequestID()))},
			"security":    security(t.RequiresAuthWrite()),
		}
		item["post"] = g.tableOperationDocs(post, t, "create", false, tenantScoped)
	}
	if _, hasGet := item["get"]; hasGet || item["post"] != nil {
		paths[base] = item
	}

	matchOn := M{"name": "match_on", "in": "query", "required": true,
		"description": "Comma-separated list of columns to use for matching records (e.g. \"sku,name\")",
		"schema":      M{"type": "string"}}
	if canUpsert {
		upsert := M{
			"tags": A{formatted}, "summary": "Upsert " + formatted,
			"description": "Create or update a " + formatted + " record based on match_on columns.\n\n" + relDesc,
			"requestBody": bodyRef(sn + "Write"),
			"responses": M{
				"200": response("Upserted", envelope200(schemaRef, metaWithRequestID())),
				"400": validationResponse400(),
			},
			"security": security(t.RequiresAuthWrite()),
		}
		paths[base+"/upsert"] = M{
			"parameters": append(append(A{}, tenantParams...), matchOn),
			"post":       g.tableOperationDocs(upsert, t, "upsert", false, tenantScoped),
		}
		bulkUpsert := M{
			"tags": A{formatted}, "summary": "Bulk Upsert " + formatted,
			"description": "Bulk create or update " + formatted + " records based on match_on columns.\n\n" + relDesc,
			"requestBody": M{"required": true, "content": jsonContent(M{"type": "array", "items": schemaWrite})},
			"responses": M{
				"200": response("Bulk Upserted", envelope200(
					M{"type": "object", "properties": M{"count": M{"type": "integer"}}},
					M{"type": "object", "properties": M{"request_id": M{"type": "string"}, "total": M{"type": "integer"}}})),
				"400": validationResponse400(),
			},
			"security": security(t.RequiresAuthWrite()),
		}
		paths[base+"/bulk/upsert"] = M{
			"parameters": append(append(A{}, tenantParams...), matchOn),
			"post":       g.tableOperationDocs(bulkUpsert, t, "bulk_upsert", false, tenantScoped),
		}
	}
	if g.s.BulkOperations && t.AllowsBulk() {
		type bulkOp struct {
			op, label, key string
			item           any
			on             bool
		}
		for _, b := range []bulkOp{
			{"create", "Create", "data", schemaWrite, canCreate},
			{"update", "Update", "data", schemaWrite, canUpdate},
			{"delete", "Delete", "ids", M{"type": "object"}, canDelete},
		} {
			if !b.on {
				continue
			}
			post := g.bulkOperationDocs(formatted, b.label, b.key, b.item, t.RequiresAuthWrite())
			paths[base+"/bulk/"+b.op] = M{
				"parameters": append(A{}, tenantParams...),
				"post":       g.tableOperationDocs(post, t, "bulk_"+b.op, false, tenantScoped),
			}
		}
	}

	idItem := M{"parameters": append(A{g.pathIDParameter()}, tenantParams...)}
	if canRead {
		get := M{
			"tags": A{formatted}, "summary": fmt.Sprintf("Get %s by ID", formatted),
			"responses": M{
				"200": response("Successful response", envelope200(schemaRead, metaWithRequestID())),
				"404": notFoundResponse(true),
			},
			"security": security(t.RequiresAuthRead()),
		}
		idItem["get"] = g.tableOperationDocs(get, t, "show", true, tenantScoped)
	}
	if canUpdate {
		put := M{
			"tags": A{formatted}, "summary": "Update " + formatted,
			"description": "Update an existing " + formatted + " record with comprehensive validation:\n\n**Advanced Validation:** Multiple rules ([Validation](#description/-getting-started))\n\n" + relDesc,
			"requestBody": bodyRef(sn + "Write"),
			"responses": M{
				"200": response("Updated", M{
					"type": "object",
					"properties": M{
						"success": M{"type": "boolean", "example": true},
						"data":    schemaRef,
						"meta":    metaWithRequestID(),
					},
					"required": A{"success", "data", "meta"},
				}),
				"404": notFoundResponse(false),
			},
			"security": security(t.RequiresAuthWrite()),
		}
		put = g.tableOperationDocs(put, t, "update", false, tenantScoped)
		if v := t.Version(); v != "" {
			responses := put["responses"].(M)
			responses["409"] = response("Version conflict: `expected_version` no longer matches the stored `"+v+"`. `errors.current_record` holds the stored row.", M{
				"type": "object",
				"properties": M{
					"success":    M{"type": "boolean", "example": false},
					"error_code": M{"type": "integer", "example": 10016},
					"message":    M{"type": "string"},
					"errors":     M{"type": "object", "properties": M{"current_record": M{"type": "object"}}},
					"meta":       metaWithRequestID(),
				},
			})
			responses["412"] = response("The `If-Match` header cannot be used: it must be one strong ETag of the form `\"3\"` (the version read) or `*`. Nothing is written.", M{
				"type": "object",
				"properties": M{
					"success": M{"type": "boolean", "example": false},
					"message": M{"type": "string"},
					"meta":    metaWithRequestID(),
				},
			})
		}
		idItem["put"] = put
		patch := deepCopy(put).(M)
		patch["summary"] = patch["summary"].(string) + " (partial)"
		idItem["patch"] = patch
	}
	if canDelete {
		del := M{
			"tags": A{formatted}, "summary": "Delete " + formatted,
			"description": fmt.Sprintf("Delete an existing %s record.", formatted),
			"responses": M{
				"200": response("Deleted", M{
					"type": "object",
					"properties": M{
						"success": M{"type": "boolean", "example": true},
						"data":    M{"type": "object", "properties": M{"deleted": M{"type": "integer", "example": 1}}},
						"meta":    metaWithRequestID(),
					},
					"required": A{"success", "data", "meta"},
				}),
				"404": notFoundResponse(false),
			},
			"security": security(t.RequiresAuthWrite()),
		}
		idItem["delete"] = g.tableOperationDocs(del, t, "delete", false, tenantScoped)
	}
	hasOperation := false
	for k := range idItem {
		if k != "parameters" {
			hasOperation = true
		}
	}
	if hasOperation {
		paths[base+"/{id}"] = idItem
	}
	if canUpdate && t.HasSoftDeletes() && !t.IsDisabled("restore") {
		restore := M{
			"tags": A{formatted}, "summary": "Restore " + formatted,
			"description": fmt.Sprintf("Restore a deleted %s record.", formatted),
			"responses": M{
				"200": response("Restored", M{"type": "object", "properties": M{"message": M{"type": "string", "example": "Record restored successfully"}}}),
				"404": notFoundResponse(false),
			},
			"security": security(t.RequiresAuthWrite()),
		}
		paths[base+"/{id}/restore"] = M{
			"parameters": A{g.pathIDParameter()},
			"post":       g.tableOperationDocs(restore, t, "restore", false, tenantScoped),
		}
	}
	if canDelete {
		force := M{
			"tags": A{formatted}, "summary": "Force delete " + formatted,
			"description": fmt.Sprintf("Force delete an existing %s record.", formatted),
			"responses": M{
				"200": response("Deleted", M{
					"type": "object",
					"properties": M{
						"success": M{"type": "boolean", "example": true},
						"data":    M{"type": "object", "properties": M{"deleted": M{"type": "integer", "example": 1}}},
						"meta":    metaWithRequestID(),
					},
					"required": A{"success", "data", "meta"},
				}),
				"404": response("Not Found", M{"type": "object", "properties": M{"message": M{"type": "string", "example": "Record not found"}}}),
			},
			"security": security(t.RequiresAuthWrite()),
		}
		paths[base+"/{id}/force"] = M{
			"parameters": A{g.pathIDParameter()},
			"delete":     g.tableOperationDocs(force, t, "force_delete", false, tenantScoped),
		}
	}
}

func (g *generator) bulkOperationDocs(formatted, label, key string, item any, isAuthWrite bool) M {
	bare := M{"type": "array", "items": item}
	envelope := M{"type": "object", "properties": M{key: bare}, "required": A{key}}
	return M{
		"tags": A{formatted}, "summary": "Bulk " + label + " " + formatted,
		"description": fmt.Sprintf("Bulk %s %s records in one request. Send a bare JSON array or the wrapped form {\"%s\": [...]}; both are accepted.",
			strings.ToLower(label), formatted, key),
		"requestBody": M{"required": true, "content": jsonContent(M{"oneOf": A{envelope, bare}})},
		"responses": M{
			"200": response("Bulk "+label+"d", M{
				"type": "object",
				"properties": M{
					"success":    M{"type": "boolean", "example": true},
					"error_code": M{"type": "integer", "example": 0},
					"data":       M{"type": "array", "items": M{"type": "object"}},
					"meta": M{"type": "object", "properties": M{
						"request_id": M{"type": "string"}, "affected": M{"type": "integer"}}},
				},
				"required": A{"success", "error_code", "data", "meta"},
			}),
			"422": response("Validation error", M{
				"type": "object",
				"properties": M{
					"success":    M{"type": "boolean", "example": false},
					"error_code": M{"type": "integer", "example": 10004},
					"message":    M{"type": "string", "example": "Validation failed"},
					"errors":     M{"type": "object"},
					"meta":       metaWithRequestID(),
				},
				"required": A{"success", "error_code", "message", "meta"},
			}),
		},
		"security": security(isAuthWrite),
	}
}
