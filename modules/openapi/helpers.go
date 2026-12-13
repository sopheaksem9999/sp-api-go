package openapi

import (
	"sort"
	"strings"
	"unicode"
)

// M and A keep the document literals short.
type (
	M = map[string]any
	A = []any
)

// ucwords is PHP ucwords with the default delimiters.
func ucwords(s string) string {
	var b strings.Builder
	start := true
	for _, r := range s {
		if start {
			b.WriteRune(unicode.ToUpper(r))
		} else {
			b.WriteRune(r)
		}
		start = r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == '\f' || r == '\v'
	}
	return b.String()
}

// SchemaName is PHP OpenApiService::schemaName: the component name of a table.
// The JS typegen derives table names from the same function.
func SchemaName(table string) string {
	return strings.NewReplacer("-", "_", " ", "_").Replace(ucwords(strings.ToLower(table)))
}

// formatName is `ucwords(str_replace('_', ' ', $name))`: tags and summaries.
func formatName(name string) string { return ucwords(strings.ReplaceAll(name, "_", " ")) }

func ucfirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

func ref(name string) M { return M{"$ref": "#/components/schemas/" + name} }

func security(requiresAuth bool) A {
	if requiresAuth {
		return A{M{"bearerAuth": A{}}}
	}
	return A{}
}

func jsonContent(schema any) M {
	return M{"application/json": M{"schema": schema}}
}

func response(description string, schema any) M {
	return M{"description": description, "content": jsonContent(schema)}
}

func metaWithRequestID() M {
	return M{"type": "object", "properties": M{"request_id": M{"type": "string"}}}
}

// envelope200 is the common `{success, error_code, data, meta}` success schema.
func envelope200(data any, meta any) M {
	return M{
		"type": "object",
		"properties": M{
			"success":    M{"type": "boolean", "example": true},
			"error_code": M{"type": "integer", "example": 0},
			"data":       data,
			"meta":       meta,
		},
		"required": A{"success", "error_code", "data", "meta"},
	}
}

func errorsMap() M {
	return M{"type": "object", "additionalProperties": M{"type": "array", "items": M{"type": "string"}}}
}

func notFoundResponse(full bool) M {
	props := M{
		"success": M{"type": "boolean", "example": false},
		"message": M{"type": "string", "example": "Record not found"},
		"errors":  errorsMap(),
		"meta":    metaWithRequestID(),
	}
	required := A{"success", "message", "errors", "meta"}
	if full {
		props["error_code"] = M{"type": "integer", "example": 10009}
		required = A{"success", "error_code", "message", "errors", "meta"}
	}
	return response("Not Found", M{"type": "object", "properties": props, "required": required})
}

func rpcErrorResponse(description, message string) M {
	return response(description, M{
		"type": "object",
		"properties": M{
			"success": M{"type": "boolean", "example": false},
			"message": M{"type": "string", "example": message},
			"errors":  errorsMap(),
			"meta":    metaWithRequestID(),
		},
		"required": A{"success", "message", "errors", "meta"},
	})
}

func validationResponse400() M {
	return response("Validation Error", M{
		"type": "object",
		"properties": M{
			"success":    M{"type": "boolean", "example": false},
			"error_code": M{"type": "integer", "example": 10004},
			"message":    M{"type": "string", "example": "Validation failed"},
			"errors":     errorsMap(),
			"meta":       metaWithRequestID(),
		},
		"required": A{"success", "error_code", "message", "errors", "meta"},
	})
}

func clone(m M) M {
	out := make(M, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// deepCopy copies maps and slices so a PATCH operation can differ from its PUT.
func deepCopy(v any) any {
	switch x := v.(type) {
	case M:
		out := make(M, len(x))
		for k, e := range x {
			out[k] = deepCopy(e)
		}
		return out
	case A:
		out := make(A, len(x))
		for i, e := range x {
			out[i] = deepCopy(e)
		}
		return out
	}
	return v
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
