package attachments_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/storage"
	"go.laravel.com/webtest"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

const appKey = "base64:dGVzdC1hcHAta2V5LWZvci1zcC1hcGktZ28tMzJieXRlcyE="

const base = "/api/v1/sp_attachments/rpc/"

func customers() *schema.TableSchema {
	return schema.NewTable("customers").Column("name", schema.TypeText).Column("photo_id", schema.TypeUUID).
		Relation(schema.BelongsTo("photo", "sp_attachments", "photo_id"))
}

// newApp is an app with the attachments module on, both attachment disks
// faked, a `customers` table to link files to, and user 1 signed in.
func newApp(t *testing.T, env map[string]string, configure ...func(*spapi.Registry)) *laraveltest.Client {
	t.Helper()
	vars := map[string]string{
		"APP_KEY": appKey, "SP_LARAVEL_API_AUDIT_LOG_ENABLED": "false", "QUEUE_CONNECTION": "sync",
		// the fixture tables (CreateAttachmentTables) have UUID keys
		"SP_API_ID_TYPE": "uuid",
	}
	maps.Copy(vars, env)
	c := testapp.AutoConfigured(t, []*schema.TableSchema{customers()}, func(r *spapi.Registry) {
		r.Authorizer(access.AllowAll)
		for _, fn := range configure {
			fn(r)
		}
	}, laraveltest.Env(vars), laraveltest.FakeDisk("local", "public"))
	testapp.CreateAttachmentTables(t, c, vars["SP_ENABLE_TENANT_ID"] == "true")
	ctx := c.Context()
	id := "integer primary key autoincrement"
	if db.From(ctx).Dialect() == db.Postgres {
		id = "bigserial primary key"
	}
	if _, err := db.From(ctx).Exec(ctx, `create table customers (id `+id+`, name text, photo_id `+map[bool]string{true: "uuid", false: "varchar(36)"}[db.From(ctx).Dialect() == db.Postgres]+`)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.From(ctx).Exec(ctx, `insert into customers (name) values ('Acme')`); err != nil {
		t.Fatal(err)
	}
	return c.WithContext(func(ctx context.Context) context.Context { return crud.WithActor(ctx, "1") })
}

func guest(c *laraveltest.Client) *laraveltest.Client {
	return c.WithContext(func(ctx context.Context) context.Context { return crud.WithActor(ctx, "") })
}

func core(c *laraveltest.Client) *attachments.Core { return spapi.From(c.Context()).Attachments() }

var png10 = func() []byte {
	// a 200x100 PNG
	var buf bytes.Buffer
	buf.Write(makePNGBytes(200, 100))
	return buf.Bytes()
}()

func makePNGBytes(w, h int) []byte {
	t := &testing.T{}
	return makePNG(t, w, h)
}

type envelope struct {
	Success   bool           `json:"success"`
	ErrorCode int            `json:"error_code"`
	Message   string         `json:"message"`
	Data      map[string]any `json:"data"`
	Errors    map[string]any `json:"errors"`
}

func decode(t *testing.T, res *webtest.Response) envelope {
	t.Helper()
	var e envelope
	if err := json.Unmarshal([]byte(res.Body), &e); err != nil {
		t.Fatalf("not an envelope: %v: %s", err, res.Body)
	}
	return e
}

func upload(t *testing.T, c *laraveltest.Client, name string, content []byte, fields url.Values) *webtest.Response {
	t.Helper()
	return c.WithHeader("Accept", "application/json").Upload(base+"upload", fields, webtest.File{Field: "file", Name: name, Content: content})
}

func mustUpload(t *testing.T, c *laraveltest.Client, name string, content []byte, fields url.Values) map[string]any {
	t.Helper()
	res := upload(t, c, name, content, fields)
	if res.Status != 200 {
		t.Fatalf("upload %s = %d: %s", name, res.Status, res.Body)
	}
	return decode(t, res).Data
}

// storedPath is where the row keeps the file: the one thing a response never says.
func storedPath(t *testing.T, c *laraveltest.Client, id string) (disk, path string) {
	t.Helper()
	ctx := c.Context()
	q := func() *db.Query { return db.Table("sp_attachments").WhereRaw("cast(id as text) = ?", id) }
	disk, err := q().Value[string](ctx, "disk")
	if err != nil {
		t.Fatal(err)
	}
	path, err = q().Value[string](ctx, "path")
	if err != nil {
		t.Fatal(err)
	}
	return disk, path
}

func TestUploadStoresTheFileAndNeverShowsWhereItIs(t *testing.T) {
	c := newApp(t, nil)
	// the name says text, the bytes say PNG: the bytes win
	res := upload(t, c, "photo.txt", png10, nil)
	res.AssertStatus(200)
	body := decode(t, res)
	d := body.Data
	if d["mime_type"] != "image/png" || d["filename"] != "photo.txt" || d["visibility"] != "private" || d["size"] != float64(len(png10)) {
		t.Fatalf("data = %v", d)
	}
	for _, leak := range []string{`"disk"`, `"path"`, "attachments/private", "storage/", "/tmp"} {
		if strings.Contains(res.Body, leak) {
			t.Errorf("the response carries %q: %s", leak, res.Body)
		}
	}
	for _, want := range []string{"url", "download_url"} {
		if s, _ := d[want].(string); !strings.Contains(s, "/sp_attachments/rpc/"+d["id"].(string)) {
			t.Errorf("%s = %v", want, d[want])
		}
	}
	disk, path := storedPath(t, c, d["id"].(string))
	if disk != "local" || !strings.HasPrefix(path, "attachments/private/") {
		t.Fatalf("stored at %s:%s", disk, path)
	}
	c.Disk("local").AssertExists(path)

	// the generic CRUD read never carries them either
	show := c.WithHeader("Accept", "application/json").Get("/api/v1/sp_attachments/" + d["id"].(string))
	show.AssertStatus(200)
	if strings.Contains(show.Body, `"disk"`) || strings.Contains(show.Body, `"path"`) {
		t.Errorf("show leaks: %s", show.Body)
	}
	list := c.WithHeader("Accept", "application/json").Get("/api/v1/sp_attachments")
	if strings.Contains(list.Body, `"disk"`) || strings.Contains(list.Body, `"path"`) {
		t.Errorf("list leaks: %s", list.Body)
	}
}

func TestUploadRefusesBlockedTypes(t *testing.T) {
	c := newApp(t, nil)
	for name, content := range map[string][]byte{
		"shell.php":   []byte("hello"),
		"notes.txt":   []byte("<?php system($_GET['c']); ?>"), // by content
		"run.sh":      []byte("echo hi"),
		"report.pdf":  []byte("MZ\x90\x00\x03\x00\x00\x00\x04\x00\x00\x00\xff\xff\x00\x00"), // a Windows executable named pdf
		"archive.PHP": []byte("x"),
	} {
		res := upload(t, c, name, content, nil)
		res.AssertStatus(422)
		e := decode(t, res)
		if e.ErrorCode != 10004 || e.Message != "File type not allowed for upload" {
			t.Errorf("%s: %d %q", name, e.ErrorCode, e.Message)
		}
	}
	c.AssertDatabaseEmpty("sp_attachments")
}

func TestUploadNeedsSignInAndAFile(t *testing.T) {
	c := newApp(t, nil)
	guest(c).WithHeader("Accept", "application/json").Upload(base+"upload", nil, webtest.File{Field: "file", Name: "a.txt", Content: []byte("x")}).
		AssertStatus(401)
	res := c.WithHeader("Accept", "application/json").Upload(base+"upload", url.Values{"title": {"x"}})
	res.AssertStatus(422)
	if e := decode(t, res); e.ErrorCode != 10004 || e.Errors["file"] == nil {
		t.Fatalf("%+v", e)
	}
}

func TestUploadOverTheLimitIsAFieldError(t *testing.T) {
	c := newApp(t, map[string]string{"SP_ATTACHMENTS_MAX_UPLOAD_KB": "1"})
	res := upload(t, c, "big.png", bytes.Repeat([]byte("a"), 2048), nil)
	res.AssertStatus(422)
	if e := decode(t, res); e.Errors["file"] == nil {
		t.Fatalf("%s", res.Body)
	}
	c.AssertDatabaseEmpty("sp_attachments")
}

func TestUploadValidatesTheFormFields(t *testing.T) {
	c := newApp(t, nil)
	for _, f := range []url.Values{
		{"visibility": {"secret"}}, {"w": {"5"}}, {"h": {"9999"}}, {"fit": {"stretch"}}, {"temp_timeout_minutes": {"0"}},
		{"temp_timeout_at": {"not a date"}}, {"title": {strings.Repeat("x", 256)}},
	} {
		res := upload(t, c, "a.png", png10, f)
		res.AssertStatus(422)
		if e := decode(t, res); e.ErrorCode != 10004 || len(e.Errors) == 0 {
			t.Errorf("%v: %s", f, res.Body)
		}
	}
	c.AssertDatabaseEmpty("sp_attachments")
}

func TestLinkingAndUnlinkingFilesToARecord(t *testing.T) {
	c := newApp(t, nil)
	a := mustUpload(t, c, "a.png", png10, url.Values{"record_type": {"customers"}, "record_id": {"1"}, "collection_name": {"avatars"}})
	id := a["id"].(string)

	list := c.WithHeader("Accept", "application/json").Get(base + "record/customers/1")
	list.AssertStatus(200)
	var out struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal([]byte(list.Body), &out)
	if len(out.Data) != 1 || out.Data[0]["collection_name"] != "avatars" || out.Data[0]["attachment"].(map[string]any)["id"] != id {
		t.Fatalf("links = %s", list.Body)
	}
	if strings.Contains(list.Body, `"disk"`) || strings.Contains(list.Body, `"path"`) {
		t.Errorf("record links leak: %s", list.Body)
	}

	b := mustUpload(t, c, "b.png", png10, nil)
	for range 2 { // linking twice is idempotent
		res := c.PostJSON(base+"record/customers/1", map[string]any{"attachment_ids": []string{b["id"].(string)}, "collection_name": "docs"})
		res.AssertStatus(200)
	}
	c.AssertDatabaseCount("sp_attachment_links", 2)

	// one bad id stops the batch before anything is linked
	res := c.PostJSON(base+"record/customers/1", map[string]any{"attachment_ids": []string{id, "3f2504e0-4f89-41d3-9a0c-0305e82c3301"}, "collection_name": "batch"})
	res.AssertStatus(404)
	c.AssertDatabaseCount("sp_attachment_links", 2)

	c.DeleteJSON(base+"record/customers/1/"+b["id"].(string)+"?collection_name=docs", nil).AssertStatus(200)
	c.AssertDatabaseCount("sp_attachment_links", 1)
	missing := c.WithHeader("Accept", "application/json").Delete(base + "record/customers/1/" + b["id"].(string))
	missing.AssertStatus(404)
	if !strings.Contains(missing.Body, `"message":"Link not found"`) || strings.Contains(missing.Body, "success") {
		t.Errorf("want the bare shape: %s", missing.Body)
	}
	c.AssertDatabaseCount("sp_attachments", 2) // unlinking keeps the files
}

func TestUnknownRecordIsABareNotFound(t *testing.T) {
	c := newApp(t, map[string]string{"SP_ATTACHMENTS_VALIDATE_RECORD_EXISTS": "true"})
	res := upload(t, c, "a.png", png10, url.Values{"record_type": {"customers"}, "record_id": {"999"}})
	res.AssertStatus(404)
	if !strings.Contains(res.Body, `"message":"Target record not found"`) {
		t.Errorf("%s", res.Body)
	}
	c.AssertDatabaseEmpty("sp_attachments")
}

func TestReplaceOldDropsTheEarlierFilesOfTheCollection(t *testing.T) {
	c := newApp(t, nil)
	f := url.Values{"record_type": {"customers"}, "record_id": {"1"}, "collection_name": {"avatar"}}
	first := mustUpload(t, c, "a.png", png10, f)
	_, firstPath := storedPath(t, c, first["id"].(string))
	f.Set("replace_old", "true")
	second := mustUpload(t, c, "b.png", png10, f)
	c.AssertDatabaseCount("sp_attachments", 1)
	c.AssertDatabaseCount("sp_attachment_links", 1)
	c.AssertDatabaseHas("sp_attachments", db.Values{"id": second["id"]})
	c.Disk("local").AssertMissing(firstPath)
}

func TestViewServesRangesAndLocksTheHeadersDown(t *testing.T) {
	c := newApp(t, nil)
	body := []byte("0123456789abcdefghij")
	// plain text is an upload that is never shown inline
	d := mustUpload(t, c, "note.txt", body, nil)
	id := d["id"].(string)
	img := mustUpload(t, c, "pic.png", png10, nil)

	res := c.Get(base + id + "/view")
	res.AssertStatus(200)
	if res.Body != string(body) {
		t.Fatalf("body = %q", res.Body)
	}
	h := res.Header
	if h.Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Errorf("CSP = %q", h.Get("Content-Security-Policy"))
	}
	if h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("nosniff = %q", h.Get("X-Content-Type-Options"))
	}
	if !strings.HasPrefix(h.Get("Content-Disposition"), "attachment;") {
		t.Errorf("text served as %q", h.Get("Content-Disposition"))
	}
	if h.Get("Accept-Ranges") != "bytes" {
		t.Errorf("Accept-Ranges = %q", h.Get("Accept-Ranges"))
	}

	pic := c.Get(base + img["id"].(string) + "/view")
	if !strings.HasPrefix(pic.Header.Get("Content-Disposition"), "inline;") || pic.Header.Get("Content-Type") != "image/png" {
		t.Errorf("png served as %q %q", pic.Header.Get("Content-Disposition"), pic.Header.Get("Content-Type"))
	}

	part := c.WithHeader("Range", "bytes=2-5").Get(base + id + "/view")
	part.AssertStatus(206)
	if part.Body != "2345" || part.Header.Get("Content-Range") != "bytes 2-5/20" {
		t.Errorf("206: %q %q", part.Body, part.Header.Get("Content-Range"))
	}
	for _, name := range []string{"Content-Security-Policy", "X-Content-Type-Options"} {
		if part.Header.Get(name) == "" {
			t.Errorf("%s is missing on a range answer", name)
		}
	}
	suffix := c.WithHeader("Range", "bytes=-4").Get(base + id + "/view")
	if suffix.Status != 206 || suffix.Body != "ghij" {
		t.Errorf("suffix range: %d %q", suffix.Status, suffix.Body)
	}
	bad := c.WithHeader("Range", "bytes=500-600").Get(base + id + "/view")
	bad.AssertStatus(416)
	if bad.Header.Get("Content-Range") != "bytes */20" {
		t.Errorf("416 Content-Range = %q", bad.Header.Get("Content-Range"))
	}

	dl := c.Get(base + id + "/download")
	dl.AssertStatus(200)
	if cd := dl.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "note.txt") {
		t.Errorf("download disposition = %q", cd)
	}
}

func TestStoredHTMLNeverRunsInline(t *testing.T) {
	c := newApp(t, nil)
	d := mustUpload(t, c, "page.html", []byte("<html><script>alert(1)</script></html>"), nil)
	res := c.Get(base + d["id"].(string) + "/view")
	res.AssertStatus(200)
	if !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment;") || res.Header.Get("X-Content-Type-Options") != "nosniff" ||
		res.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Errorf("headers: %v", res.Header)
	}
}

func TestMissingAttachmentsAreBareNotFound(t *testing.T) {
	c := newApp(t, nil)
	for _, id := range []string{"3f2504e0-4f89-41d3-9a0c-0305e82c3301", "not-a-uuid", "1"} {
		for _, tail := range []string{"/view", "/download"} {
			res := c.Get(base + id + tail)
			res.AssertStatus(404)
			if !strings.Contains(res.Body, `"message":"Attachment not found"`) || strings.Contains(res.Body, "success") {
				t.Errorf("%s%s: %s", id, tail, res.Body)
			}
		}
	}
	d := mustUpload(t, c, "a.png", png10, nil)
	_, path := storedPath(t, c, d["id"].(string))
	if err := storage.Use("local").Delete(c.Context(), path); err != nil {
		t.Fatal(err)
	}
	res := c.Get(base + d["id"].(string) + "/view")
	res.AssertStatus(404)
	if !strings.Contains(res.Body, "File not found on disk") {
		t.Errorf("%s", res.Body)
	}
	guest(c).Get(base + d["id"].(string) + "/view").AssertStatus(401)
}

func TestTemporaryFilesExpireAndAreCleaned(t *testing.T) {
	c := newApp(t, nil)
	d := mustUpload(t, c, "t.png", png10, url.Values{"as_temp": {"true"}, "record_type": {"customers"}, "record_id": {"1"}, "temp_timeout_minutes": {"30"}})
	if d["visibility"] != "temp_private" || d["temp_timeout"] == nil {
		t.Fatalf("%v", d)
	}
	keep := mustUpload(t, c, "keep.png", png10, nil)
	id := d["id"].(string)
	_, path := storedPath(t, c, id)

	c.Get(base + id + "/view").AssertStatus(200)
	c.Travel(31 * time.Minute)
	gone := c.Get(base + id + "/view")
	gone.AssertStatus(410)
	if !strings.Contains(gone.Body, "Attachment has expired") {
		t.Errorf("%s", gone.Body)
	}

	rep, err := core(c).CleanTemp(c.Context(), attachments.CleanOptions{DryRun: true})
	if err != nil || rep.Found != 1 || rep.Deleted != 0 {
		t.Fatalf("dry run = %+v, %v", rep, err)
	}
	c.Disk("local").AssertExists(path)
	rep, err = core(c).CleanTemp(c.Context(), attachments.CleanOptions{})
	if err != nil || rep.Found != 1 || rep.Deleted != 1 || rep.Failed != 0 {
		t.Fatalf("clean = %+v, %v", rep, err)
	}
	c.Disk("local").AssertMissing(path)
	c.AssertDatabaseCount("sp_attachments", 1)
	c.AssertDatabaseHas("sp_attachments", db.Values{"id": keep["id"]})
	c.AssertDatabaseCount("sp_attachment_links", 0)
	if _, err := core(c).CleanTemp(c.Context(), attachments.CleanOptions{Minutes: -1}); err == nil {
		t.Error("a negative retention is accepted")
	}
}

func TestCloneTempMakesATemporaryCopy(t *testing.T) {
	c := newApp(t, nil)
	src := mustUpload(t, c, "a.png", png10, nil)
	res := c.PostJSON(base+"clone-temp", map[string]any{"attachment_id": src["id"], "temp_timeout_minutes": 10})
	res.AssertStatus(200)
	cp := decode(t, res).Data
	if cp["id"] == src["id"] || cp["visibility"] != "temp_private" || cp["filename"] != "a.png" {
		t.Fatalf("%v", cp)
	}
	_, p1 := storedPath(t, c, src["id"].(string))
	_, p2 := storedPath(t, c, cp["id"].(string))
	if p1 == p2 {
		t.Fatal("the copy shares the source's file")
	}
	c.Disk("local").AssertExists(p1).AssertExists(p2)
	c.PostJSON(base+"clone-temp", map[string]any{"attachment_id": "3f2504e0-4f89-41d3-9a0c-0305e82c3301"}).AssertStatus(404)
	c.PostJSON(base+"clone-temp", map[string]any{}).AssertStatus(422)
}

func TestDeletingARowRemovesItsFileAfterCommit(t *testing.T) {
	c := newApp(t, nil)
	d := mustUpload(t, c, "a.png", png10, nil)
	_, path := storedPath(t, c, d["id"].(string))
	c.WithHeader("Accept", "application/json").Delete("/api/v1/sp_attachments/" + d["id"].(string)).AssertStatus(200)
	c.AssertDatabaseEmpty("sp_attachments")
	c.Disk("local").AssertMissing(path)
	// the generic create is off: rows come from the upload functions
	c.PostJSON("/api/v1/sp_attachments", map[string]any{"disk": "local", "path": "../../etc/passwd", "filename": "x", "mime_type": "text/plain", "size": 1}).
		AssertStatus(403)
}

func TestFoldersLifecycle(t *testing.T) {
	c := newApp(t, nil)
	res := c.PostJSON(base+"folders", map[string]any{"name": "Docs"})
	res.AssertStatus(200)
	f := decode(t, res).Data
	if f["scope"] != "internal" || f["visibility"] != "private" {
		t.Fatalf("defaults: %v", f)
	}
	id := f["id"].(string)
	c.PostJSON(base+"folders", map[string]any{}).AssertStatus(422)
	c.PostJSON(base+"folders", map[string]any{"name": "x", "visibility": "secret"}).AssertStatus(422)
	c.PutJSON(base+"folders/"+id, map[string]any{"name": "Docs 2"}).AssertStatus(200)
	list := c.WithHeader("Accept", "application/json").Get(base + "folders")
	list.AssertStatus(200)
	if !strings.Contains(list.Body, "Docs 2") {
		t.Errorf("%s", list.Body)
	}
	a := mustUpload(t, c, "a.png", png10, url.Values{"folder_id": {id}})
	if a["folder_id"] != id {
		t.Fatalf("%v", a)
	}
	c.DeleteJSON(base+"folders/"+id, nil).AssertStatus(200)
	c.AssertDatabaseEmpty("sp_attachment_folders")
}

func TestRestrictedFolderDeleteRefusesANonEmptyFolder(t *testing.T) {
	c := newApp(t, map[string]string{"SP_ATTACHMENTS_FOLDER_DELETE_STRATEGY": "restrict", "SP_ATTACHMENTS_VALIDATE_FOLDER_EXISTS": "true"})
	id := decode(t, c.PostJSON(base+"folders", map[string]any{"name": "Docs"})).Data["id"].(string)
	mustUpload(t, c, "a.png", png10, url.Values{"folder_id": {id}})
	c.DeleteJSON(base+"folders/"+id, nil).AssertStatus(409)
	c.AssertDatabaseCount("sp_attachment_folders", 1)
	// an upload into a folder that does not exist is refused
	res := upload(t, c, "b.png", png10, url.Values{"folder_id": {"3f2504e0-4f89-41d3-9a0c-0305e82c3301"}})
	res.AssertStatus(422)
	if e := decode(t, res); e.Message != "Folder not found" {
		t.Errorf("%q", e.Message)
	}
}

func TestReadTimeResizeAndThePixelCap(t *testing.T) {
	c := newApp(t, map[string]string{
		"SP_ATTACHMENTS_READ_RESIZING": "true", "SP_ATTACHMENTS_MAX_PIXELS": "1000000",
		"SP_ATTACHMENTS_IMAGE_SIZES": "thumb:50x50:crop",
	})
	d := mustUpload(t, c, "a.png", png10, nil)
	id := d["id"].(string)
	res := c.Get(base + id + "/view?w=100&format=png")
	res.AssertStatus(200)
	if w, h := decodeSize(t, []byte(res.Body)); w != 100 || h != 50 {
		t.Errorf("resized to %dx%d", w, h)
	}
	if res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("a resized image lost its hardening headers")
	}
	if w, h := decodeSize(t, []byte(c.Get(base+id+"/view?size_name=thumb").Body)); w != 50 || h != 50 {
		t.Errorf("thumb %dx%d", w, h)
	}
	for _, q := range []string{"w=5", "w=99999", "w=100&fit=stretch", "w=100&format=bmp", "size_name=nope"} {
		c.Get(base + id + "/view?" + q).AssertStatus(422)
	}
	// webp is in the default format list and PHP serves it
	wres := c.Get(base + id + "/view?w=100&format=webp")
	wres.AssertStatus(200)
	if ct := wres.Header.Get("Content-Type"); ct != "image/webp" {
		t.Errorf("format=webp answered %q", ct)
	}
	// without resize params the original is sent as is
	if got := c.Get(base + id + "/view").Body; got != string(png10) {
		t.Error("the original bytes changed")
	}

	// a 30000 x 30000 canvas in a header-only PNG: refused at upload from the header, never decoded
	res = upload(t, c, "huge.png", bigHeaderPNG(30000, 30000), url.Values{"w": {"100"}})
	res.AssertStatus(422)
	c.AssertDatabaseCount("sp_attachments", 1)
}

func TestUploadResizeOnUpload(t *testing.T) {
	c := newApp(t, nil)
	d := mustUpload(t, c, "a.png", png10, url.Values{"w": {"40"}, "h": {"40"}, "fit": {"crop"}})
	_, path := storedPath(t, c, d["id"].(string))
	got, err := storage.Use("local").Get(c.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := decodeSize(t, got); w != 40 || h != 40 {
		t.Errorf("stored %dx%d", w, h)
	}
	if d["size"] != float64(len(got)) {
		t.Errorf("size %v, stored %d", d["size"], len(got))
	}
}

func TestPreviewUrlIsSignedAndOpenToGuests(t *testing.T) {
	c := newApp(t, map[string]string{"SP_ATTACHMENTS_PREVIEW_URL_ENABLED": "true", "SP_ATTACHMENTS_PREVIEW_URL_TTL_SECONDS": "60"})
	d := mustUpload(t, c, "a.png", png10, nil)
	link, _ := d["preview_url"].(string)
	if link == "" {
		t.Fatalf("no preview_url: %v", d)
	}
	u, _ := url.Parse(link)
	path := u.Path + "?" + u.RawQuery
	g := guest(c)
	if res := g.Get(path); res.Status != 200 || res.Body != string(png10) {
		t.Fatalf("preview = %d", res.Status)
	}
	for _, mut := range []func(url.Values){
		func(q url.Values) { q.Set("signature", strings.Repeat("0", 64)) },
		func(q url.Values) { q.Set("expires", "1") },
		func(q url.Values) { q.Set("tenant", "other") },
		func(q url.Values) { q.Del("signature") },
	} {
		q := u.Query()
		mut(q)
		res := g.Get(u.Path + "?" + q.Encode())
		res.AssertStatus(410)
		if !strings.Contains(res.Body, "Invalid or expired preview URL") {
			t.Errorf("%s", res.Body)
		}
	}
	// a valid signature for another id gives the same answer, not a 404 that tells an id exists
	other := strings.Replace(u.Path, d["id"].(string), "3f2504e0-4f89-41d3-9a0c-0305e82c3301", 1)
	g.Get(other + "?" + u.RawQuery).AssertStatus(410)
	c.Travel(2 * time.Minute)
	g.Get(path).AssertStatus(410)
}

func TestNoPreviewUrlByDefault(t *testing.T) {
	c := newApp(t, nil)
	d := mustUpload(t, c, "a.png", png10, nil)
	if _, ok := d["preview_url"]; ok {
		t.Errorf("preview_url is on by default: %v", d)
	}
}

func TestUploadFiresTheAuditHookAfterCommit(t *testing.T) {
	c := newApp(t, map[string]string{"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "true"})
	testapp.CreateAuditTable(t, c, true)
	d := mustUpload(t, c, "a.png", png10, nil)
	c.AssertDatabaseHas("sp_audit_logs", db.Values{"entity_name": "sp_attachments", "entity_id": d["id"], "event": "created"})
	// the audit row never carries the storage location either
	ctx := c.Context()
	rows, err := db.Table("sp_audit_logs").Pluck[string](ctx, "new_data")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range rows {
		if strings.Contains(s, "attachments/private") || strings.Contains(s, `"disk"`) {
			t.Errorf("audit leaks the location: %s", s)
		}
	}
}

func TestEmptyBodyAndGarbageJSONAreClientErrors(t *testing.T) {
	c := newApp(t, nil)
	c.PostBody(base+"clone-temp", "application/json", []byte("{not json")).AssertStatus(422)
	c.PostBody(base+"folders", "application/json", []byte("[1]")).AssertStatus(422)
	c.WithHeader("Accept", "application/json").Get(base + "nothing-here").AssertStatus(404)
	c.WithHeader("Accept", "application/json").Get(base + "upload").AssertStatus(405)
}

func TestTheCoreNeedsNoRequest(t *testing.T) {
	c := newApp(t, nil)
	k := core(c)
	ctx := c.Context()
	caller := crud.Caller{ActorID: "mcp"}
	row, err := k.UploadBytes(ctx, caller, "hello.txt", []byte("hello world"), attachments.Options{})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := row["id"].(string)
	if _, ok := k.Present(ctx, row)["path"]; ok {
		t.Error("Present keeps path")
	}
	slice, err := k.ReadRange(ctx, row, 6, 100)
	if err != nil || string(slice.Bytes) != "world" || slice.Total != 11 {
		t.Fatalf("ReadRange = %+v, %v", slice, err)
	}
	if _, err := k.ReadRange(ctx, row, 11, 5); attachments.KindOf(err) != attachments.KindRange {
		t.Errorf("past the end: %v", err)
	}
	if _, err := k.Find(ctx, caller, "nope"); attachments.KindOf(err) != attachments.KindNotFound {
		t.Errorf("Find: %v", err)
	}
	rows, next, err := k.List(ctx, caller, attachments.ListFilter{Limit: 1})
	if err != nil || len(rows) != 1 || next != "" {
		t.Fatalf("List = %d rows, next %q, %v", len(rows), next, err)
	}
	if rows[0]["id"] != id {
		t.Errorf("listed %v", rows[0]["id"])
	}
	// a blocked type is refused the same way as over HTTP
	if _, err := k.UploadBytes(ctx, caller, "x.php", []byte("a"), attachments.Options{}); attachments.KindOf(err) != attachments.KindTypeBlocked {
		t.Errorf("blocked: %v", err)
	}
}

func TestListPagesByCursor(t *testing.T) {
	c := newApp(t, nil)
	k := core(c)
	ctx := c.Context()
	caller := crud.Caller{ActorID: "mcp"}
	for i := range 5 {
		if _, err := k.UploadBytes(ctx, caller, "f"+string(rune('a'+i))+".txt", []byte("x"), attachments.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	cursor := ""
	for pages := 0; pages < 10; pages++ {
		rows, next, err := k.List(ctx, caller, attachments.ListFilter{Limit: 2, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			id := r["id"].(string)
			if seen[id] {
				t.Fatalf("%s listed twice", id)
			}
			seen[id] = true
		}
		if next == "" {
			break
		}
		cursor = next
	}
	if len(seen) != 5 {
		t.Fatalf("paged over %d of 5 rows", len(seen))
	}
}

var _ = io.EOF
var _ = http.StatusOK

func TestTenantsNeverSeeEachOthersFiles(t *testing.T) {
	c := newApp(t, map[string]string{"SP_ENABLE_TENANT_ID": "true"})
	a, b := c.WithHeader("X-Tenant-ID", "A"), c.WithHeader("X-Tenant-ID", "B")
	d := mustUpload(t, a, "a.png", png10, url.Values{"as_temp": {"true"}})
	b1 := mustUpload(t, b, "b.png", png10, url.Values{"as_temp": {"true"}})
	id := d["id"].(string)
	a.Get(base + id + "/view").AssertStatus(200)
	b.Get(base + id + "/view").AssertStatus(404)
	b.Get(base + id + "/download").AssertStatus(404)
	b.PostJSON(base+"clone-temp", map[string]any{"attachment_id": id}).AssertStatus(404)
	list := b.WithHeader("Accept", "application/json").Get("/api/v1/sp_attachments")
	if strings.Contains(list.Body, id) || !strings.Contains(list.Body, b1["id"].(string)) {
		t.Errorf("tenant B lists %s", list.Body)
	}
	c.WithHeader("Accept", "application/json").Get(base + id + "/view").AssertStatus(400) // no tenant header

	// the cleanup job has no request: it reaches every tenant
	c.Travel(2 * 24 * time.Hour)
	rep, err := core(c).CleanTemp(c.Context(), attachments.CleanOptions{})
	if err != nil || rep.Deleted != 2 || rep.Failed != 0 {
		t.Fatalf("clean = %+v, %v", rep, err)
	}
	c.AssertDatabaseEmpty("sp_attachments")
}

// PHP's AttachmentTrigger::afterRead adds `url`, `download_url` and (when
// enabled) `preview_url` to every attachment a list or a show returns, and
// RelationshipResolver adds them to an embedded attachment. The values are the
// ones the upload answers with.
func TestGenericReadsAndIncludesCarryTheFileURLs(t *testing.T) {
	c := newApp(t, map[string]string{"SP_ATTACHMENTS_PREVIEW_URL_ENABLED": "true"})
	priv := mustUpload(t, c, "a.png", png10, nil)
	pub := mustUpload(t, c, "b.png", png10, url.Values{"visibility": {"public"}})
	json := c.WithHeader("Accept", "application/json")
	same := func(label string, got map[string]any, want map[string]any) {
		t.Helper()
		for _, k := range []string{"download_url", "url"} {
			if s, _ := got[k].(string); s == "" || s != want[k] {
				t.Errorf("%s: %s = %v, want %v", label, k, got[k], want[k])
			}
		}
		if _, want := want["preview_url"]; want != (got["preview_url"] != nil) {
			t.Errorf("%s: preview_url = %v, upload had %v", label, got["preview_url"], want)
		}
	}
	type one struct {
		Data map[string]any `json:"data"`
	}
	type many struct {
		Data []map[string]any `json:"data"`
	}
	same("show private", json.Get("/api/v1/sp_attachments/" + priv["id"].(string)).AssertOK().JSON[one]().Data, priv)
	same("show public", json.Get("/api/v1/sp_attachments/" + pub["id"].(string)).AssertOK().JSON[one]().Data, pub)
	rows := json.Get("/api/v1/sp_attachments?sortby=id&order=asc").AssertOK().JSON[many]().Data
	if len(rows) != 2 {
		t.Fatalf("rows = %d", len(rows))
	}
	for _, row := range rows {
		want := priv
		if row["id"] == pub["id"] {
			want = pub
		}
		same("list "+row["id"].(string), row, want)
		if _, leaks := row["path"]; leaks {
			t.Errorf("list leaks path: %v", row)
		}
	}
	// a select that leaves the file location out still gets the URLs (view form)
	sel := json.Get("/api/v1/sp_attachments?select=id,filename").AssertOK().JSON[many]().Data[0]
	if sel["url"] == nil || sel["download_url"] == nil {
		t.Errorf("select dropped the URLs: %v", sel)
	}

	ctx := c.Context()
	if _, err := db.From(ctx).Exec(ctx, `update customers set photo_id = ? where id = 1`, pub["id"]); err != nil {
		t.Fatal(err)
	}
	photo := json.Get("/api/v1/customers/1?with=photo(*)").AssertOK().JSON[one]().Data["photo"].(map[string]any)
	same("include", photo, pub)
}

// PHP's preview route reads the tenant from `?tenant=` (it is signed into the
// URL) and needs no X-Tenant-ID header, so an <img src> works with tenancy on.
func TestPreviewUrlNeedsNoTenantHeaderLikePHP(t *testing.T) {
	c := newApp(t, map[string]string{"SP_ENABLE_TENANT_ID": "true", "SP_ATTACHMENTS_PREVIEW_URL_ENABLED": "true", "SP_ATTACHMENTS_PREVIEW_URL_TTL_SECONDS": "60"})
	a := c.WithHeader("X-Tenant-ID", "A")
	d := mustUpload(t, a, "a.png", png10, nil)
	link, _ := d["preview_url"].(string)
	if link == "" {
		t.Fatalf("no preview_url: %v", d)
	}
	u, _ := url.Parse(link)
	if u.Query().Get("tenant") != "A" {
		t.Fatalf("the URL carries tenant %q", u.Query().Get("tenant"))
	}
	res := guest(c).Get(u.Path + "?" + u.RawQuery)
	if res.Status != 200 || res.Body != string(png10) {
		t.Fatalf("preview without the header = %d %s", res.Status, res.Body)
	}
	// only the preview is open: view still needs the header
	guest(c).Get(base + d["id"].(string) + "/view").AssertStatus(400)
}
