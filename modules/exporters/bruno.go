package exporters

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	brunoNameRE     = regexp.MustCompile(`(?m)^\s*name:\s*(.+)$`)
	authTokenRE     = regexp.MustCompile(`(?m)^\s*authToken\s*$`)
	secretsBlockRE  = regexp.MustCompile(`(?s)(vars:secret\s*\[\s*)(.*?)(\s*\])`)
	paramRE         = regexp.MustCompile(`\{(\w+)\}`)
	brunoFileNameRE = strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", `"`, "_", "<", "_", ">", "_", "|", "_")
)

// BrunoRequestNames lists the request names found in an existing collection
// (path -> file content), the input Build needs to tell added from skipped.
func BrunoRequestNames(existing map[string]string) []string {
	paths := make([]string, 0, len(existing))
	for p := range existing {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	seen := map[string]bool{}
	names := []string{}
	for _, p := range paths {
		m := brunoNameRE.FindStringSubmatch(existing[p])
		if m == nil {
			continue
		}
		n := strings.TrimSpace(m[1])
		if n != "" && !strings.HasSuffix(n, "API") && !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	return names
}

// ExportBruno renders the Bruno collection as relative path -> content. With
// an existing collection only the files that are missing (or regenerated, or
// forced) are returned, as the PHP emitter does.
func ExportBruno(spec []byte, existing map[string]string, opts Options) (map[string]string, *Result, error) {
	res, err := Build(spec, BrunoRequestNames(existing), opts)
	if err != nil {
		return nil, nil, err
	}
	return RenderBruno(res, existing, opts.Force), res, nil
}

// RenderBruno renders a built Result.
func RenderBruno(r *Result, existing map[string]string, force bool) map[string]string {
	files := map[string]string{}
	add := func(path, content string) {
		if _, ok := existing[path]; force || !ok {
			files[path] = content
		}
	}
	add("bruno.json", "{\n    \"version\": \"1\",\n    \"name\": "+jsonString(r.AppName+" API")+",\n    \"type\": \"collection\",\n    \"ignore\": [\n        \"node_modules\",\n        \".git\"\n    ]\n}")
	add("collection.bru", "meta {\n  name: "+r.AppName+" API\n}\n")

	envPath := "environments/Local.bru"
	if cur, ok := existing[envPath]; force || !ok {
		files[envPath] = "vars {\n  baseUrl: " + r.BaseURL + "\n  apiPrefix: " + r.APIPrefix + "\n}\n\nvars:secret [\n  authToken\n]\n"
	} else if fixed := addAuthTokenSecret(cur); fixed != cur {
		files[envPath] = fixed
	}

	for _, f := range r.Folders {
		dir := brunoFileNameRE.Replace(f.Name)
		for i, rq := range f.Requests {
			rel := dir + "/" + brunoFileNameRE.Replace(rq.Name) + ".bru"
			if _, ok := existing[rel]; force || r.shouldRegenerate(f.Name) || !ok {
				files[rel] = renderBruRequest(rq, i+1, r.AccessTokenKey)
			}
		}
	}
	return files
}

func jsonString(s string) string {
	b, _ := encode(s)
	return string(b)
}

func addAuthTokenSecret(env string) string {
	if authTokenRE.MatchString(env) {
		return env
	}
	if loc := secretsBlockRE.FindStringSubmatchIndex(env); loc != nil {
		secrets := strings.TrimRight(env[loc[4]:loc[5]], " \t\r\n\v\f")
		sep := ""
		if secrets != "" {
			sep = "\n"
		}
		repl := env[loc[2]:loc[3]] + secrets + sep + "  authToken" + env[loc[6]:loc[7]]
		return env[:loc[0]] + repl + env[loc[1]:]
	}
	return strings.TrimRight(env, " \t\r\n\v\f") + "\n\nvars:secret [\n  authToken\n]\n"
}

// bruURL turns `{id}` into `:id` but leaves `{{var}}` placeholders alone.
func bruURL(u string) string {
	var b strings.Builder
	last := 0
	for _, m := range paramRE.FindAllStringSubmatchIndex(u, -1) {
		if (m[0] > 0 && u[m[0]-1] == '{') || (m[1] < len(u) && u[m[1]] == '}') {
			continue
		}
		b.WriteString(u[last:m[0]])
		b.WriteString(":" + u[m[2]:m[3]])
		last = m[1]
	}
	b.WriteString(u[last:])
	return b.String()
}

func indentBlock(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n  ")
}

func renderBruRequest(rq Request, seq int, tokenKey string) string {
	var l []string
	l = append(l, "meta {", "  name: "+rq.Name, "  type: http", "  seq: "+strconv.Itoa(seq), "}", "")
	hasBody := (rq.Method == "POST" || rq.Method == "PUT" || rq.Method == "PATCH") && rq.BodyJSON != nil
	body := "none"
	if hasBody {
		body = "json"
	}
	l = append(l, strings.ToLower(rq.Method)+" {", "  url: "+bruURL(rq.URLTemplate), "  body: "+body, "  auth: none", "}", "")
	if len(rq.PathParams) > 0 {
		l = append(l, "params:path {")
		for _, p := range rq.PathParams {
			l = append(l, "  "+p+": 1")
		}
		l = append(l, "}", "")
	}
	query := append([]Query(nil), rq.Query...)
	if rq.Method == "GET" {
		query = append(query, Query{Name: "select"})
	}
	if len(query) > 0 {
		l = append(l, "params:query {")
		for _, q := range query {
			prefix := ""
			if !q.Enabled {
				prefix = "~"
			}
			l = append(l, "  "+prefix+q.Name+": "+q.Value)
		}
		l = append(l, "}", "")
	}
	headers := append([]Header(nil), rq.Headers...)
	if rq.RequiresAuth && !rq.IsLogin {
		headers = append(headers, Header{"Authorization", "Bearer {{authToken}}"})
	}
	if len(headers) > 0 {
		l = append(l, "headers {")
		for _, h := range headers {
			l = append(l, "  "+h.Name+": "+h.Value)
		}
		l = append(l, "}", "")
	}
	if hasBody {
		l = append(l, "body:json {", indentBlock(*rq.BodyJSON), "}", "")
	}
	if rq.IsLogin {
		l = append(l, "script:post-response {", indentBlock(loginScript(tokenKey, "res.body", `bru.setVar("authToken", token);`)), "}", "")
	}
	if rq.Description != "" {
		l = append(l, "docs {", indentBlock(rq.Description), "}", "")
	}
	return strings.Join(l, "\n")
}
