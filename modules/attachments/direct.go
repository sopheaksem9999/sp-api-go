package attachments

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"go.laravel.com/storage"

	"github.com/sopheaksem9999/sp-api-go/crud"
)

// UploadURLRequest asks for a direct (presigned) upload.
type UploadURLRequest struct {
	FileName    string
	ContentType string
	Visibility  string
	AsTemp      bool
	FolderID    string
	// Size is the announced size; over the limit is refused when set (MCP).
	Size   int64
	Target Target // checked when set (MCP); the HTTP function does not check it
	// ContextFor gives the token context for the resolved visibility: "" for a
	// plain upload, `mcp:<hash>` for MCP. Nil means "".
	ContextFor func(visibility string) string
	// RequirePresign refuses a disk that cannot presign (MCP); the HTTP function
	// answers it with the server-side POST fallback instead.
	RequirePresign bool
}

// UploadURL is the answer to UploadURLRequest. UploadURL is "" for the
// fallback: POST the file to complete-upload.
type UploadURL struct {
	Key        string
	UploadURL  string
	Method     string
	Headers    map[string]string
	Token      string
	ExpiresAt  int64
	Visibility string
	// Disk is the disk the upload token is bound to; the HTTP answer echoes it (PHP).
	Disk string
}

func (c *Core) direct() DirectUploader {
	if c.Direct != nil {
		return c.Direct
	}
	return FrameworkDirect()
}

func (c *Core) multipart() MultipartDriver {
	if c.Multipart != nil {
		return c.Multipart
	}
	return FrameworkMultipart()
}

func (c *Core) claims() ClaimStore {
	if c.Claims != nil {
		return c.Claims
	}
	return CacheClaims()
}

func (c *Core) ttl() time.Duration { return time.Duration(max(1, c.Settings.PresignTTL)) * time.Second }

// declaredBlocked is PHP refuseBlockedDeclaration: the extension and the
// declared type, before anything is presigned or looked up.
func (c *Core) declaredBlocked(name, contentType string) bool {
	return c.Settings.Policy.IsBlocked(Extension(name), strings.ToLower(strings.TrimSpace(contentType)))
}

// CreateUploadURL presigns an upload of one file (PHP `createUploadUrl`).
func (c *Core) CreateUploadURL(ctx context.Context, caller crud.Caller, req UploadURLRequest) (*UploadURL, error) {
	if !c.Settings.DirectUpload {
		return nil, errDisabled()
	}
	if c.declaredBlocked(req.FileName, req.ContentType) {
		return nil, errTypeBlocked()
	}
	if req.Size > 0 && req.Size > c.Settings.MaxUploadBytes {
		return nil, errTooLargeFile()
	}
	if err := c.CheckFolder(ctx, caller, req.FolderID); err != nil {
		return nil, err
	}
	if err := c.CheckTarget(ctx, caller, "link", req.Target); err != nil {
		return nil, err
	}
	vis := c.ResolveVisibility(req.Visibility, req.AsTemp, "private")
	disk := c.Settings.DiskFor(vis)
	supported := c.direct().Supports(ctx, disk)
	if !supported && req.RequirePresign {
		return nil, newError(KindUnavailable, http.StatusUnprocessableEntity, "Direct upload is not available for this storage")
	}
	key := c.newKey(ctx, vis, req.FileName)
	expires := c.now(ctx).Add(c.ttl()).Unix()
	tokenCtx := ""
	if req.ContextFor != nil {
		tokenCtx = req.ContextFor(vis)
	}
	out := &UploadURL{
		Key: key, Visibility: vis, Disk: disk, ExpiresAt: expires, Method: "POST",
		Token: IssueUploadToken(c.Settings.AppKey, key, disk, caller.TenantID, tokenCtx, expires),
	}
	if !supported {
		return out, nil
	}
	signed, err := c.direct().Presign(ctx, disk, key, c.ttl())
	if err != nil {
		warn(ctx, "presigning an upload failed", err)
		return nil, newError(KindPresign, http.StatusInternalServerError, "Upload URL could not be created.")
	}
	out.UploadURL, out.Method, out.Headers = signed.URL, signed.Method, signed.Headers
	if out.Headers == nil {
		out.Headers = map[string]string{}
	}
	return out, nil
}

// CompleteRequest finishes a direct upload.
type CompleteRequest struct {
	Key     string
	Token   string
	Expires int64
	// Visibility is the one the upload was made with (HTTP). Contexts, when set
	// (MCP), is the token context of each visibility; the token must match one.
	Visibility string
	Contexts   map[string]string
	FileName   string
	Options
	// Body is a file posted to the server instead of PUT to the disk (the
	// fallback for a disk that cannot presign).
	Body io.ReadSeeker
	Size int64
	// Strict is the MCP flow: the object is claimed single-use, moved to a fresh
	// key, re-sniffed, and a replayed token answers KindFileNotFound.
	Strict bool
}

func (c *Core) verifyKey(key string) (string, error) {
	path := strings.TrimLeft(key, "/")
	if !KeyPattern(c.Settings.StoragePrefix).MatchString(path) {
		return "", newError(KindKey, http.StatusUnprocessableEntity, "Invalid upload key")
	}
	return path, nil
}

// CompleteUpload records an object the client uploaded to the key
// CreateUploadURL gave (PHP `completeUpload`). The token is verified before any
// database access, so a caller without a valid one cannot probe folders or
// records. A token completes once: a second use is KindToken (422), never 409.
func (c *Core) CompleteUpload(ctx context.Context, caller crud.Caller, req CompleteRequest) (Row, error) {
	if !c.Settings.DirectUpload {
		return nil, errDisabled()
	}
	path, err := c.verifyKey(req.Key)
	if err != nil {
		return nil, err
	}
	now := c.now(ctx).Unix()
	vis, disk := "", ""
	if req.Contexts != nil {
		public := strings.Split(path, "/")[1] == "public"
		for _, v := range Visibilities {
			ctxStr, ok := req.Contexts[v]
			if !ok || IsPublicVisibility(v) != public {
				continue
			}
			d := c.Settings.DiskFor(v)
			if VerifyUploadToken(c.Settings.AppKey, path, d, caller.TenantID, ctxStr, req.Expires, now, req.Token) {
				vis, disk = v, d
				break
			}
		}
	} else {
		vis = c.ResolveVisibility(req.Visibility, req.AsTemp, "private")
		disk = c.Settings.DiskFor(vis)
		if !VerifyUploadToken(c.Settings.AppKey, path, disk, caller.TenantID, "", req.Expires, now, req.Token) {
			vis = ""
		}
	}
	if vis == "" {
		return nil, errToken()
	}
	if err := c.CheckFolder(ctx, caller, req.FolderID); err != nil {
		return nil, err
	}
	if err := c.CheckTarget(ctx, caller, "link", req.Target); err != nil {
		return nil, err
	}

	ns := "attachment-complete:"
	if req.Strict {
		ns = "mcp-attachment-complete:"
	}
	claimed, err := c.claims().Claim(ctx, ns, req.Token, time.Duration(max(1, req.Expires-now))*time.Second)
	if err != nil {
		return nil, storeFail(ctx, "claiming the upload token failed", err)
	}
	if !claimed {
		if req.Strict {
			return nil, newError(KindFileNotFound, http.StatusNotFound, "File not found")
		}
		return nil, errToken()
	}
	spent := true // the claim stays unless the object is not there yet
	defer func() {
		if !spent {
			if err := c.claims().Release(ctx, ns, req.Token); err != nil {
				warn(ctx, "releasing the upload token failed", err)
			}
		}
	}()

	d := c.Disk(disk)
	if req.Body != nil {
		// Server-side fallback: the file comes with the request.
		if ok, _ := d.Exists(ctx, path); ok {
			return nil, errInvalid("File already exists at key")
		}
		if req.Size > c.Settings.MaxUploadBytes {
			spent = false
			return nil, errField("file", "The file field must not be greater than "+itoa(c.Settings.MaxUploadBytes/1024)+" kilobytes.")
		}
		if err := d.WriteStream(ctx, path, req.Body); err != nil {
			c.discard(ctx, disk, path)
			spent = false
			return nil, storeFail(ctx, "storing the upload failed", err)
		}
	}
	meta, err := d.Stat(ctx, path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			spent = false
			if req.Strict {
				return nil, newError(KindFileNotFound, http.StatusNotFound, "File not found")
			}
			return nil, errFileMissing()
		}
		return nil, storeFail(ctx, "reading the object failed", err)
	}
	if req.Strict && meta.Size < 1 {
		c.discard(ctx, disk, path)
		return nil, newError(KindFileNotFound, http.StatusNotFound, "File not found")
	}

	finalKey, size, mime, err := c.vet(ctx, vetInput{Disk: disk, Key: path, Size: meta.Size, DisplayName: req.FileName, Fresh: req.Strict, Visibility: vis})
	if err != nil {
		return nil, err
	}
	name := req.FileName
	if req.Strict || strings.TrimSpace(name) == "" {
		name = finalKey[strings.LastIndexByte(finalKey, '/')+1:]
	}
	row, err := c.persist(ctx, caller, persistInput{
		Options: req.Options, Disk: disk, Key: finalKey, FileName: StoredFileName(name),
		MIME: mime, Size: size, Visibility: vis,
	})
	if err != nil {
		c.discard(ctx, disk, finalKey)
		return nil, err
	}
	return row, nil
}

type vetInput struct {
	Disk, Key, DisplayName, Visibility string
	Size                               int64
	// Fresh copies the object to a new key and deletes the original (MCP).
	Fresh bool
	// NoSizeLimit skips the max-upload check: PHP bounds a multipart upload only
	// by the bucket configuration.
	NoSizeLimit bool
}

// vet is PHP refuseBlockedStoredObject plus the size limit: the key's and the
// display name's extension, the size, then what the bytes sniff as. A refused
// object is deleted. With Fresh the object moves to a new key first, so the
// client's original can no longer change under the row.
func (c *Core) vet(ctx context.Context, in vetInput) (key string, size int64, mime string, err error) {
	d := c.Disk(in.Disk)
	key = in.Key
	ext := Extension(key)
	if !in.NoSizeLimit && in.Size > c.Settings.MaxUploadBytes {
		c.discard(ctx, in.Disk, key)
		return "", 0, "", errTooLargeFile()
	}
	blocked := c.Settings.Policy.IsBlocked(ext, "")
	if !blocked && !in.Fresh && strings.TrimSpace(in.DisplayName) != "" {
		blocked = c.Settings.Policy.IsBlocked(Extension(in.DisplayName), "")
	}
	if blocked {
		c.discard(ctx, in.Disk, key)
		return "", 0, "", errTypeBlocked()
	}
	if in.Fresh {
		fresh := c.newKey(ctx, in.Visibility, key)
		if err := d.Copy(ctx, key, fresh); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", 0, "", newError(KindFileNotFound, http.StatusNotFound, "File not found")
			}
			return "", 0, "", storeFail(ctx, "copying the upload failed", err)
		}
		c.discard(ctx, in.Disk, key)
		meta, err := d.Stat(ctx, fresh)
		if err != nil || meta.Size < 1 {
			c.discard(ctx, in.Disk, fresh)
			return "", 0, "", storeFail(ctx, "reading the copy failed", err)
		}
		if meta.Size > c.Settings.MaxUploadBytes {
			c.discard(ctx, in.Disk, fresh)
			return "", 0, "", errTooLargeFile()
		}
		key, in.Size = fresh, meta.Size
	}
	head, herr := c.readStoredHead(ctx, d, key)
	if herr != nil {
		// Unreadable bytes: the extensions alone decide, as in PHP.
		return key, in.Size, "application/octet-stream", nil
	}
	mime = SniffMIME(head)
	if c.Settings.Policy.IsBlockedSniffed(Extension(key), mime) {
		c.discard(ctx, in.Disk, key)
		return "", 0, "", errTypeBlocked()
	}
	return key, in.Size, mime, nil
}

func (c *Core) readStoredHead(ctx context.Context, d *storage.Disk, key string) ([]byte, error) {
	f, err := d.ReadStream(ctx, key)
	if err != nil {
		warn(ctx, "reading an object's head failed", err)
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, SniffBytes))
}

// ---------------------------------------------------------------------------
// Multipart
// ---------------------------------------------------------------------------

// Multipart is a started multipart upload.
type Multipart struct {
	Key       string
	UploadID  string
	PartSize  int64
	Token     string
	ExpiresAt int64
	Disk      string
}

func notSupported() *Error {
	return newError(KindUnavailable, http.StatusUnprocessableEntity, "Multipart upload is not supported for this disk")
}

func (c *Core) multipartError(ctx context.Context, err error) error {
	var s3 *S3Error
	if errors.As(err, &s3) {
		return newError(KindStorage, http.StatusUnprocessableEntity, "Multipart upload failed ("+s3.Code+")")
	}
	return storeFail(ctx, "multipart upload failed", err)
}

// CreateMultipart starts a multipart upload (PHP `createMultipartUpload`).
func (c *Core) CreateMultipart(ctx context.Context, caller crud.Caller, req UploadURLRequest) (*Multipart, error) {
	if !c.Settings.DirectUpload {
		return nil, errDisabled()
	}
	if c.declaredBlocked(req.FileName, req.ContentType) {
		return nil, errTypeBlocked()
	}
	if err := c.CheckFolder(ctx, caller, req.FolderID); err != nil {
		return nil, err
	}
	vis := c.ResolveVisibility(req.Visibility, req.AsTemp, "private")
	disk := c.Settings.DiskFor(vis)
	m := c.multipart()
	if !m.Supports(ctx, disk) {
		return nil, notSupported()
	}
	key := c.newKey(ctx, vis, req.FileName)
	id, err := m.Create(ctx, disk, key, req.ContentType)
	if err != nil {
		return nil, c.multipartError(ctx, err)
	}
	expires := c.now(ctx).Add(c.ttl()).Unix()
	return &Multipart{
		Key: key, UploadID: id, PartSize: c.Settings.MultipartPartSize, ExpiresAt: expires, Disk: disk,
		Token: IssueUploadToken(c.Settings.AppKey, key, disk, caller.TenantID, id, expires),
	}, nil
}

// MultipartRef names a started upload: the values CreateMultipart returned.
type MultipartRef struct {
	Key, UploadID, Token string
	Expires              int64
	Visibility           string
}

func (c *Core) verifyRef(ctx context.Context, caller crud.Caller, ref MultipartRef) (disk, key string, err error) {
	if !c.Settings.DirectUpload {
		return "", "", errDisabled()
	}
	vis := c.ResolveVisibility(ref.Visibility, false, "private")
	disk = c.Settings.DiskFor(vis)
	key = strings.TrimLeft(ref.Key, "/")
	if !KeyPattern(c.Settings.StoragePrefix).MatchString(key) ||
		!VerifyUploadToken(c.Settings.AppKey, key, disk, caller.TenantID, ref.UploadID, ref.Expires, c.now(ctx).Unix(), ref.Token) {
		return "", "", errToken()
	}
	return disk, key, nil
}

// SignMultipartPart presigns the PUT of one part and returns when it expires.
func (c *Core) SignMultipartPart(ctx context.Context, caller crud.Caller, ref MultipartRef, part int) (SignedPart, int64, error) {
	disk, key, err := c.verifyRef(ctx, caller, ref)
	if err != nil {
		return SignedPart{}, 0, err
	}
	m := c.multipart()
	if !m.Supports(ctx, disk) {
		return SignedPart{}, 0, notSupported()
	}
	signed, err := m.SignPart(ctx, disk, key, ref.UploadID, part, c.ttl())
	if err != nil {
		return SignedPart{}, 0, c.multipartError(ctx, err)
	}
	return signed, c.now(ctx).Add(c.ttl()).Unix(), nil
}

// AbortMultipart cancels an upload.
func (c *Core) AbortMultipart(ctx context.Context, caller crud.Caller, ref MultipartRef) error {
	disk, key, err := c.verifyRef(ctx, caller, ref)
	if err != nil {
		return err
	}
	m := c.multipart()
	if !m.Supports(ctx, disk) {
		return notSupported()
	}
	if err := m.Abort(ctx, disk, key, ref.UploadID); err != nil {
		return c.multipartError(ctx, err)
	}
	return nil
}

// MultipartComplete finishes a multipart upload and records the object.
type MultipartComplete struct {
	Ref      MultipartRef
	Parts    []PartETag
	FileName string
	Options
}

// CompleteMultipart joins the parts and records the object (PHP
// `completeMultipartUpload`); the object is vetted like a direct upload's, and
// removed when it is too large or of a blocked type.
func (c *Core) CompleteMultipart(ctx context.Context, caller crud.Caller, req MultipartComplete) (Row, error) {
	disk, key, err := c.verifyRef(ctx, caller, req.Ref)
	if err != nil {
		return nil, err
	}
	if err := c.CheckFolder(ctx, caller, req.FolderID); err != nil {
		return nil, err
	}
	if err := c.CheckTarget(ctx, caller, "link", req.Target); err != nil {
		return nil, err
	}
	m := c.multipart()
	if !m.Supports(ctx, disk) {
		return nil, notSupported()
	}
	info, err := m.Complete(ctx, disk, key, req.Ref.UploadID, req.Parts)
	if err != nil {
		return nil, c.multipartError(ctx, err)
	}
	vis := c.ResolveVisibility(req.Visibility, req.AsTemp, "private")
	finalKey, size, mime, err := c.vet(ctx, vetInput{Disk: disk, Key: key, Size: info.ContentLength, DisplayName: req.FileName, Visibility: vis, NoSizeLimit: true})
	if err != nil {
		return nil, err
	}
	name := req.FileName
	if strings.TrimSpace(name) == "" {
		name = finalKey[strings.LastIndexByte(finalKey, '/')+1:]
	}
	row, err := c.persist(ctx, caller, persistInput{
		Options: req.Options, Disk: disk, Key: finalKey, FileName: StoredFileName(name),
		MIME: mime, Size: size, Visibility: vis,
	})
	if err != nil {
		c.discard(ctx, disk, finalKey)
		return nil, err
	}
	return row, nil
}
