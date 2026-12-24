package mcp_test

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/storage"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
	"github.com/sopheaksem9999/sp-api-go/modules/mcp"
)

// The shared vectors: a byte-for-byte copy of sp-laravel-api's
// tests/Fixtures/mcp-attachment-vectors.json (checked with cmp against that file
// and sp-api-rust's copy). PHP replays it through its MCP server, the Rust crate
// through its executor, this package through the HTTP endpoint of a real app.
//
//go:embed testdata/mcp-attachment-vectors.json
var vectorsJSON []byte

const vectorKey = "base64:dGVzdC1hcHAta2V5LWZvci1zcC1hcGktZ28tMzJieXRlcyE="

type vectorFile struct {
	Settings struct {
		MaxInlineRead   int  `json:"max_inline_read_bytes"`
		MaxInlineUpload int  `json:"max_inline_upload_bytes"`
		MaxUploadKB     int  `json:"max_upload_size_kb"`
		PreviewURL      bool `json:"preview_url_enabled"`
		DirectUpload    bool `json:"direct_upload_enabled"`
		PresignTTL      int  `json:"direct_upload_presign_ttl_seconds"`
		ReadOnly        bool `json:"read_only"`
		AttachmentsMCP  bool `json:"attachments_mcp_enabled"`
		Tenancy         bool `json:"tenancy_enabled"`
		Scopes          struct {
			Read  string `json:"read"`
			Write string `json:"write"`
		} `json:"scopes"`
	} `json:"settings"`
	Vocabulary struct {
		Attachments    map[string]catalogEntry `json:"attachments"`
		Folders        map[string]folderEntry  `json:"folders"`
		UploadContents map[string]content      `json:"upload_contents"`
	} `json:"setup_vocabulary"`
	Vectors []vector `json:"vectors"`
}

type content struct {
	UTF8   *string `json:"utf8"`
	Base64 string  `json:"base64"`
	Repeat string  `json:"repeat"`
	Times  int     `json:"times"`
}

func (c content) bytes() []byte {
	switch {
	case c.UTF8 != nil:
		return []byte(*c.UTF8)
	case c.Base64 != "":
		b, err := base64.StdEncoding.DecodeString(c.Base64)
		if err != nil {
			panic(err)
		}
		return b
	case c.Repeat != "":
		return []byte(strings.Repeat(c.Repeat, c.Times))
	}
	return nil
}

type catalogEntry struct {
	ID         string  `json:"id"`
	Tenant     string  `json:"tenant"`
	FileName   string  `json:"file_name"`
	Title      string  `json:"title"`
	MimeType   string  `json:"mime_type"`
	Visibility string  `json:"visibility"`
	Content    content `json:"content"`
	Link       *struct {
		RecordType     string `json:"record_type"`
		RecordID       string `json:"record_id"`
		CollectionName string `json:"collection_name"`
	} `json:"link"`
	TempTimeout *int `json:"temp_timeout_seconds_from_clock"`
}

type folderEntry struct {
	ID     string `json:"id"`
	Tenant string `json:"tenant"`
	Name   string `json:"name"`
}

type expectation struct {
	ErrorCode            *int           `json:"error_code"`
	ErrorMessageContains string         `json:"error_message_contains"`
	IsError              bool           `json:"is_error"`
	ErrorText            string         `json:"error_text"`
	ResultKeys           []string       `json:"result_keys"`
	ResultValues         map[string]any `json:"result_values"`
	ResultLengths        map[string]int `json:"result_lengths"`
}

type vector struct {
	Name          string         `json:"name"`
	Tool          string         `json:"tool"`
	Arguments     map[string]any `json:"arguments"`
	BaseArguments map[string]any `json:"base_arguments"`
	Setup         []string       `json:"setup"`
	Expect        expectation    `json:"expect"`
	Cases         []struct {
		Label     string         `json:"label"`
		Arguments map[string]any `json:"arguments"`
		Expect    expectation    `json:"expect"`
	} `json:"cases"`
}

// vectorState is what the steps change while the app is running: who the caller
// is, which permissions it holds, its scopes and its tenant.
type vectorState struct {
	mu          sync.Mutex
	granted     map[string]bool
	user        string
	tenant      string
	scopes      *mcp.Principal
	privateDown bool
	refs        map[string]map[string]any
}

// stubDirect is a disk that can presign; privateDown makes the private disk
// (`local`) one that cannot be resolved.
type stubDirect struct{ st *vectorState }

func (s stubDirect) Supports(_ context.Context, disk string) bool {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	return !(s.st.privateDown && disk == "local")
}

func (stubDirect) Presign(_ context.Context, _, key string, _ time.Duration) (attachments.Signed, error) {
	return attachments.Signed{URL: "https://bucket.example/" + key + "?sig=x", Method: "PUT", Headers: map[string]string{}}, nil
}

func TestMcpAttachmentVectors(t *testing.T) {
	var file vectorFile
	if err := json.Unmarshal(vectorsJSON, &file); err != nil {
		t.Fatal(err)
	}
	var cases []vector
	for _, v := range file.Vectors {
		if len(v.Cases) == 0 {
			cases = append(cases, v)
			continue
		}
		for _, c := range v.Cases {
			args := map[string]any{}
			for k, x := range v.BaseArguments {
				args[k] = x
			}
			for k, x := range c.Arguments {
				args[k] = x
			}
			cases = append(cases, vector{Name: v.Name + "/" + c.Label, Tool: v.Tool, Setup: v.Setup, Arguments: args, Expect: c.Expect})
		}
	}
	// 200 plain vectors and 4 matrices of 88 cases, plus 27 for the folder, move,
	// delete and folder replace_old tools.
	if len(cases) != 315 {
		t.Fatalf("the fixture has %d cases, want 315", len(cases))
	}
	passed := 0
	for _, v := range cases {
		if t.Run(v.Name, func(t *testing.T) { runVector(t, &file, v) }) {
			passed++
		}
	}
	t.Logf("vectors: %d/%d passed", passed, len(cases))
}

func runVector(t *testing.T, file *vectorFile, v vector) {
	env := map[string]string{
		"APP_KEY": vectorKey, "QUEUE_CONNECTION": "sync", "SP_LARAVEL_API_AUDIT_LOG_ENABLED": "false", "SP_API_ID_TYPE": "uuid",
		"SP_ENABLE_TENANT_ID": strconv.FormatBool(file.Settings.Tenancy), "SP_RECORD_MCP_ENABLED": "true",
		"SP_MCP_READ_ONLY": strconv.FormatBool(file.Settings.ReadOnly), "SP_MCP_MODE": "all",
		// The oversize-base64 vectors are about the tool's bound, not the body limit.
		"SP_MCP_MAX_BODY_BYTES":                            "8388608",
		"SP_MCP_ATTACHMENTS":                               strconv.FormatBool(file.Settings.AttachmentsMCP),
		"SP_MCP_ATTACHMENTS_MAX_INLINE_READ_BYTES":         strconv.Itoa(file.Settings.MaxInlineRead),
		"SP_MCP_ATTACHMENTS_MAX_INLINE_UPLOAD_BYTES":       strconv.Itoa(file.Settings.MaxInlineUpload),
		"SP_MCP_ATTACHMENTS_READ_SCOPE":                    file.Settings.Scopes.Read,
		"SP_MCP_ATTACHMENTS_WRITE_SCOPE":                   file.Settings.Scopes.Write,
		"SP_ATTACHMENTS_MAX_UPLOAD_KB":                     strconv.Itoa(file.Settings.MaxUploadKB),
		"SP_ATTACHMENTS_PREVIEW_URL_ENABLED":               strconv.FormatBool(file.Settings.PreviewURL),
		"SP_ATTACHMENTS_DIRECT_UPLOAD_ENABLED":             strconv.FormatBool(file.Settings.DirectUpload),
		"SP_ATTACHMENTS_DIRECT_UPLOAD_PRESIGN_TTL_SECONDS": strconv.Itoa(file.Settings.PresignTTL),
	}
	st := &vectorState{
		granted: map[string]bool{"view:attachment": true, "create:attachment": true, "delete:attachment": true},
		user:    "7", tenant: "tenant-a", refs: map[string]map[string]any{},
	}
	authorizer := access.AuthorizerFunc(func(_ context.Context, _ access.AuthenticatedPrincipal, c access.Check) (bool, error) {
		st.mu.Lock()
		defer st.mu.Unlock()
		for _, p := range c.Permissions {
			if st.granted[p] {
				return true, nil
			}
		}
		return false, nil
	})
	c := testapp.AutoConfigured(t, nil, func(r *spapi.Registry) {
		r.Authorizer(authorizer)
	}, laraveltest.Env(env), laraveltest.FakeDisk("local", "public"))
	testapp.CreateAttachmentTables(t, c, true)
	c.TravelTo(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	core := spapi.From(c.Context()).Attachments()
	core.Direct = stubDirect{st}
	srv := spapi.From(c.Context()).MCP()
	attTable, _ := spapi.From(c.Context()).Tables().Get(attachments.Table)

	call := func(tool string, args any) map[string]any {
		t.Helper()
		st.mu.Lock()
		user, tenant, scopes := st.user, st.tenant, st.scopes
		st.mu.Unlock()
		cl := c.WithContext(func(ctx context.Context) context.Context {
			if user != "" {
				ctx = crud.WithActor(ctx, user)
			} else {
				ctx = crud.WithActor(ctx, "")
			}
			if scopes != nil {
				ctx = mcp.WithPrincipal(ctx, *scopes)
			}
			return ctx
		})
		if tenant != "" {
			cl = cl.WithHeader("X-Tenant-ID", tenant)
		}
		res := cl.PostJSON("/api/v1/mcp", map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args},
		})
		var out map[string]any
		if err := json.Unmarshal([]byte(res.Body), &out); err != nil {
			t.Fatalf("%s: not JSON-RPC (HTTP %d): %v: %.300s", v.Name, res.Status, err, res.Body)
		}
		return out
	}

	attachment := func(name string) catalogEntry {
		e, ok := file.Vocabulary.Attachments[name]
		if !ok {
			t.Fatalf("unknown catalog attachment %q", name)
		}
		return e
	}
	ctx := c.Context()
	putObject := func(key string, b []byte) {
		if err := storage.Use("local").WriteStream(ctx, key, bytes.NewReader(b)); err != nil {
			t.Fatal(err)
		}
	}

	for _, step := range v.Setup {
		switch {
		case strings.HasPrefix(step, "attachment:"):
			e := attachment(strings.TrimPrefix(step, "attachment:"))
			body := e.Content.bytes()
			path := "attachments/private/" + e.ID + ".bin"
			putObject(path, body)
			row := map[string]any{
				"id": e.ID, "tenant_id": e.Tenant, "title": e.Title, "disk": "local", "path": path,
				"filename": e.FileName, "mime_type": e.MimeType, "size": len(body), "visibility": e.Visibility,
				"created_at": "2026-01-01 10:00:00", "updated_at": "2026-01-01 10:00:00",
			}
			if e.TempTimeout != nil {
				row["temp_timeout"] = c.Now().UTC().Add(time.Duration(*e.TempTimeout) * time.Second).Format("2006-01-02 15:04:05")
			}
			if err := db.Table("sp_attachments").Insert(ctx, row); err != nil {
				t.Fatal(err)
			}
			if e.Link != nil {
				if err := db.Table("sp_attachment_links").Insert(ctx, map[string]any{
					"tenant_id": e.Tenant, "attachment_id": e.ID, "record_type": e.Link.RecordType, "record_id": e.Link.RecordID,
					"collection_name": e.Link.CollectionName, "created_at": "2026-01-01 10:00:00", "updated_at": "2026-01-01 10:00:00",
				}); err != nil {
					t.Fatal(err)
				}
			}
		// Config and exposure steps apply where they stand: a vector issues an upload
		// first and switches the feature off after.
		case step == "config:flag_off":
			srv.Settings.Attachments.Enabled = false
		case step == "config:read_only":
			srv.Settings.ReadOnly = true
		case step == "config:direct_upload_off":
			core.Settings.DirectUpload = false
		case step == "config:preview_url_off":
			core.Settings.PreviewURLEnabled = false
		case step == "exposure:hidden":
			attTable.MCP(false)
		case step == "exposure:allowlist":
			srv.Settings.Mode = mcp.ModeAllowlist
		case step == "exposure:allowlist_opt_in":
			srv.Settings.Mode = mcp.ModeAllowlist
			attTable.MCP(true)
		case strings.HasPrefix(step, "exposure:actions="):
			attTable.MCP(true).MCPActions(strings.Split(strings.TrimPrefix(step, "exposure:actions="), ",")...)
		case step == "caller:none":
			st.user = ""
		case strings.HasPrefix(step, "caller:user:"):
			st.user = strings.TrimPrefix(step, "caller:user:")
		case strings.HasPrefix(step, "tenant:"):
			st.tenant = strings.TrimPrefix(step, "tenant:")
		case strings.HasPrefix(step, "folder:"):
			f, ok := file.Vocabulary.Folders[strings.TrimPrefix(step, "folder:")]
			if !ok {
				t.Fatalf("unknown catalog folder %q", step)
			}
			if err := db.Table("sp_attachment_folders").Insert(ctx, map[string]any{"id": f.ID, "tenant_id": f.Tenant, "name": f.Name, "scope": "internal", "visibility": "private"}); err != nil {
				t.Fatal(err)
			}
		case step == "permissions:grant:update":
			st.granted["update:attachment"] = true
		case strings.HasPrefix(step, "permissions:revoke:"):
			delete(st.granted, strings.TrimPrefix(step, "permissions:revoke:")+":attachment")
		case strings.HasPrefix(step, "principal:scopes="):
			raw := strings.TrimPrefix(step, "principal:scopes=")
			p := mcp.Principal{RateLimitKey: "key-1", Scopes: []string{}}
			if raw != "" {
				p.Scopes = strings.Split(raw, ",")
			}
			st.scopes = &p
		case strings.HasPrefix(step, "clock:advance_seconds:"):
			n, _ := strconv.Atoi(strings.TrimPrefix(step, "clock:advance_seconds:"))
			c.Travel(time.Duration(n) * time.Second)
		case step == "storage:private_disk_unavailable":
			st.privateDown = true
		case strings.HasPrefix(step, "upload:"):
			parts := strings.Split(strings.TrimPrefix(step, "upload:"), ":")
			kind, ref := parts[0], parts[1]
			if kind == "into_folder" {
				res := call("attachment_upload", map[string]any{
					"file_name": parts[2], "content_base64": "aGVsbG8=", "folder_id": file.Vocabulary.Folders[ref].ID,
					"replace_old": len(parts) > 3 && parts[3] == "replace_old",
				})
				if rm, _ := res["result"].(map[string]any); rm == nil || rm["isError"] == true {
					t.Fatalf("setup upload failed: %v", res)
				}
				continue
			}
			var body []byte
			if len(parts) > 2 {
				body = file.Vocabulary.UploadContents[parts[2]].bytes()
			}
			complete := func(issued map[string]any) map[string]any {
				return call("attachment_complete_upload", map[string]any{
					"key": issued["key"], "upload_token": issued["upload_token"], "expires_at": issued["expires_at"],
				})
			}
			switch kind {
			case "put_again":
				putObject(st.refs[ref]["key"].(string), body)
			case "complete_attempt":
				complete(st.refs[ref])
			case "completed":
				if res := complete(st.refs[ref]); res["error"] != nil || res["result"] == nil || res["result"].(map[string]any)["isError"] == true {
					t.Fatalf("setup completion failed: %v", res)
				}
			default:
				var issued map[string]any
				if kind == "issued_http" {
					up, err := core.CreateUploadURL(ctx, crud.Caller{TenantID: st.tenant, ActorID: st.user}, attachments.UploadURLRequest{FileName: "upload.txt", ContentType: "text/plain"})
					if err != nil {
						t.Fatal(err)
					}
					issued = map[string]any{"key": up.Key, "upload_token": up.Token, "expires_at": float64(up.ExpiresAt)}
				} else {
					res := call("attachment_create_upload_url", map[string]any{"file_name": "upload.txt", "content_type": "text/plain", "size": 1, "visibility": "private"})
					rm, _ := res["result"].(map[string]any)
					sc, _ := rm["structuredContent"].(map[string]any)
					if sc == nil {
						t.Fatalf("setup: create_upload_url failed: %v", res)
					}
					issued = sc
				}
				if kind != "issued_without_put" {
					putObject(issued["key"].(string), body)
				}
				tok := issued["upload_token"].(string)
				last := byte('A')
				if strings.HasSuffix(tok, "A") {
					last = 'B'
				}
				issued["upload_token_tampered"] = tok[:len(tok)-1] + string(last)
				issued["expires_at_plus_1"] = issued["expires_at"].(float64) + 1
				st.refs[ref] = issued
			}
		}
	}

	resolve := func(val any) any { return resolveRefs(t, file, st, val) }
	res := call(v.Tool, resolve(v.Arguments))
	checkExpectation(t, v.Name, res, v.Expect, resolve)
}

func resolveRefs(t *testing.T, file *vectorFile, st *vectorState, val any) any {
	switch x := val.(type) {
	case map[string]any:
		if rep, ok := x["$repeat"].(string); ok {
			times, _ := x["times"].(float64)
			suffix, _ := x["suffix"].(string)
			return strings.Repeat(rep, int(times)) + suffix
		}
		out := make(map[string]any, len(x))
		for k, v := range x {
			out[k] = resolveRefs(t, file, st, v)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, v := range x {
			out[i] = resolveRefs(t, file, st, v)
		}
		return out
	case string:
		if !strings.HasPrefix(x, "$") {
			return x
		}
		name, field, dotted := strings.Cut(x[1:], ".")
		if dotted {
			ref, ok := st.refs[name]
			if !ok {
				t.Fatalf("unknown reference %s", x)
			}
			return ref[field]
		}
		if e, ok := file.Vocabulary.Attachments[name]; ok {
			return e.ID
		}
		if f, ok := file.Vocabulary.Folders[name]; ok {
			return f.ID
		}
		t.Fatalf("unknown attachment reference %s", x)
	}
	return val
}

func atPath(v any, path string) (any, bool) {
	for _, part := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			next, ok := x[part]
			if !ok {
				return nil, false
			}
			v = next
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i >= len(x) {
				return nil, false
			}
			v = x[i]
		default:
			return nil, false
		}
	}
	return v, true
}

func checkExpectation(t *testing.T, name string, res map[string]any, want expectation, resolve func(any) any) {
	t.Helper()
	if want.ErrorCode != nil {
		if res["result"] != nil {
			t.Fatalf("expected error %d, got %v", *want.ErrorCode, res)
		}
		e, _ := res["error"].(map[string]any)
		if e == nil || int(e["code"].(float64)) != *want.ErrorCode {
			t.Fatalf("expected error %d, got %v", *want.ErrorCode, res)
		}
		if msg, _ := e["message"].(string); want.ErrorMessageContains != "" && !strings.Contains(msg, want.ErrorMessageContains) {
			t.Fatalf("message %q lacks %q", msg, want.ErrorMessageContains)
		}
		return
	}
	if res["error"] != nil {
		t.Fatalf("unexpected JSON-RPC error: %v", res)
	}
	result, _ := res["result"].(map[string]any)
	if want.IsError {
		if result["isError"] != true {
			t.Fatalf("expected isError, got %v", res)
		}
		text := result["content"].([]any)[0].(map[string]any)["text"]
		if text != want.ErrorText {
			t.Fatalf("error text %q, want %q", text, want.ErrorText)
		}
		return
	}
	if result["isError"] == true {
		t.Fatalf("unexpected isError: %v", res)
	}
	structured, _ := result["structuredContent"].(map[string]any)
	if structured == nil {
		t.Fatalf("no structuredContent: %v", res)
	}
	keys := make([]string, 0, len(structured))
	for k := range structured {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, want.ResultKeys) {
		t.Fatalf("keys %v, want %v in %v", keys, want.ResultKeys, structured)
	}
	// The text copy is the same JSON.
	var text map[string]any
	if err := json.Unmarshal([]byte(result["content"].([]any)[0].(map[string]any)["text"].(string)), &text); err != nil || fmt.Sprint(text) != fmt.Sprint(structured) {
		t.Fatalf("text copy differs from structuredContent: %v", err)
	}
	for path, w := range want.ResultValues {
		got, ok := atPath(structured, path)
		if !ok {
			t.Fatalf("%s: missing path %s in %v", name, path, structured)
		}
		if exp := resolve(w); fmt.Sprint(got) != fmt.Sprint(exp) {
			t.Fatalf("%s at %s: got %v (%T), want %v (%T)", name, path, got, got, exp, exp)
		}
	}
	for path, n := range want.ResultLengths {
		got, ok := atPath(structured, path)
		arr, isArr := got.([]any)
		if !ok || !isArr || len(arr) != n {
			t.Fatalf("%s: length at %s = %v, want %d", name, path, got, n)
		}
	}
}
