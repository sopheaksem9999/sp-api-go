package exporters

import "strings"

const (
	postmanSchemaURL = "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"
	relationshipTip  = "Tip: append ?select=*,customer:customers(id,name),items(*) to test relationship loading."
)

// PostmanRequestNames lists request names in an existing collection
// (decoded JSON), the input Build needs.
func PostmanRequestNames(existing map[string]any) []string {
	names := []string{}
	folders, _ := existing["item"].([]any)
	for _, f := range folders {
		fm, _ := f.(map[string]any)
		items, _ := fm["item"].([]any)
		for _, it := range items {
			im, _ := it.(map[string]any)
			if n, ok := im["name"].(string); ok {
				names = append(names, n)
			}
		}
	}
	return names
}

// ExportPostman renders a Postman v2.1 collection, merged into an existing one
// when given (missing folders, requests and variables are added; existing
// requests are replaced only when regenerated or forced).
func ExportPostman(spec []byte, existing map[string]any, opts Options) (map[string]any, *Result, error) {
	res, err := Build(spec, PostmanRequestNames(existing), opts)
	if err != nil {
		return nil, nil, err
	}
	return RenderPostman(res, existing, opts.Force), res, nil
}

// RenderPostman renders a built Result.
func RenderPostman(r *Result, existing map[string]any, force bool) map[string]any {
	items := make([]any, 0, len(r.Folders))
	for _, f := range r.Folders {
		reqs := make([]any, 0, len(f.Requests))
		for _, rq := range f.Requests {
			reqs = append(reqs, postmanItem(rq, r.AccessTokenKey))
		}
		items = append(items, map[string]any{"name": f.Name, "item": reqs})
	}
	generated := map[string]any{
		"info": map[string]any{"name": r.AppName + " API", "schema": postmanSchemaURL},
		"variable": []any{
			map[string]any{"key": "baseUrl", "value": r.BaseURL},
			map[string]any{"key": "apiPrefix", "value": r.APIPrefix},
			map[string]any{"key": "authToken", "value": ""},
		},
		"item": items,
	}
	if existing == nil {
		return generated
	}
	if _, ok := existing["item"].([]any); !ok {
		return generated
	}
	merged := generated
	if !force {
		merged = map[string]any{}
		for k, v := range existing {
			merged[k] = v
		}
	}
	vars, _ := existing["variable"].([]any)
	merged["variable"] = mergeVariables(vars, generated["variable"].([]any), force)
	merged["item"] = mergeFolders(existing["item"].([]any), items, r, force)
	return merged
}

func postmanItem(rq Request, tokenKey string) map[string]any {
	desc := rq.Description
	if rq.Method == "GET" {
		desc += "\n\n" + relationshipTip
	}
	headers := make([]any, 0, len(rq.Headers)+1)
	for _, h := range rq.Headers {
		headers = append(headers, map[string]any{"key": h.Name, "value": h.Value})
	}
	if rq.RequiresAuth && !rq.IsLogin {
		headers = append(headers, map[string]any{"key": "Authorization", "value": "Bearer {{authToken}}"})
	}
	item := map[string]any{
		"name": rq.Name,
		"request": map[string]any{
			"method": rq.Method, "header": headers, "url": postmanURL(rq),
			"description": desc, "auth": map[string]any{"type": "noauth"},
		},
	}
	if rq.IsLogin {
		lines := strings.Split(loginScript(tokenKey, "pm.response.json()", `pm.collectionVariables.set("authToken", token);`), "\n")
		exec := make([]any, len(lines))
		for i, l := range lines {
			exec[i] = l
		}
		item["event"] = []any{map[string]any{"listen": "test", "script": map[string]any{"type": "text/javascript", "exec": exec}}}
	}
	if (rq.Method == "POST" || rq.Method == "PUT" || rq.Method == "PATCH") && rq.BodyJSON != nil {
		item["request"].(map[string]any)["body"] = map[string]any{
			"mode": "raw", "raw": *rq.BodyJSON,
			"options": map[string]any{"raw": map[string]any{"language": "json"}},
		}
	}
	return item
}

func postmanURL(rq Request) map[string]any {
	const host = "{{baseUrl}}{{apiPrefix}}"
	path := ""
	if strings.HasPrefix(rq.URLTemplate, host) {
		path = rq.URLTemplate[len(host):]
	}
	segs := []any{}
	if path != "" && path != "/" {
		for _, s := range strings.Split(path, "/") {
			if s != "" {
				segs = append(segs, s)
			}
		}
	}
	query := make([]any, 0, len(rq.Query))
	for _, q := range rq.Query {
		query = append(query, map[string]any{"key": q.Name, "value": q.Value, "disabled": !q.Enabled})
	}
	return map[string]any{"raw": rq.URLTemplate, "host": []any{host}, "path": segs, "query": query}
}

func nameOf(v any) (string, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return "", false
	}
	s, ok := m["name"].(string)
	return s, ok
}

func mergeVariables(existing, generated []any, force bool) []any {
	merged := append([]any{}, existing...)
	pos := map[string]int{}
	for i, v := range merged {
		if m, ok := v.(map[string]any); ok {
			if k, ok := m["key"].(string); ok {
				pos[k] = i
			}
		}
	}
	for _, v := range generated {
		key := v.(map[string]any)["key"].(string)
		if i, ok := pos[key]; ok {
			if force {
				merged[i] = v
			}
			continue
		}
		merged = append(merged, v)
	}
	return merged
}

func mergeFolders(existing, generated []any, r *Result, force bool) []any {
	merged := append([]any{}, existing...)
	pos := map[string]int{}
	for i, f := range merged {
		if n, ok := nameOf(f); ok {
			pos[n] = i
		}
	}
	for _, gf := range generated {
		g := gf.(map[string]any)
		folder := g["name"].(string)
		i, ok := pos[folder]
		if !ok {
			merged = append(merged, g)
			continue
		}
		cur := map[string]any{}
		for k, v := range merged[i].(map[string]any) {
			cur[k] = v
		}
		items, _ := cur["item"].([]any)
		items = append([]any{}, items...)
		rpos := map[string]int{}
		for j, it := range items {
			if n, ok := nameOf(it); ok {
				rpos[n] = j
			}
		}
		for _, gr := range g["item"].([]any) {
			name := gr.(map[string]any)["name"].(string)
			j, ok := rpos[name]
			if !ok {
				items = append(items, gr)
				continue
			}
			if force || r.shouldRegenerate(folder) {
				items[j] = gr
			}
		}
		cur["item"] = items
		merged[i] = cur
	}
	return merged
}
