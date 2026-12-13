package attachments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/config"
)

// PartETag is one uploaded part, as S3 returned it.
type PartETag struct {
	PartNumber int
	ETag       string
}

// SignedPart is a presigned request the browser sends a part to.
type SignedPart struct {
	URL     string
	Headers map[string]string
}

// ObjectInfo is what S3 says about a finished object.
type ObjectInfo struct {
	ContentType   string
	ContentLength int64
	ETag          string
}

// S3Multipart is the multipart upload lifecycle against an S3-compatible
// service. The framework's storage disk offers single-request writes and
// presigned PUT only, so this client signs its own requests (AWS Signature V4).
// It needs keys: explicit on the disk or in the AWS environment variables; the
// rest of the framework disks' credential chain is internal to it.
type S3Multipart struct {
	Bucket       string
	Region       string // "" is us-east-1
	Endpoint     string // "" is Amazon S3
	PathStyle    bool
	AccessKey    string
	SecretKey    string
	SessionToken string

	HTTP *http.Client
	Now  func() time.Time
}

// NewS3Multipart builds the client for a framework S3 disk.
//
// A disk without explicit keys (or region) falls back to the standard AWS
// environment variables, the first link of the chain the framework's own disks
// walk. Shared credential files, roles and instance metadata are not reachable.
func NewS3Multipart(d config.S3Disk) *S3Multipart {
	m := &S3Multipart{
		Bucket: d.Bucket, Region: d.Region, Endpoint: d.Endpoint, PathStyle: d.PathStyle,
		AccessKey: d.Credentials.AccessKeyID, SecretKey: d.Credentials.SecretAccessKey, SessionToken: d.Credentials.SessionToken,
	}
	if m.AccessKey == "" || m.SecretKey == "" {
		m.AccessKey, m.SecretKey, m.SessionToken = os.Getenv("AWS_ACCESS_KEY_ID"), os.Getenv("AWS_SECRET_ACCESS_KEY"), os.Getenv("AWS_SESSION_TOKEN")
	}
	if m.Region == "" {
		m.Region = os.Getenv("AWS_REGION")
	}
	return m
}

// NewS3MultipartCloud builds the client for a Laravel Cloud bucket (path style).
func NewS3MultipartCloud(d config.CloudDisk) *S3Multipart {
	region := d.Region
	if region == "" {
		region = "auto"
	}
	return &S3Multipart{
		Bucket: d.Bucket, Region: region, Endpoint: d.Endpoint, PathStyle: true,
		AccessKey: d.Credentials.AccessKeyID, SecretKey: d.Credentials.SecretAccessKey, SessionToken: d.Credentials.SessionToken,
	}
}

// Ready reports whether the client has what it needs to sign.
func (s *S3Multipart) Ready() bool { return s.Bucket != "" && s.AccessKey != "" && s.SecretKey != "" }

func (s *S3Multipart) region() string {
	if s.Region == "" {
		return "us-east-1"
	}
	return s.Region
}

func (s *S3Multipart) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *S3Multipart) client() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

// objectURL is the URL of key, in the style (path or virtual host) the service
// needs.
func (s *S3Multipart) objectURL(key string) (*url.URL, error) {
	var base url.URL
	if s.Endpoint != "" {
		e, err := url.Parse(strings.TrimRight(s.Endpoint, "/"))
		if err != nil || e.Host == "" || (e.Scheme != "http" && e.Scheme != "https") {
			return nil, fmt.Errorf("s3: invalid endpoint")
		}
		if s.PathStyle {
			base = url.URL{Scheme: e.Scheme, Host: e.Host, Path: e.Path + "/" + s.Bucket}
		} else {
			base = url.URL{Scheme: e.Scheme, Host: s.Bucket + "." + e.Host, Path: e.Path}
		}
	} else if s.PathStyle {
		base = url.URL{Scheme: "https", Host: "s3." + s.region() + ".amazonaws.com", Path: "/" + s.Bucket}
	} else {
		base = url.URL{Scheme: "https", Host: s.Bucket + ".s3." + s.region() + ".amazonaws.com"}
	}
	base.Path += "/" + key
	return &base, nil
}

func awsEscape(s string, keepSlash bool) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '/' && keepSlash:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		for _, v := range q[k] {
			parts = append(parts, awsEscape(k, false)+"="+awsEscape(v, false))
		}
	}
	return strings.Join(parts, "&")
}

func hmacSHA(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func (s *S3Multipart) signingKey(day string) []byte {
	k := hmacSHA([]byte("AWS4"+s.SecretKey), day)
	k = hmacSHA(k, s.region())
	k = hmacSHA(k, "s3")
	return hmacSHA(k, "aws4_request")
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// do sends one signed request. extra headers are not signed (Content-Type).
func (s *S3Multipart) do(ctx context.Context, method, key string, q url.Values, body []byte, extra http.Header) (*http.Response, error) {
	u, err := s.objectURL(key)
	if err != nil {
		return nil, err
	}
	now := s.now()
	stamp, day := now.Format("20060102T150405Z"), now.Format("20060102")
	payload := sha256Hex(body)
	headers := map[string]string{"host": u.Host, "x-amz-content-sha256": payload, "x-amz-date": stamp}
	if s.SessionToken != "" {
		headers["x-amz-security-token"] = s.SessionToken
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, k := range names {
		canonHeaders.WriteString(k + ":" + strings.TrimSpace(headers[k]) + "\n")
	}
	signed := strings.Join(names, ";")
	canonical := strings.Join([]string{method, awsEscape(u.Path, true), canonicalQuery(q), canonHeaders.String(), signed, payload}, "\n")
	scope := day + "/" + s.region() + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + sha256Hex([]byte(canonical))
	signature := hex.EncodeToString(hmacSHA(s.signingKey(day), toSign))

	u.RawQuery = canonicalQuery(q)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range extra {
		req.Header[k] = v
	}
	req.Header.Set("x-amz-date", stamp)
	req.Header.Set("x-amz-content-sha256", payload)
	if s.SessionToken != "" {
		req.Header.Set("x-amz-security-token", s.SessionToken)
	}
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", s.AccessKey, scope, signed, signature))
	return s.client().Do(req)
}

// S3Error is an error answer of the service. Only its code is kept.
type S3Error struct {
	Status int
	Code   string
}

func (e *S3Error) Error() string { return "s3: " + e.Code }

func readS3Error(res *http.Response) error {
	var body struct {
		Code string `xml:"Code"`
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	_ = xml.Unmarshal(raw, &body)
	if body.Code == "" {
		body.Code = http.StatusText(res.StatusCode)
	}
	return &S3Error{Status: res.StatusCode, Code: body.Code}
}

// Create starts a multipart upload and returns its id.
func (s *S3Multipart) Create(ctx context.Context, key, contentType string) (string, error) {
	extra := http.Header{}
	if contentType != "" {
		extra.Set("Content-Type", contentType)
	}
	res, err := s.do(ctx, http.MethodPost, key, url.Values{"uploads": {""}}, nil, extra)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return "", readS3Error(res)
	}
	var out struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil || out.UploadID == "" {
		return "", fmt.Errorf("s3: no upload id in the answer")
	}
	return out.UploadID, nil
}

// SignPart presigns the PUT of one part. The URL is valid for ttl.
func (s *S3Multipart) SignPart(key, uploadID string, partNumber int, ttl time.Duration) (SignedPart, error) {
	u, err := s.objectURL(key)
	if err != nil {
		return SignedPart{}, err
	}
	now := s.now()
	stamp, day := now.Format("20060102T150405Z"), now.Format("20060102")
	scope := day + "/" + s.region() + "/s3/aws4_request"
	q := url.Values{
		"partNumber":          {strconv.Itoa(partNumber)},
		"uploadId":            {uploadID},
		"X-Amz-Algorithm":     {"AWS4-HMAC-SHA256"},
		"X-Amz-Credential":    {s.AccessKey + "/" + scope},
		"X-Amz-Date":          {stamp},
		"X-Amz-Expires":       {strconv.Itoa(max(1, int(ttl.Seconds())))},
		"X-Amz-SignedHeaders": {"host"},
	}
	if s.SessionToken != "" {
		q.Set("X-Amz-Security-Token", s.SessionToken)
	}
	canonical := strings.Join([]string{http.MethodPut, awsEscape(u.Path, true), canonicalQuery(q), "host:" + u.Host + "\n", "host", "UNSIGNED-PAYLOAD"}, "\n")
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + sha256Hex([]byte(canonical))
	q.Set("X-Amz-Signature", hex.EncodeToString(hmacSHA(s.signingKey(day), toSign)))
	u.RawQuery = canonicalQuery(q)
	return SignedPart{URL: u.String(), Headers: map[string]string{}}, nil
}

type completeXML struct {
	XMLName xml.Name  `xml:"CompleteMultipartUpload"`
	Parts   []partXML `xml:"Part"`
}

type partXML struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

// Complete finishes the upload and reads the object's size and type.
func (s *S3Multipart) Complete(ctx context.Context, key, uploadID string, parts []PartETag) (ObjectInfo, error) {
	doc := completeXML{}
	for _, p := range parts {
		doc.Parts = append(doc.Parts, partXML{PartNumber: p.PartNumber, ETag: p.ETag})
	}
	body, err := xml.Marshal(doc)
	if err != nil {
		return ObjectInfo{}, err
	}
	res, err := s.do(ctx, http.MethodPost, key, url.Values{"uploadId": {uploadID}}, body, http.Header{"Content-Type": {"application/xml"}})
	if err != nil {
		return ObjectInfo{}, err
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	res.Body.Close()
	if res.StatusCode >= 300 {
		return ObjectInfo{}, readS3Error(&http.Response{StatusCode: res.StatusCode, Body: io.NopCloser(bytes.NewReader(raw))})
	}
	// S3 may answer 200 with an <Error> document.
	if bytes.Contains(raw, []byte("<Error>")) {
		return ObjectInfo{}, readS3Error(&http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(bytes.NewReader(raw))})
	}
	head, err := s.do(ctx, http.MethodHead, key, nil, nil, nil)
	if err != nil {
		return ObjectInfo{}, err
	}
	defer head.Body.Close()
	if head.StatusCode >= 300 {
		return ObjectInfo{}, &S3Error{Status: head.StatusCode, Code: http.StatusText(head.StatusCode)}
	}
	info := ObjectInfo{ContentType: head.Header.Get("Content-Type"), ETag: head.Header.Get("ETag")}
	if info.ContentType == "" {
		info.ContentType = "application/octet-stream"
	}
	info.ContentLength, _ = strconv.ParseInt(head.Header.Get("Content-Length"), 10, 64)
	return info, nil
}

// Abort cancels the upload.
func (s *S3Multipart) Abort(ctx context.Context, key, uploadID string) error {
	res, err := s.do(ctx, http.MethodDelete, key, url.Values{"uploadId": {uploadID}}, nil, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return readS3Error(res)
	}
	return nil
}
