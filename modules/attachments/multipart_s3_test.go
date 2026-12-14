package attachments_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"go.laravel.com/config"

	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
)

// fakeS3 answers the four multipart calls and checks every signature with its
// own SigV4 code, written apart from the client's.
type fakeS3 struct {
	t      *testing.T
	secret string
	mu     sync.Mutex
	calls  []string
	failOn string // an S3 error code to answer a complete with
	region string
}

func awsEnc(s string, slash bool) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.~", c) >= 0 || (slash && c == '/')
		if ok {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func mac(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(s))
	return h.Sum(nil)
}

func sum(s string) string { x := sha256.Sum256([]byte(s)); return hex.EncodeToString(x[:]) }

func (f *fakeS3) signature(day, stamp, scope, method, path string, query url.Values, host, signed, payload string, headers http.Header) string {
	keys := make([]string, 0)
	for k := range query {
		if k != "X-Amz-Signature" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var q []string
	for _, k := range keys {
		for _, v := range query[k] {
			q = append(q, awsEnc(k, false)+"="+awsEnc(v, false))
		}
	}
	var ch strings.Builder
	for _, name := range strings.Split(signed, ";") {
		val := host
		if name != "host" {
			val = headers.Get(name)
		}
		ch.WriteString(name + ":" + strings.TrimSpace(val) + "\n")
	}
	canonical := strings.Join([]string{method, awsEnc(path, true), strings.Join(q, "&"), ch.String(), signed, payload}, "\n")
	k := mac([]byte("AWS4"+f.secret), day)
	k = mac(k, f.region)
	k = mac(k, "s3")
	k = mac(k, "aws4_request")
	return hex.EncodeToString(mac(k, "AWS4-HMAC-SHA256\n"+stamp+"\n"+scope+"\n"+sum(canonical)))
}

// checkAuth verifies a header-signed request.
func (f *fakeS3) checkAuth(r *http.Request, body string) bool {
	auth := r.Header.Get("Authorization")
	rest, ok := strings.CutPrefix(auth, "AWS4-HMAC-SHA256 ")
	if !ok {
		return false
	}
	parts := map[string]string{}
	for _, p := range strings.Split(rest, ", ") {
		k, v, _ := strings.Cut(p, "=")
		parts[k] = v
	}
	cred := strings.Split(parts["Credential"], "/")
	if len(cred) != 5 || cred[0] != "AKIATEST" {
		return false
	}
	if r.Header.Get("x-amz-content-sha256") != sum(body) {
		return false
	}
	want := f.signature(cred[1], r.Header.Get("x-amz-date"), strings.Join(cred[1:], "/"), r.Method, r.URL.Path, r.URL.Query(), r.Host, parts["SignedHeaders"], sum(body), r.Header)
	return want == parts["Signature"]
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	body := string(raw)
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	f.mu.Unlock()
	q := r.URL.Query()
	if q.Has("X-Amz-Signature") { // a presigned part
		stamp := q.Get("X-Amz-Date")
		cred := strings.Split(q.Get("X-Amz-Credential"), "/")
		want := f.signature(cred[1], stamp, strings.Join(cred[1:], "/"), r.Method, r.URL.Path, q, r.Host, q.Get("X-Amz-SignedHeaders"), "UNSIGNED-PAYLOAD", r.Header)
		if want != q.Get("X-Amz-Signature") {
			w.WriteHeader(403)
			fmt.Fprint(w, `<Error><Code>SignatureDoesNotMatch</Code></Error>`)
			return
		}
		w.Header().Set("ETag", `"etag-`+q.Get("partNumber")+`"`)
		return
	}
	if !f.checkAuth(r, body) {
		w.WriteHeader(403)
		fmt.Fprint(w, `<Error><Code>SignatureDoesNotMatch</Code><Message>secret details</Message></Error>`)
		return
	}
	switch {
	case r.Method == http.MethodPost && q.Has("uploads"):
		fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>UP-1</UploadId></InitiateMultipartUploadResult>`)
	case r.Method == http.MethodPost && q.Has("uploadId"):
		if f.failOn != "" {
			fmt.Fprintf(w, `<Error><Code>%s</Code></Error>`, f.failOn)
			return
		}
		var doc struct {
			Parts []struct {
				PartNumber int
				ETag       string
			} `xml:"Part"`
		}
		if err := xml.Unmarshal(raw, &doc); err != nil || len(doc.Parts) != 2 || doc.Parts[1].PartNumber != 2 {
			w.WriteHeader(400)
			fmt.Fprint(w, `<Error><Code>MalformedXML</Code></Error>`)
			return
		}
		fmt.Fprint(w, `<CompleteMultipartUploadResult><Location>x</Location></CompleteMultipartUploadResult>`)
	case r.Method == http.MethodHead:
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Length", "1234")
		w.Header().Set("ETag", `"final"`)
	case r.Method == http.MethodDelete && q.Has("uploadId"):
		w.WriteHeader(204)
	default:
		w.WriteHeader(400)
	}
}

func newS3Client(t *testing.T, f *fakeS3) *attachments.S3Multipart {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &attachments.S3Multipart{
		Bucket: "bkt", Region: "eu-west-1", Endpoint: srv.URL, PathStyle: true, AccessKey: "AKIATEST", SecretKey: f.secret,
		Now: func() time.Time { return time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC) },
	}
}

func TestS3MultipartLifecycleAgainstAFakeS3(t *testing.T) {
	f := &fakeS3{t: t, secret: "s3cr3t", region: "eu-west-1"}
	s3 := newS3Client(t, f)
	ctx := context.Background()
	key := "attachments/private/2026/12/13/3f2504e0-4f89-41d3-9a0c-0305e82c3301.pdf"

	id, err := s3.Create(ctx, key, "application/pdf")
	if err != nil || id != "UP-1" {
		t.Fatalf("Create = %q, %v", id, err)
	}

	// the presigned part URL is valid for the fake, and carries no secret
	signed, err := s3.SignPart(key, id, 1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(signed.URL, "s3cr3t") {
		t.Fatal("the secret key is in the presigned URL")
	}
	req, _ := http.NewRequest(http.MethodPut, signed.URL, strings.NewReader("part"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("ETag") != `"etag-1"` {
		t.Fatalf("the fake refused the presigned part: %d", res.StatusCode)
	}
	// tampering with the part number breaks the signature
	bad := strings.Replace(signed.URL, "partNumber=1", "partNumber=2", 1)
	req, _ = http.NewRequest(http.MethodPut, bad, strings.NewReader("part"))
	res, _ = http.DefaultClient.Do(req)
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("a tampered presigned URL got %d", res.StatusCode)
	}

	info, err := s3.Complete(ctx, key, id, []attachments.PartETag{{PartNumber: 1, ETag: `"a"`}, {PartNumber: 2, ETag: `"b"`}})
	if err != nil {
		t.Fatal(err)
	}
	if info.ContentLength != 1234 || info.ContentType != "application/pdf" {
		t.Fatalf("info = %+v", info)
	}
	if err := s3.Abort(ctx, key, id); err != nil {
		t.Fatal(err)
	}
}

func TestS3ErrorKeepsOnlyTheCode(t *testing.T) {
	f := &fakeS3{t: t, secret: "s3cr3t", region: "eu-west-1"}
	s3 := newS3Client(t, f)
	s3.SecretKey = "wrong" // every signature is refused
	_, err := s3.Create(context.Background(), "attachments/private/x", "")
	var e *attachments.S3Error
	if !asS3(err, &e) || e.Code != "SignatureDoesNotMatch" {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "secret details") {
		t.Fatal("the service's message leaked into the error")
	}
}

func asS3(err error, target **attachments.S3Error) bool {
	e, ok := err.(*attachments.S3Error)
	if ok {
		*target = e
	}
	return ok
}

func TestS3CompleteDetectsA200ErrorDocument(t *testing.T) {
	f := &fakeS3{t: t, secret: "s3cr3t", region: "eu-west-1", failOn: "InternalError"}
	s3 := newS3Client(t, f)
	_, err := s3.Complete(context.Background(), "attachments/private/x", "UP-1", []attachments.PartETag{{PartNumber: 1, ETag: "a"}, {PartNumber: 2, ETag: "b"}})
	var e *attachments.S3Error
	if !asS3(err, &e) || e.Code != "InternalError" {
		t.Fatalf("a 200 answer holding an <Error> is taken as success: %v", err)
	}
}

// A disk with no explicit keys falls back to the standard AWS environment
// variables (the first link of the credential chain the framework's own disks
// walk); the rest of that chain (shared files, roles, instance metadata) is not
// reachable from here.
func TestS3MultipartFallsBackToTheAWSEnvironment(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIDENV")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "env-secret")
	t.Setenv("AWS_SESSION_TOKEN", "env-token")
	t.Setenv("AWS_REGION", "eu-west-1")
	m := attachments.NewS3Multipart(config.S3Disk{Bucket: "b"})
	if !m.Ready() || m.AccessKey != "AKIDENV" || m.SecretKey != "env-secret" || m.SessionToken != "env-token" || m.Region != "eu-west-1" {
		t.Fatalf("%+v", m)
	}
	explicit := attachments.NewS3Multipart(config.S3Disk{Bucket: "b", Region: "us-west-2", Credentials: config.AWSCredentials{AccessKeyID: "AKDISK", SecretAccessKey: "disk-secret"}})
	if explicit.AccessKey != "AKDISK" || explicit.SecretKey != "disk-secret" || explicit.Region != "us-west-2" || explicit.SessionToken != "" {
		t.Fatalf("disk keys must win: %+v", explicit)
	}
}
