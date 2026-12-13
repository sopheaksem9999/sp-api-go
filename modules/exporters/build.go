// Package exporters turns the generated OpenAPI document into API-client
// collections (Bruno files, a Postman collection). It ports the PHP package's
// ApiClientExportService with its BrunoEmitter and PostmanEmitter, so a
// collection exported from a Go host is the one the Laravel host would give.
package exporters

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// Options carries what the PHP service reads from config().
type Options struct {
	AppName        string // app.name; "API" when empty
	BaseURL        string // app.url; used when the document lists no server
	APIPrefix      string // record.api_prefix, e.g. "/api/v1"
	LoginAPI       string // record.api_docs.login_api: a path or an absolute URL
	AccessTokenKey string // record.api_docs.access_token_key; "access_token" when empty
	// Regen selects tags to regenerate: nil is the default run, ["all"]
	// regenerates everything, ["products"] one table, "rpc" every RPC folder.
	Regen []string
	// Force makes every generated request replace an existing one.
	Force bool
}

// Query is one query parameter of an exported request.
type Query struct {
	Name    string
	Value   string
	Enabled bool
}

// Header is one request header.
type Header struct{ Name, Value string }

// Request is one exported request.
type Request struct {
	Name, Method, URLTemplate, Description string
	PathParams                             []string
	Query                                  []Query
	Headers                                []Header
	BodyJSON                               *string
	RequiresAuth, IsLogin                  bool
}

// Folder groups requests under their OpenAPI tag.
type Folder struct {
	Name     string
	Requests []Request
}

// Result is what both emitters render.
type Result struct {
	AppName, BaseURL, APIPrefix string
	Folders                     []Folder
	Added, Regenerated, Skipped []string
	Suggestions                 []string
	AccessTokenKey              string
	regenTags                   map[string]bool
	regenAll                    bool
}

func (r *Result) shouldRegenerate(tag string) bool {
	return r.regenAll || r.regenTags[strings.ToLower(tag)]
}

type rawRequest struct {
	Request
	tag      string
	stripped string
}

// Build parses the document and classifies each request against the names
// already present in an existing collection (see Emitter-specific names
// helpers).
func Build(spec []byte, existingNames []string, opts Options) (*Result, error) {
	doc, err := parseOrdered(spec)
	if err != nil {
		return nil, err
	}
	appName := opts.AppName
	if appName == "" {
		appName = "API"
	}
	baseURL := opts.BaseURL
	if servers := doc.array("servers"); len(servers) > 0 {
		if s, ok := servers[0].(*obj); ok {
			if u, ok := s.get("url"); ok {
				baseURL = phpString(u)
			}
		}
	}
	apiPrefix := "/" + strings.TrimLeft(opts.APIPrefix, "/")
	strip := strings.TrimRight(apiPrefix, "/")
	login := normalizeLoginPath(opts.LoginAPI)
	tokenKey := opts.AccessTokenKey
	if tokenKey == "" {
		tokenKey = "access_token"
	}

	requests := parsePaths(doc.object("paths"), strip, login)

	regenAll := false
	regenSet := map[string]bool{}
	if opts.Regen != nil {
		for _, k := range opts.Regen {
			if k == "all" {
				regenAll = true
			}
		}
		if !regenAll {
			for _, k := range opts.Regen {
				regenSet[strings.ToLower(k)] = true
			}
		}
	}

	existing := map[string]bool{}
	for _, n := range existingNames {
		existing[n] = true
	}

	res := &Result{AppName: appName, BaseURL: baseURL, APIPrefix: apiPrefix, AccessTokenKey: tokenKey, regenTags: map[string]bool{}, regenAll: regenAll,
		Added: []string{}, Regenerated: []string{}, Skipped: []string{}, Suggestions: []string{}}

	acc := map[string][]Request{}
	var order []string
	generated := map[string]bool{}
	for _, rq := range requests {
		isRPC := strings.HasPrefix(rq.tag, "RPC")
		inRegen := regenAll || regenSet[strings.ToLower(rq.tag)] || (isRPC && regenSet["rpc"])
		if inRegen {
			res.regenTags[strings.ToLower(rq.tag)] = true
		}
		switch {
		case existing[rq.Name] && inRegen:
			res.Regenerated = append(res.Regenerated, rq.Name)
		case existing[rq.Name]:
			res.Skipped = append(res.Skipped, rq.Name)
		default:
			res.Added = append(res.Added, rq.Name)
		}
		if _, ok := acc[rq.tag]; !ok {
			order = append(order, rq.tag)
		}
		r := rq.Request
		r.URLTemplate = "{{baseUrl}}{{apiPrefix}}" + rq.stripped
		r.Headers = []Header{{"Accept", "application/json"}}
		acc[rq.tag] = append(acc[rq.tag], r)
		if !isRPC {
			generated[rq.tag] = true
		}
	}

	var rpcFolders []Folder
	for _, name := range order {
		f := Folder{Name: name, Requests: acc[name]}
		if strings.HasPrefix(name, "RPC") {
			rpcFolders = append(rpcFolders, f)
		} else {
			res.Folders = append(res.Folders, f)
		}
	}
	res.Folders = append(res.Folders, rpcFolders...)

	seen := map[string]bool{}
	for _, rq := range requests {
		if !strings.HasPrefix(rq.tag, "RPC") && !seen[rq.tag] {
			seen[rq.tag] = true
			if !generated[rq.tag] {
				res.Suggestions = append(res.Suggestions, rq.tag)
			}
		}
	}
	return res, nil
}

func normalizeLoginPath(login string) string {
	if login == "" {
		return ""
	}
	p := login
	if strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") {
		if u, err := url.Parse(p); err == nil {
			p = u.Path
		} else {
			p = ""
		}
	}
	if p == "" {
		return ""
	}
	return strings.TrimRight("/"+strings.TrimLeft(p, "/"), "/")
}

var validMethods = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}

func parsePaths(paths *obj, strip, login string) []rawRequest {
	if paths == nil {
		return nil
	}
	var out []rawRequest
	for _, path := range paths.keys {
		methods, _ := paths.vals[path].(*obj)
		stripped := path
		if strings.HasPrefix(path, strip+"/") {
			stripped = path[len(strip):]
		}
		isLogin := login != "" && strings.TrimRight(path, "/") == login
		if methods == nil {
			continue
		}
		for _, method := range methods.keys {
			op, ok := methods.vals[method].(*obj)
			if !ok {
				continue
			}
			upper := strings.ToUpper(method)
			if !validMethods[upper] {
				continue
			}
			tag := "Default"
			if tags := op.array("tags"); len(tags) > 0 {
				tag = phpString(tags[0])
			}
			name := op.str("summary")
			if _, has := op.vals["summary"]; !has || op.vals["summary"] == nil {
				name = op.str("operationId")
			}
			requiresAuth := true
			if sec, has := op.vals["security"]; has {
				if arr, isArr := sec.([]any); !isArr || len(arr) > 0 {
					requiresAuth = true
				} else {
					requiresAuth = false
				}
			}
			var query []Query
			var pathParams []string
			for _, p := range op.array("parameters") {
				po, _ := p.(*obj)
				if po == nil {
					continue
				}
				switch po.str("in") {
				case "query":
					if po.str("name") == "select" {
						continue
					}
					query = append(query, buildQuery(po))
				case "path":
					pathParams = append(pathParams, po.str("name"))
				}
			}
			out = append(out, rawRequest{
				Request: Request{
					Name: name, Description: op.str("description"), Method: upper,
					PathParams: pathParams, Query: query, BodyJSON: buildBody(op.object("requestBody")),
					RequiresAuth: requiresAuth, IsLogin: isLogin,
				},
				tag: tag, stripped: stripped,
			})
		}
	}
	return out
}

// phpString casts like PHP's (string): booleans are "true"/"false" only where
// the caller converts them first; null is "".
func phpString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "1"
		}
		return ""
	}
	return ""
}

func buildQuery(p *obj) Query {
	schema := p.object("schema")
	value := ""
	_, hasDefault := schema.get("default")
	if hasDefault {
		v := schema.vals["default"]
		if b, ok := v.(bool); ok {
			if b {
				value = "true"
			} else {
				value = "false"
			}
		} else {
			value = phpString(v)
		}
	}
	return Query{Name: p.str("name"), Value: value, Enabled: hasDefault}
}

func buildBody(rb *obj) *string {
	if rb == nil {
		return nil
	}
	schema := rb.object("content").object("application/json").object("schema")
	if schema == nil {
		return nil
	}
	if ex, ok := schema.get("example"); ok {
		b, err := encode(ex)
		if err != nil {
			return nil
		}
		s := string(b)
		return &s
	}
	props, ok := schema.get("properties")
	if !ok {
		return nil
	}
	po, isObj := props.(*obj)
	if !isObj {
		return nil
	}
	var compact []byte
	if len(po.keys) == 0 {
		compact = []byte("[]") // PHP's empty array
	} else {
		ex := &obj{vals: map[string]any{}}
		for _, k := range po.keys {
			ex.keys = append(ex.keys, k)
			prop, _ := po.vals[k].(*obj)
			if prop == nil {
				ex.vals[k] = nil
				continue
			}
			typ := "string"
			if t, has := prop.vals["type"]; has {
				typ = phpString(t)
			}
			switch typ {
			case "string":
				ex.vals[k] = ""
			case "integer", "number":
				ex.vals[k] = 0
			case "boolean":
				ex.vals[k] = false
			case "array":
				ex.vals[k] = []any{}
			case "object":
				ex.vals[k] = &obj{vals: map[string]any{}}
			default:
				ex.vals[k] = nil
			}
		}
		var err error
		if compact, err = encode(ex); err != nil {
			return nil
		}
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, compact, "", "    "); err != nil {
		return nil
	}
	s := buf.String()
	return &s
}

// loginScript is the post-response script that stores the token; the two
// emitters differ only in how they read the body and write the variable.
func loginScript(key, readBody, setToken string) string {
	kb, _ := encode(key)
	return fmt.Sprintf(`const key = %s;
const body = %s;
let token = null;

if (body && typeof body === "object" && !Array.isArray(body) && typeof body[key] === "string" && body[key] !== "") {
  token = body[key];
} else {
  const stack = [body];
  let guard = 0;
  while (stack.length > 0 && guard < 200) {
    guard++;
    const current = stack.shift();
    if (!current || typeof current !== "object") {
      continue;
    }
    if (!Array.isArray(current) && typeof current[key] === "string" && current[key] !== "") {
      token = current[key];
      break;
    }
    if (Array.isArray(current)) {
      current.forEach((item) => stack.push(item));
    } else {
      Object.keys(current).forEach((k) => stack.push(current[k]));
    }
  }
}

if (token) {
  %s
}`, kb, readBody, setToken)
}
