package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/modules/mcp/protocol"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// tool is one MCP tool definition.
type tool struct {
	name, title, description string
	input, output            map[string]any
	// action is list, read, create, update, delete or schema.
	action      string
	annotations map[string]any
}

func (t tool) writes() bool {
	return t.action == "create" || t.action == "update" || t.action == "delete"
}

func (t tool) wire() map[string]any {
	out := map[string]any{
		"name": t.name, "description": t.description,
		"inputSchema": t.input, "outputSchema": t.output,
	}
	if t.title != "" {
		out["title"] = t.title
	}
	if len(t.annotations) > 0 {
		out["annotations"] = t.annotations
	}
	return out
}

func annotate(action string) map[string]any {
	readOnly, destructive, idempotent := true, false, false
	switch action {
	case "create":
		readOnly = false
	case "update", "delete":
		readOnly, destructive, idempotent = false, true, true
	}
	a := map[string]any{"readOnlyHint": readOnly}
	if !readOnly {
		a["destructiveHint"], a["idempotentHint"] = destructive, idempotent
	}
	a["openWorldHint"] = false
	return a
}

// obj builds a JSON-schema object.
func obj(props map[string]any, required ...string) map[string]any {
	out := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

var tenantSchema = map[string]any{
	"type": "string", "maxLength": 128,
	"description": "Optional assertion of the tenant you expect. It must match the tenant of the authenticated request; it can never select another tenant.",
}

const queryParamsList = "Filters are {column: 'operator.value'} pairs, e.g. {\"status\": \"eq.open\", \"total\": \"gte.100\"} (see filters[] on sp_api_get_endpoint for the operators each field supports). Supports 'limit' (the number of rows, recommended for AI queries), 'select', 'sortby', 'order'. To read many rows in order, page with 'cursor' (send '' for the first page, then the previous answer's meta.next_cursor) and 'per_page'. Do not nest a filter under a 'filter' key or use bracket syntax: pass the column name directly as the queryParams key. Values must be strings, numbers or booleans."

func dataOutput() map[string]any {
	return obj(map[string]any{"response": map[string]any{"type": "object"}}, "response")
}

func dataTool(action, table, description string, props map[string]any, required ...string) tool {
	return tool{
		name: action + "_" + table, title: strings.ToUpper(action[:1]) + action[1:] + " " + table,
		description: description, input: obj(props, required...), output: dataOutput(),
		action: action, annotations: annotate(action),
	}
}

var idSchema = map[string]any{"type": []string{"string", "integer"}, "maxLength": 128}

// actionEnabled says the table serves action at all (its own `disable` list).
func actionEnabled(t *schema.TableSchema, action string) bool {
	switch action {
	case "list", "read":
		return !t.IsDisabled(string(access.View))
	}
	return !t.IsDisabled(action)
}

// dataTools is the tools of every exposed table.
func (s *Server) dataTools() []tool {
	var out []tool
	for _, t := range s.Records.Tables().List() {
		name := t.Name()
		if !usableTableName(name) || s.reservedTable(name) {
			continue
		}
		if actionEnabled(t, "list") && s.Settings.Allows(t, "list") {
			out = append(out, dataTool("list", name, "List records from "+name, map[string]any{
				"queryParams": map[string]any{"type": "object", "description": queryParamsList, "additionalProperties": true},
				"tenantId":    tenantSchema,
			}))
		}
		if actionEnabled(t, "read") && s.Settings.Allows(t, "read") {
			out = append(out, dataTool("read", name, "Read a single record from "+name, map[string]any{
				"id":          idSchema,
				"queryParams": map[string]any{"type": "object", "description": "Query parameters (e.g., select)", "additionalProperties": true},
				"tenantId":    tenantSchema,
			}, "id"))
		}
		if s.Settings.ReadOnly {
			continue
		}
		hint := " Every payload key must be a real column or relationship alias from sp_api_get_endpoint (fields[]/includes[]): an invented or misspelled key is rejected with an error naming it, not silently dropped."
		if len(t.Relations()) > 0 {
			hint = " This table has relationships: call sp_api_get_endpoint first and check includes[].writable: writable relations can be nested directly in payload to write parent and related rows in a single call, instead of one request per table." + hint
		}
		if actionEnabled(t, "create") && s.Settings.Allows(t, "create") {
			out = append(out, dataTool("create", name, "Create a new record in "+name+"."+hint, map[string]any{
				"payload":     map[string]any{"type": "object", "additionalProperties": true},
				"queryParams": map[string]any{"type": "object", "additionalProperties": true},
				"tenantId":    tenantSchema,
			}, "payload"))
		}
		if actionEnabled(t, "update") && s.Settings.Allows(t, "update") {
			out = append(out, dataTool("update", name, "Update an existing record in "+name+". Only the keys sent in payload change; omitted fields keep their values (a partial update, though it is sent as PUT). There is no If-Match header over MCP: to detect a concurrent change on a table with a version column, send the version you read as expected_version in the payload (a stale one is a 409 conflict)."+hint, map[string]any{
				"id":          idSchema,
				"payload":     map[string]any{"type": "object", "additionalProperties": true},
				"queryParams": map[string]any{"type": "object", "additionalProperties": true},
				"tenantId":    tenantSchema,
			}, "id", "payload"))
		}
		if actionEnabled(t, "delete") && s.Settings.Allows(t, "delete") {
			out = append(out, dataTool("delete", name, "Delete a record from "+name, map[string]any{
				"id":          idSchema,
				"queryParams": map[string]any{"type": "object", "additionalProperties": true},
				"tenantId":    tenantSchema,
			}, "id"))
		}
	}
	return out
}

// tools is the catalog a caller with these scopes sees.
func (s *Server) tools(schemaOnly bool, scopes *Principal) []tool {
	all := schemaTools()
	if !schemaOnly {
		all = append(all, s.dataTools()...)
		all = append(all, s.attachmentTools()...)
		if names := s.planTools(scopes); len(names) != 0 {
			all = append(all, planDefinition(names, s.Settings.ReadPlan))
		}
	}
	granted := !schemaOnly && scopes != nil && scopes.Tenants != nil
	if granted {
		all = append(all, grantedTenantsTool())
	}
	out := all[:0:0]
	for _, t := range all {
		if !scopes.allowsTool(t.name) {
			continue
		}
		if scopes != nil {
			if t.writes() && !s.Settings.CanWrite(scopes) || !t.writes() && !s.Settings.CanRead(scopes) {
				continue
			}
			if at := attachmentTool(t.name); at != nil {
				if at.writes && !s.Settings.CanWriteAttachments(scopes) || !at.writes && !s.Settings.CanReadAttachments(scopes) {
					continue
				}
			}
		}
		if granted {
			t = selectingTenant(t, len(scopes.Tenants))
		}
		out = append(out, t)
	}
	return out
}

// resources are the schema://{table} documents of the exposed tables.
func (s *Server) resources(scopes *Principal) []any {
	out := []any{}
	if !s.Settings.CanRead(scopes) {
		return out
	}
	for _, t := range s.Records.Tables().List() {
		if !usableTableName(t.Name()) || s.reservedTable(t.Name()) || !s.Settings.Visible(t) || !scopes.allowsTable(t.Name()) {
			continue
		}
		out = append(out, map[string]any{
			"uri": "schema://" + t.Name(), "name": t.Name() + " Schema",
			"description": "Schema and configuration for " + t.Name(), "mimeType": "application/json",
		})
	}
	return out
}

func (s *Server) readResource(uri string, c caller) (any, error) {
	if !s.requireScope(c, false) {
		return nil, errForbidden
	}
	table, ok := strings.CutPrefix(uri, "schema://")
	if !ok || len(uri) > 160 {
		return nil, rpcErr(protocol.InternalError, "Invalid resource URI")
	}
	t, found := s.Records.Tables().Get(table)
	if !found || !usableTableName(table) || s.reservedTable(table) || !s.Settings.Visible(t) || !c.scopes.allowsTable(table) {
		return nil, rpcErr(protocol.InternalError, "Resource not found")
	}
	data := map[string]any{
		"table": t.Name(), "primaryKey": t.Key(), "softDeletes": t.HasSoftDeletes(),
		"hasTenantId": s.Records.TenantScoped(t),
		"isAuthRead":  t.RequiresAuthRead(), "isAuthWrite": t.RequiresAuthWrite(),
		"canRead": actionEnabled(t, "read"), "canCreate": actionEnabled(t, "create"),
		"canUpdate": actionEnabled(t, "update"), "canDelete": actionEnabled(t, "delete"),
	}
	text, _ := json.MarshalIndent(data, "", "  ")
	return map[string]any{"contents": []any{map[string]any{
		"uri": uri, "mimeType": "application/json", "text": string(text),
	}}}, nil
}

// callDataTool runs {list|read|create|update|delete}_{table} through the REST
// pipeline: the same decision, tenant scoping, hidden columns, triggers and
// after-commit effects.
func (s *Server) callDataTool(ctx context.Context, c caller, name string, args map[string]any) (*toolResult, error) {
	return s.callRecordTool(ctx, c, name, args, false)
}

func (s *Server) callRecordTool(ctx context.Context, c caller, name string, args map[string]any, bounded bool) (*toolResult, error) {
	fail := func(err error) (*toolResult, error) {
		if bounded {
			return nil, err
		}
		return s.failed(ctx, err)
	}

	word, table, ok := strings.Cut(name, "_")
	if !ok {
		return nil, errNoTool
	}
	switch word {
	case "list", "read", "create", "update", "delete":
	default:
		return nil, errNoTool
	}
	writes := word == "create" || word == "update" || word == "delete"
	if s.Settings.ReadOnly && writes {
		return nil, errNoTool
	}
	if !usableTableName(table) || s.reservedTable(table) {
		return nil, errNoTool
	}
	// An unknown table, one the table turns the action off for, and one agents may
	// not see are one answer: nothing tells them apart.
	t, found := s.Records.Tables().Get(table)
	if !found || !actionEnabled(t, word) || !s.Settings.Allows(t, word) {
		return nil, errNoTool
	}
	if !s.requireScope(c, writes) {
		return nil, errForbidden
	}
	action := map[string]access.Action{"list": access.View, "read": access.View, "create": access.Create, "update": access.Update, "delete": access.Delete}[word]
	if err := s.decideRecord(ctx, t, action, bounded); err != nil {
		return nil, err
	}

	for key := range args {
		switch key {
		case "id", "payload", "queryParams", "tenantId":
		default:
			// Client input is not echoed back.
			return errResult("Unknown argument(s). Accepted: id, payload, queryParams, tenantId."), nil
		}
	}
	var payload map[string]any
	if word == "create" || word == "update" {
		p, isObj := args["payload"].(map[string]any)
		if !isObj {
			return errResult("payload is required and must be an object."), nil
		}
		payload = crud.NormalizeInput(p).(map[string]any)
	}
	tenant, terr := s.resolveTenant(t, args, c)
	if terr != nil {
		return nil, terr
	}
	values, qerr := queryValues(args["queryParams"])
	if qerr != "" {
		return errResult("Invalid queryParams: " + qerr), nil
	}
	if terr := s.refuseUnscopedIncludes(t, values, tenant); terr != nil {
		return nil, terr
	}
	c.tenant = tenant
	caller, err := s.crudCaller(ctx, c, t)
	if err != nil {
		return fail(err)
	}

	var id string
	if word != "list" && word != "create" {
		var good bool
		if id, good = parseID(args["id"]); !good {
			return errResult("id is required and must be a string or an integer."), nil
		}
	}
	var data any
	meta := map[string]any{}
	switch word {
	case "list":
		if !bounded {
			s.capPaging(values)
		}
		page, err := s.Records.List(ctx, t, caller, values)
		if err != nil {
			return fail(err)
		}
		data = page.Rows
		if data == nil {
			data = []map[string]any{}
		}
		for k, v := range page.Meta {
			meta[k] = v
		}
	case "read":
		row, err := s.Records.Show(ctx, t, caller, id, values)
		if err != nil {
			return fail(err)
		}
		data = row
	case "create":
		row, err := s.Records.Create(ctx, t, caller, payload)
		if err != nil {
			return fail(err)
		}
		data = row
	case "update":
		row, err := s.Records.Update(ctx, t, caller, id, payload, "")
		if err != nil {
			return fail(err)
		}
		data = row
	case "delete":
		n, err := s.Records.Delete(ctx, t, caller, id)
		if err != nil {
			return fail(err)
		}
		data = map[string]any{"deleted": n}
	}
	env := s.envelope(ctx, data, meta)
	if writes {
		env = s.boundWrite(ctx, t, env, data)
	}
	return okResult(map[string]any{"response": env}, env), nil
}

func (s *Server) envelope(ctx context.Context, data any, meta map[string]any) map[string]any {
	m := make(map[string]any, len(meta)+1)
	for k, v := range meta {
		m[k] = v
	}
	m["timestamp"] = nowUTC(ctx)
	return map[string]any{"success": true, "error_code": 0, "data": data, "meta": m}
}

// boundWrite keeps a committed write reported as a success even when its record
// would not fit in a result: the record is replaced by its key and flagged, so a
// model is never told to "narrow" a change that already happened (and then
// retries it).
func (s *Server) boundWrite(ctx context.Context, t *schema.TableSchema, env map[string]any, data any) map[string]any {
	wire := okResult(map[string]any{"response": env}, env).wire()
	if b, err := json.Marshal(wire); err == nil && len(b) <= s.Settings.MaxResult {
		return env
	}
	short := map[string]any{}
	if row, ok := data.(map[string]any); ok {
		if id, has := row[t.Key()]; has {
			short[t.Key()] = id
		}
		for k, v := range row {
			if children, isList := v.([]map[string]any); isList {
				ids := []any{}
				for _, ch := range children {
					if cid, has := ch["id"]; has {
						ids = append(ids, map[string]any{"id": cid})
					}
				}
				if len(ids) > 0 {
					short[k] = ids
				}
			}
		}
	}
	return s.envelope(ctx, short, map[string]any{
		"truncated": true,
		"note":      "The change was applied. The record is too large to return here; read it with select to see fields.",
	})
}

// failed maps a service error to the MCP answer: 401 and 403 are JSON-RPC
// errors, a refusal is an isError result, and a server fault says nothing about
// its cause (SQL, paths, disk names).
func (s *Server) failed(ctx context.Context, err error) (*toolResult, error) {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return nil, pe
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return nil, err
	}
	var env *envelope.Error
	if !errors.As(err, &env) || env.Status >= http.StatusInternalServerError {
		slog.ErrorContext(ctx, "sp-api: mcp tool failed", "error", err)
		return errResult(genericFailure), nil
	}
	switch env.Status {
	case http.StatusUnauthorized:
		return nil, errUnauthenticated
	case http.StatusForbidden:
		return nil, errForbidden
	case http.StatusUnprocessableEntity:
		if len(env.Errors) > 0 {
			return errResult(clip("Validation failed: "+compactJSON(env.Errors), maxErrorText)), nil
		}
	case http.StatusConflict:
		current := ""
		if rec, ok := env.Errors["current_record"]; ok {
			current = " Current record: " + compactJSON(rec)
		}
		return errResult(clip(fmt.Sprintf("%s (HTTP 409)%s", env.Message, current), maxErrorText)), nil
	}
	return errResult(clip(fmt.Sprintf("%s (HTTP %d)", env.Message, env.Status), maxErrorText)), nil
}

// resolveTenant is the tenant of the call: the caller's, never an argument's. A
// tenantId argument is only an assertion and must agree; a tenant-scoped table
// without a tenant is refused rather than widened to every tenant.
func (s *Server) resolveTenant(t *schema.TableSchema, args map[string]any, c caller) (string, *protocol.Error) {
	resolved := c.tenant
	if raw, has := args["tenantId"]; has && raw != nil {
		var claimed string
		switch v := raw.(type) {
		case string:
			claimed = strings.TrimSpace(v)
		case json.Number:
			claimed = v.String()
		default:
			return "", rpcErr(protocol.Unauthenticated, "The tenantId argument must be a scalar value.")
		}
		if claimed != "" && claimed != resolved {
			return "", rpcErr(protocol.Unauthenticated, "The tenantId argument does not match the authenticated tenant context.")
		}
	}
	if resolved == "" && s.Records.TenantScoped(t) {
		return "", rpcErr(protocol.Unauthenticated, "Tenant context is required for "+t.Name()+" but none was resolved from the request.")
	}
	return resolved, nil
}

// refuseUnscopedIncludes: a table that is not tenant-scoped can still embed rows
// of one that is. With no tenant those rows would come back for every tenant, so
// asking for them is refused.
func (s *Server) refuseUnscopedIncludes(t *schema.TableSchema, values url.Values, tenant string) *protocol.Error {
	if !s.Tenancy || tenant != "" {
		return nil
	}
	wanted := map[string]bool{}
	for key, vals := range values {
		if key == "select" || key == "with" || key == "include" {
			for _, v := range vals {
				for _, tok := range strings.FieldsFunc(v, func(r rune) bool {
					return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
				}) {
					wanted[tok] = true
				}
			}
		}
		if rel, _, cut := strings.Cut(key, "."); cut {
			wanted[rel] = true
		}
	}
	var used []string
	for _, rel := range t.Relations() {
		if !wanted[rel.Name] {
			continue
		}
		if target, ok := s.Records.Tables().Get(rel.Table); ok && target.Tenant() != "" {
			used = append(used, rel.Name)
		}
	}
	if len(used) == 0 {
		return nil
	}
	sort.Strings(used)
	return rpcErr(protocol.Unauthenticated, "Tenant context is required to include "+strings.Join(used, ", ")+", but none was resolved from the request.")
}

// parseID reads the id argument: a non-blank string up to 128 bytes, or an
// integer.
func parseID(v any) (string, bool) {
	switch x := v.(type) {
	case json.Number:
		if _, err := x.Int64(); err == nil {
			return x.String(), true
		}
	case string:
		if s := strings.TrimSpace(x); s != "" && len(x) <= 128 {
			return s, true
		}
	}
	return "", false
}

const (
	maxQueryKeys   = 64
	maxQueryValue  = 2048
	maxQueryString = 8192
)

// queryValues turns the queryParams argument (an object of scalars, or a query
// string) into URL values. Null values are dropped; arrays and objects are
// refused. The second result is the reason, "" for none.
func queryValues(v any) (url.Values, string) {
	values := url.Values{}
	switch q := v.(type) {
	case nil:
		return values, ""
	case string:
		if len(q) > maxQueryString {
			return nil, "the query string is too long"
		}
		parsed, err := url.ParseQuery(strings.TrimPrefix(q, "?"))
		if err != nil {
			return nil, "the query string is malformed"
		}
		if len(parsed) > maxQueryKeys {
			return nil, "too many parameters"
		}
		return parsed, ""
	case map[string]any:
		if len(q) > maxQueryKeys {
			return nil, "too many parameters"
		}
		for key, val := range q {
			if key == "" || len(key) > 128 {
				return nil, "a parameter name is empty or too long"
			}
			var text string
			switch x := val.(type) {
			case nil:
				continue
			case string:
				text = x
			case json.Number:
				text = x.String()
			case bool:
				text = strconv.FormatBool(x)
			default:
				return nil, "every value must be a string, number or boolean"
			}
			if len(text) > maxQueryValue {
				return nil, "a value is too long"
			}
			values.Set(key, text)
		}
		return values, ""
	}
	return nil, "expected an object"
}

// capPaging makes `limit` the page size (PHP: the first N rows), capped at
// SP_MCP_MAX_PER_PAGE, and caps an explicit per_page the same way.
func (s *Server) capPaging(values url.Values) {
	max := s.Settings.MaxPerPage
	if raw, has := values["limit"]; has {
		n, err := strconv.Atoi(strings.TrimSpace(raw[len(raw)-1]))
		values.Del("limit")
		values.Del("per_page")
		if err == nil && n > 0 {
			values.Set("per_page", strconv.Itoa(min(n, max)))
		}
		return
	}
	if raw := values.Get("per_page"); raw != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > max {
			values.Set("per_page", strconv.Itoa(max))
		}
	}
}
