package attachments

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/storage"
)

// Signed is a presigned upload request.
type Signed struct {
	URL     string
	Method  string
	Headers map[string]string
}

// DirectUploader presigns single-request uploads straight to the disk.
type DirectUploader interface {
	// Supports reports whether the disk can presign an upload (an S3-compatible
	// disk; never a local one).
	Supports(ctx context.Context, disk string) bool
	Presign(ctx context.Context, disk, key string, ttl time.Duration) (Signed, error)
}

// MultipartDriver is the multipart lifecycle of one disk kind.
type MultipartDriver interface {
	Supports(ctx context.Context, disk string) bool
	Create(ctx context.Context, disk, key, contentType string) (uploadID string, err error)
	SignPart(ctx context.Context, disk, key, uploadID string, part int, ttl time.Duration) (SignedPart, error)
	Complete(ctx context.Context, disk, key, uploadID string, parts []PartETag) (ObjectInfo, error)
	Abort(ctx context.Context, disk, key, uploadID string) error
}

// ClaimStore makes upload tokens single-use: Claim succeeds once per token until
// the claim is released or its ttl ends. The store must be shared across
// servers.
type ClaimStore interface {
	Claim(ctx context.Context, namespace, token string, ttl time.Duration) (claimed bool, err error)
	Release(ctx context.Context, namespace, token string) error
}

// ---------------------------------------------------------------------------
// Framework defaults
// ---------------------------------------------------------------------------

func diskConfig(ctx context.Context, name string) config.Disk {
	return config.From(ctx).Filesystems.Disks[name]
}

type frameworkDirect struct{}

func (frameworkDirect) Supports(ctx context.Context, disk string) bool {
	switch diskConfig(ctx, disk).(type) {
	case config.S3Disk, config.CloudDisk:
		return true
	}
	return false
}

func (frameworkDirect) Presign(ctx context.Context, disk, key string, ttl time.Duration) (Signed, error) {
	req, err := storage.Use(disk).TemporaryUploadURL(ctx, key, ttl)
	if err != nil {
		return Signed{}, err
	}
	out := Signed{URL: req.URL, Method: req.Method, Headers: map[string]string{}}
	for k, v := range req.Header {
		if len(v) > 0 {
			out.Headers[k] = v[0]
		}
	}
	return out, nil
}

// FrameworkDirect presigns through the disks of the application. A test may
// wrap it to treat a local disk as presign capable.
func FrameworkDirect() DirectUploader { return frameworkDirect{} }

// FakeDirect is a DirectUploader for tests: every listed disk presigns through
// the framework's TemporaryUploadURL, which a mounted local disk answers.
type FakeDirect struct{ Disks []string }

func (f FakeDirect) Supports(_ context.Context, disk string) bool {
	for _, d := range f.Disks {
		if d == disk {
			return true
		}
	}
	return false
}

func (FakeDirect) Presign(ctx context.Context, disk, key string, ttl time.Duration) (Signed, error) {
	return frameworkDirect{}.Presign(ctx, disk, key, ttl)
}

type frameworkMultipart struct{}

func (frameworkMultipart) client(ctx context.Context, disk string) *S3Multipart {
	var c *S3Multipart
	switch d := diskConfig(ctx, disk).(type) {
	case config.S3Disk:
		c = NewS3Multipart(d)
	case config.CloudDisk:
		c = NewS3MultipartCloud(d)
	}
	if c == nil || !c.Ready() {
		return nil
	}
	return c
}

func (f frameworkMultipart) Supports(ctx context.Context, disk string) bool {
	return f.client(ctx, disk) != nil
}

var errNoMultipart = errors.New("attachments: multipart is not available for this disk")

func (f frameworkMultipart) Create(ctx context.Context, disk, key, contentType string) (string, error) {
	c := f.client(ctx, disk)
	if c == nil {
		return "", errNoMultipart
	}
	return c.Create(ctx, key, contentType)
}

func (f frameworkMultipart) SignPart(ctx context.Context, disk, key, uploadID string, part int, ttl time.Duration) (SignedPart, error) {
	c := f.client(ctx, disk)
	if c == nil {
		return SignedPart{}, errNoMultipart
	}
	return c.SignPart(key, uploadID, part, ttl)
}

func (f frameworkMultipart) Complete(ctx context.Context, disk, key, uploadID string, parts []PartETag) (ObjectInfo, error) {
	c := f.client(ctx, disk)
	if c == nil {
		return ObjectInfo{}, errNoMultipart
	}
	return c.Complete(ctx, key, uploadID, parts)
}

func (f frameworkMultipart) Abort(ctx context.Context, disk, key, uploadID string) error {
	c := f.client(ctx, disk)
	if c == nil {
		return errNoMultipart
	}
	return c.Abort(ctx, key, uploadID)
}

// FrameworkMultipart runs multipart uploads against the S3 and Laravel Cloud
// disks of the application, with its own S3 client.
func FrameworkMultipart() MultipartDriver { return frameworkMultipart{} }

type cacheClaims struct{}

func claimKey(namespace, token string) string {
	sum := sha256.Sum256([]byte(token))
	return namespace + hex.EncodeToString(sum[:])
}

func (cacheClaims) Claim(ctx context.Context, namespace, token string, ttl time.Duration) (bool, error) {
	return cache.Add(ctx, claimKey(namespace, token), "1", ttl)
}

func (cacheClaims) Release(ctx context.Context, namespace, token string) error {
	return cache.Forget(ctx, claimKey(namespace, token))
}

// CacheClaims claims tokens with an atomic cache add on the application's
// cache store (use a shared store in production).
func CacheClaims() ClaimStore { return cacheClaims{} }
