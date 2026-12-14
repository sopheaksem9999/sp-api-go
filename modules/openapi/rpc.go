package openapi

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/sopheaksem9999/sp-api-go/modules/rpc"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

var (
	nonAlnum    = regexp.MustCompile(`[^A-Za-z0-9]`)
	paramInName = regexp.MustCompile(`\{([^}]+)\}`)
)

func methodName(f *rpc.Function) string {
	switch {
	case f.Title != "":
		return f.Title
	case f.Description != "":
		return f.Description
	}
	return SchemaName(f.Name)
}

func (g *generator) rpcResponses(f *rpc.Function) M {
	success := M{
		"type": "object",
		"properties": M{
			"success": M{"type": "boolean"}, "data": M{"type": "object"}, "meta": M{"type": "object"},
		},
	}
	if len(f.ResponseSchema) > 0 {
		success = f.ResponseSchema
	}
	return M{
		"200": response("Successful response", success),
		"400": rpcErrorResponse("Bad Request", "Bad request"),
		"401": rpcErrorResponse("Unauthorized", "Unauthorized"),
		"403": rpcErrorResponse("Forbidden", "Forbidden"),
		"404": rpcErrorResponse("Function not found", "Function not found"),
		"500": rpcErrorResponse("Internal Server Error", "Internal server error"),
	}
}

func requestBody(f *rpc.Function) M {
	body := M{"type": "object", "description": "Function parameters"}
	if len(f.PayloadSchema) > 0 {
		body = f.PayloadSchema
	}
	required := false
	if r, ok := f.PayloadSchema["required"].([]any); ok && len(r) > 0 {
		required = true
	}
	if r, ok := f.PayloadSchema["required"].([]string); ok && len(r) > 0 {
		required = true
	}
	return M{"required": required, "content": jsonContent(body)}
}

// schemaToQueryParameters is PHP schemaToQueryParameters.
func schemaToQueryParameters(s map[string]any) A {
	out := A{}
	props, _ := s["properties"].(map[string]any)
	requiredSet := map[string]bool{}
	switch r := s["required"].(type) {
	case []any:
		for _, n := range r {
			if str, ok := n.(string); ok {
				requiredSet[str] = true
			}
		}
	case []string:
		for _, n := range r {
			requiredSet[n] = true
		}
	}
	for _, name := range sortedKeys(props) {
		p, _ := props[name].(map[string]any)
		rest := M{}
		for k, v := range p {
			if k != "description" && k != "required" {
				rest[k] = v
			}
		}
		desc, _ := p["description"].(string)
		out = append(out, M{"name": name, "in": "query", "required": requiredSet[name], "description": desc, "schema": rest})
	}
	return out
}

func (g *generator) rpcPaths(paths M, tables []*schema.TableSchema) {
	if g.src.Dispatcher == nil {
		return
	}
	api, rpcPrefix := g.s.APIPrefix, g.s.RPCPrefix
	for _, f := range g.src.globalFunctions() {
		endpoint := "/" + api + "/" + f.Name
		if rpcPrefix != "" {
			endpoint = "/" + api + "/" + rpcPrefix + "/" + f.Name
		}
		if _, taken := paths[endpoint]; taken {
			continue
		}
		item := M{}
		public := f.OpenToGuests()
		for _, method := range f.Methods {
			ml := strings.ToLower(method)
			op := M{
				"tags": A{"RPC"}, "summary": "RPC - " + methodName(f), "description": methodName(f),
				"operationId": "globalRpc" + ucfirst(nonAlnum.ReplaceAllString(f.Name, "")) + ucfirst(ml),
				"responses":   g.rpcResponses(f),
				"security":    security(!public),
			}
			op = appendAuthDocs(op, "function", "isPublic", public, public, "sp-api global function `"+f.Name+"`", nil, false)
			switch ml {
			case "post", "put", "patch":
				op["requestBody"] = requestBody(f)
			case "get":
				if len(f.QuerySchema) > 0 {
					op["parameters"] = schemaToQueryParameters(f.QuerySchema)
				} else {
					op["parameters"] = A{paramsQuery()}
				}
			}
			item[ml] = op
		}
		paths[endpoint] = item
	}
	for _, t := range tables {
		for _, f := range g.src.Dispatcher.Functions(rpc.Table, t.Name()) {
			g.tableFunctionPath(paths, t, f)
		}
		for _, f := range g.src.TableFunctions[t.Name()] {
			g.tableFunctionPath(paths, t, f)
		}
	}
}

func paramsQuery() M {
	return M{"name": "params", "in": "query", "required": false,
		"description": "Function parameters as JSON string", "schema": M{"type": "string"}}
}

func (g *generator) tableFunctionPath(paths M, t *schema.TableSchema, f *rpc.Function) {
	api, rpcPrefix := g.s.APIPrefix, g.s.RPCPrefix
	endpoint := fmt.Sprintf("/%s/%s/%s", api, t.Name(), f.Name)
	if rpcPrefix != "" {
		endpoint = fmt.Sprintf("/%s/%s/%s/%s", api, t.Name(), rpcPrefix, f.Name)
	}
	if len(f.Segments) > 0 {
		for _, s := range f.Segments {
			endpoint += "/{" + s + "}"
		}
	}
	if _, taken := paths[endpoint]; taken {
		return
	}
	var pathParams A
	for _, m := range paramInName.FindAllStringSubmatch(endpoint[strings.Index(endpoint, f.Name):], -1) {
		pathParams = append(pathParams, M{"name": m[1], "in": "path", "required": true,
			"description": ucfirst(m[1]) + " parameter", "schema": M{"type": "string"}})
	}
	tenantParams := g.tenantHeaderParameters(t)
	formatted := formatName(t.Name())
	public := f.OpenToGuests()
	item := M{}
	for _, method := range f.Methods {
		ml := strings.ToLower(method)
		// PHP keeps the path parameters in the function key (`field-stats/{entityType}/...`)
		// and its operationId strips the braces and slashes.
		opName := strings.NewReplacer("{", "", "}", "", "/", "").Replace(strings.Join(append([]string{f.Name}, f.Segments...), "/"))
		op := M{
			"tags": A{formatted}, "summary": "RPC - " + methodName(f), "description": methodName(f),
			"operationId": "tableRpc" + ucfirst(t.Name()) + ucfirst(opName) + ucfirst(ml),
			"parameters":  append(A{}, tenantParams...),
			"responses":   g.rpcResponses(f),
			"security":    security(!public),
		}
		op = appendAuthDocs(op, "function", "isPublic", public, public, tableSource(t.Name()), nil, false)
		if len(pathParams) > 0 {
			op["parameters"] = append(op["parameters"].(A), pathParams...)
		}
		switch ml {
		case "post", "put", "patch":
			op["requestBody"] = requestBody(f)
		case "get":
			var q A
			if len(f.QuerySchema) > 0 {
				q = schemaToQueryParameters(f.QuerySchema)
			} else if len(pathParams) == 0 {
				q = A{paramsQuery()}
			}
			if len(q) > 0 {
				op["parameters"] = append(op["parameters"].(A), q...)
			}
		}
		item[ml] = op
	}
	paths[endpoint] = item
}
