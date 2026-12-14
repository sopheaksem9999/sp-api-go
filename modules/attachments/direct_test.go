package attachments_test

import (
	"bytes"
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.laravel.com/laraveltest"
	"go.laravel.com/storage"
	"go.laravel.com/webtest"

	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
)

var directOn = map[string]string{"SP_ATTACHMENTS_DIRECT_UPLOAD_ENABLED": "true"}

type stubDirect struct{}

func (stubDirect) Supports(context.Context, string) bool { return true }
func (stubDirect) Presign(_ context.Context, _, key string, _ time.Duration) (attachments.Signed, error) {
	return attachments.Signed{URL: "https://bucket.example/" + key + "?sig=x", Method: "PUT", Headers: map[string]string{"x-amz-acl": "private"}}, nil
}

// putObject is the browser's PUT to the presigned URL, as far as the app can
// tell: the object appears on the disk.
func putObject(t *testing.T, c *laraveltest.Client, key string, body []byte) {
	t.Helper()
	if err := storage.Use("local").WriteStream(c.Context(), key, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
}

func TestDirectUploadIsOffByDefault(t *testing.T) {
	c := newApp(t, nil)
	for _, fn := range []string{"create-upload-url", "complete-upload", "create-multipart-upload", "sign-multipart-part", "abort-multipart-upload", "complete-multipart-upload"} {
		res := c.PostJSON(base+fn, map[string]any{"filename": "a.png", "key": "k", "upload_token": "t", "expires_at": 1, "upload_id": "u", "part_number": 1, "visibility": "private", "parts": []any{map[string]any{"part_number": 1, "etag": "e"}}})
		res.AssertStatus(404)
		if !strings.Contains(res.Body, "Direct upload is disabled") {
			t.Errorf("%s: %s", fn, res.Body)
		}
	}
}

func TestDirectUploadOnADiskThatCannotPresignPostsThroughTheServer(t *testing.T) {
	c := newApp(t, directOn)
	res := c.PostJSON(base+"create-upload-url", map[string]any{"filename": "doc.png", "content_type": "image/png"})
	res.AssertStatus(200)
	d := decode(t, res).Data
	if d["upload_url"] != nil || !strings.HasSuffix(d["complete_endpoint"].(string), "/sp_attachments/rpc/complete-upload") {
		t.Fatalf("%v", d)
	}
	// PHP echoes the disk the upload token is bound to (createUploadUrl)
	if disk, _ := d["disk"].(string); disk == "" {
		t.Errorf("create-upload-url carries no disk: %v", d)
	}
	if strings.Contains(res.Body, `"path"`) {
		t.Errorf("leaks the storage path: %s", res.Body)
	}
	done := c.WithHeader("Accept", "application/json").Upload(base+"complete-upload", url.Values{
		"key": {d["key"].(string)}, "upload_token": {d["upload_token"].(string)}, "expires_at": {"0"},
	}, webtest.File{Field: "file", Name: "doc.png", Content: png10})
	// expires_at 0 is not the issued one: the token binds it
	done.AssertStatus(422)

	exp := int64(d["expires_at"].(float64))
	done = c.WithHeader("Accept", "application/json").Upload(base+"complete-upload", url.Values{
		"key": {d["key"].(string)}, "upload_token": {d["upload_token"].(string)}, "expires_at": {strconv.FormatInt(exp, 10)},
	}, webtest.File{Field: "file", Name: "doc.png", Content: png10})
	done.AssertStatus(200)
	row := decode(t, done).Data
	if row["mime_type"] != "image/png" || strings.Contains(done.Body, `"path"`) {
		t.Fatalf("%s", done.Body)
	}
}

func TestCompleteUploadTokenIsSingleUseAndNeverAConflict(t *testing.T) {
	c := newApp(t, directOn)
	core(c).Direct = stubDirect{}
	res := c.PostJSON(base+"create-upload-url", map[string]any{"filename": "pic.png", "content_type": "image/png"})
	res.AssertStatus(200)
	d := decode(t, res).Data
	if d["upload_url"] == nil || d["method"] != "PUT" {
		t.Fatalf("%v", d)
	}
	if disk, _ := d["disk"].(string); disk == "" {
		t.Errorf("the presigned answer carries no disk: %v", d)
	}
	key := d["key"].(string)
	body := map[string]any{"key": key, "upload_token": d["upload_token"], "expires_at": d["expires_at"], "filename": "pic.png"}

	// nothing uploaded yet
	c.PostJSON(base+"complete-upload", body).AssertStatus(404)

	putObject(t, c, key, png10)
	ok := c.PostJSON(base+"complete-upload", body)
	ok.AssertStatus(200)
	row := decode(t, ok).Data
	if row["mime_type"] != "image/png" || row["size"] != float64(len(png10)) {
		t.Fatalf("%v", row)
	}
	c.AssertDatabaseCount("sp_attachments", 1)

	// the same token again: 422 / 10004, never 409
	again := c.PostJSON(base+"complete-upload", body)
	again.AssertStatus(422)
	if e := decode(t, again); e.ErrorCode != 10004 || e.Message != "Invalid or expired upload token" {
		t.Fatalf("%+v", e)
	}
	c.AssertDatabaseCount("sp_attachments", 1)
}

func TestCompleteUploadRefusesForgedAndForeignRequests(t *testing.T) {
	c := newApp(t, directOn)
	core(c).Direct = stubDirect{}
	d := decode(t, c.PostJSON(base+"create-upload-url", map[string]any{"filename": "pic.png"})).Data
	key := d["key"].(string)
	putObject(t, c, key, png10)
	good := map[string]any{"key": key, "upload_token": d["upload_token"], "expires_at": d["expires_at"]}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range good {
			m[a] = b
		}
		m[k] = v
		return m
	}
	for name, body := range map[string]map[string]any{
		"tampered token":  with("upload_token", strings.Repeat("0", 64)),
		"other expiry":    with("expires_at", 1),
		"path traversal":  with("key", "../../etc/passwd"),
		"other prefix":    with("key", "elsewhere/private/2026/12/13/3f2504e0-4f89-41d3-9a0c-0305e82c3301.png"),
		"visibility swap": with("visibility", "public"),
	} {
		res := c.PostJSON(base+"complete-upload", body)
		if res.Status != 422 {
			t.Errorf("%s: %d %s", name, res.Status, res.Body)
		}
	}
	c.AssertDatabaseEmpty("sp_attachments")
	// a failed attempt does not burn the token
	c.PostJSON(base+"complete-upload", good).AssertStatus(200)
}

func TestCompleteUploadVetsTheObjectTheClientPut(t *testing.T) {
	c := newApp(t, directOn)
	core(c).Direct = stubDirect{}
	d := decode(t, c.PostJSON(base+"create-upload-url", map[string]any{"filename": "pic.png", "content_type": "image/png"})).Data
	key := d["key"].(string)
	// the client announced a png and put PHP
	putObject(t, c, key, []byte("<?php system($_GET['c']);"))
	res := c.PostJSON(base+"complete-upload", map[string]any{"key": key, "upload_token": d["upload_token"], "expires_at": d["expires_at"]})
	res.AssertStatus(422)
	c.AssertDatabaseEmpty("sp_attachments")
	c.Disk("local").AssertMissing(key)
}

func TestCreateUploadURLRefusesBlockedAndOversizeDeclarations(t *testing.T) {
	c := newApp(t, map[string]string{"SP_ATTACHMENTS_DIRECT_UPLOAD_ENABLED": "true"})
	c.PostJSON(base+"create-upload-url", map[string]any{"filename": "x.php"}).AssertStatus(422)
	c.PostJSON(base+"create-upload-url", map[string]any{"filename": "x.txt", "content_type": "application/x-php"}).AssertStatus(422)
	c.PostJSON(base+"create-upload-url", map[string]any{}).AssertStatus(422)
	c.PostJSON(base+"create-upload-url", map[string]any{"filename": "x.txt", "folder_id": "3f2504e0-4f89-41d3-9a0c-0305e82c3301"}).AssertStatus(200)
}

type stubMultipart struct {
	t    *testing.T
	c    *laraveltest.Client
	body []byte
	log  []string
}

func (s *stubMultipart) Supports(context.Context, string) bool { return true }
func (s *stubMultipart) Create(_ context.Context, _, key, ct string) (string, error) {
	s.log = append(s.log, "create "+ct)
	return "UP-9", nil
}
func (s *stubMultipart) SignPart(_ context.Context, _, key, id string, n int, _ time.Duration) (attachments.SignedPart, error) {
	s.log = append(s.log, "sign "+id)
	return attachments.SignedPart{URL: "https://bucket.example/" + key + "?partNumber=" + strconv.Itoa(n), Headers: map[string]string{}}, nil
}
func (s *stubMultipart) Complete(ctx context.Context, _, key, id string, parts []attachments.PartETag) (attachments.ObjectInfo, error) {
	s.log = append(s.log, "complete")
	if err := storage.Use("local").WriteStream(ctx, key, bytes.NewReader(s.body)); err != nil {
		return attachments.ObjectInfo{}, err
	}
	return attachments.ObjectInfo{ContentType: "application/octet-stream", ContentLength: int64(len(s.body))}, nil
}
func (s *stubMultipart) Abort(_ context.Context, _, _, id string) error {
	s.log = append(s.log, "abort "+id)
	return nil
}

func TestMultipartLifecycleOverHTTP(t *testing.T) {
	c := newApp(t, directOn)
	stub := &stubMultipart{t: t, c: c, body: png10}
	core(c).Multipart = stub
	res := c.PostJSON(base+"create-multipart-upload", map[string]any{"filename": "big.png", "content_type": "image/png"})
	res.AssertStatus(200)
	d := decode(t, res).Data
	if d["upload_id"] != "UP-9" || d["part_size"] == nil || d["upload_token"] == nil {
		t.Fatalf("%v", d)
	}
	if disk, _ := d["disk"].(string); disk == "" {
		t.Errorf("create-multipart-upload carries no disk: %v", d)
	}
	ref := map[string]any{"key": d["key"], "upload_id": d["upload_id"], "upload_token": d["upload_token"], "expires_at": d["expires_at"], "visibility": "private"}
	with := func(extra map[string]any) map[string]any {
		m := map[string]any{}
		for k, v := range ref {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	sign := c.PostJSON(base+"sign-multipart-part", with(map[string]any{"part_number": 1}))
	sign.AssertStatus(200)
	if u := decode(t, sign).Data["url"].(string); !strings.Contains(u, "partNumber=1") {
		t.Errorf("url %s", u)
	}
	// a token made for one upload does not sign parts of another
	c.PostJSON(base+"sign-multipart-part", with(map[string]any{"part_number": 1, "upload_id": "UP-OTHER"})).AssertStatus(422)
	c.PostJSON(base+"sign-multipart-part", with(map[string]any{"part_number": 0})).AssertStatus(422)

	done := c.PostJSON(base+"complete-multipart-upload", with(map[string]any{
		"filename": "big.png", "parts": []any{map[string]any{"part_number": 1, "etag": `"a"`}, map[string]any{"part_number": 2, "etag": `"b"`}},
	}))
	done.AssertStatus(200)
	row := decode(t, done).Data
	if row["mime_type"] != "image/png" || row["size"] != float64(len(png10)) {
		t.Fatalf("%v", row)
	}
	c.PostJSON(base+"complete-multipart-upload", with(map[string]any{"parts": []any{}})).AssertStatus(422)

	c.PostJSON(base+"abort-multipart-upload", ref).AssertStatus(200)
	want := "create image/png,sign UP-9,complete,abort UP-9"
	if got := strings.Join(stub.log, ","); got != want {
		t.Errorf("driver calls = %s", got)
	}
}

func TestMultipartOnAFakeDiskIsUnavailable(t *testing.T) {
	c := newApp(t, directOn)
	res := c.PostJSON(base+"create-multipart-upload", map[string]any{"filename": "big.png"})
	res.AssertStatus(422)
	if !strings.Contains(res.Body, "Multipart upload is not supported for this disk") {
		t.Errorf("%s", res.Body)
	}
}

// PHP enforces max_upload_size at complete-upload only: "Multipart uploads
// (>= min_multipart_size_bytes) are bounded only by the bucket configuration"
// (feature-attachments-visibility-access.md). A multipart upload larger than
// the single-PUT cap therefore completes.
func TestMultipartCompleteHasNoSizeCapLikePHP(t *testing.T) {
	c := newApp(t, map[string]string{"SP_ATTACHMENTS_DIRECT_UPLOAD_ENABLED": "true", "SP_ATTACHMENTS_MAX_UPLOAD_KB": "1"})
	big := append(append([]byte{}, png10...), make([]byte, 4096)...)
	stub := &stubMultipart{t: t, c: c, body: big}
	core(c).Multipart = stub
	d := decode(t, c.PostJSON(base+"create-multipart-upload", map[string]any{"filename": "big.png", "content_type": "image/png"}).AssertStatus(200)).Data
	done := c.PostJSON(base+"complete-multipart-upload", map[string]any{
		"key": d["key"], "upload_id": d["upload_id"], "upload_token": d["upload_token"], "expires_at": d["expires_at"], "visibility": "private",
		"filename": "big.png", "parts": []any{map[string]any{"part_number": 1, "etag": `"a"`}},
	})
	done.AssertStatus(200)
	if row := decode(t, done).Data; row["size"] != float64(len(big)) {
		t.Fatalf("%v", row)
	}
}
