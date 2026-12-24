package attachments

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/storage"
	"go.laravel.com/str"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Row is a stored row with every column, `disk` and `path` included. It is for
// code that serves or removes the file; answer clients with Present.
type Row = map[string]any

// RecordAccess is a question to the host's record authorizer (PHP
// `attachments.access.record_authorizer`): may this caller do Action ("read",
// "link", "unlink") with the attachments of that record?
type RecordAccess struct {
	Actor    string
	Action   string
	Table    string
	RecordID string
	Tenant   string
}

// Core is the attachments module without a transport: it takes a context and
// a crud.Caller, never a *web.Request, so the HTTP functions and the MCP tools
// share it. Build it with NewCore.
type Core struct {
	Records  *crud.Service
	Settings Settings

	// Direct, Multipart and Claims default to the application's disks and cache.
	Direct    DirectUploader
	Multipart MultipartDriver
	Claims    ClaimStore
	Resizer   ImageResizer
	// RecordAuthorizer is the optional host check on the record a file is linked
	// to. Nil allows.
	RecordAuthorizer func(ctx context.Context, a RecordAccess) bool

	// APIPath is the URL path of the API (`/api/v1`) and RPCPrefix the
	// function prefix, for the URLs in responses.
	APIPath   string
	RPCPrefix string
	// AppURL is the root of response URLs outside a request (WithRoot sets the
	// request's).
	AppURL string
}

// NewCore builds the core on a record service.
func NewCore(records *crud.Service, s Settings) *Core {
	return &Core{
		Records: records, Settings: s, Direct: FrameworkDirect(), Multipart: FrameworkMultipart(),
		Claims: CacheClaims(), Resizer: StdResizer{MaxPixels: s.MaxPixels}, RPCPrefix: "rpc",
	}
}

type rootKey struct{}

// WithRoot carries the request's root URL (`https://host`) for the URLs in
// responses.
func WithRoot(ctx context.Context, root string) context.Context {
	return context.WithValue(ctx, rootKey{}, strings.TrimRight(root, "/"))
}

func (c *Core) root(ctx context.Context) string {
	if r, _ := ctx.Value(rootKey{}).(string); r != "" {
		return r
	}
	return strings.TrimRight(c.AppURL, "/")
}

func (c *Core) now(ctx context.Context) time.Time { return date.Now(ctx).UTC() }

func (c *Core) table(name string) *schema.TableSchema {
	t, ok := c.Records.Tables().Get(name)
	if !ok {
		// The module registers its tables at startup; a missing one is a
		// programming error that must not reach a client as anything but a 500.
		panic("attachments: table " + name + " is not registered")
	}
	return t
}

func str1(row map[string]any, key string) string {
	switch v := row[key].(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

func intOf(row map[string]any, key string) int64 {
	switch v := row[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case string:
		var n int64
		fmt.Sscan(v, &n)
		return n
	}
	return 0
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// IsUUID reports whether v is a canonical UUID of any letter case.
func IsUUID(v string) bool { return uuidRe.MatchString(v) }

var intRe = regexp.MustCompile(`^[0-9]{1,18}$`)

// ValidID reports whether id can be the key of an attachment or a folder: a UUID
// when the keys are UUIDs, else a positive integer.
func (c *Core) ValidID(id string) bool {
	if c.Settings.UUIDKeys {
		return IsUUID(id)
	}
	return intRe.MatchString(id)
}

func warn(ctx context.Context, msg string, err error) {
	slog.WarnContext(ctx, "sp-api attachments: "+msg, "exception", className(err))
}

// storeFail logs a storage or database failure by class only and returns the
// generic error.
func storeFail(ctx context.Context, msg string, err error) *Error {
	warn(ctx, msg, err)
	return errStorage(err)
}

// Time ----------------------------------------------------------------------

var timeLayouts = []string{
	"2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05", time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02",
}

func parseTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, l := range timeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func sqlTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05") }

// ExpiresAt is when a temporary row expires: its `temp_timeout`, else its
// creation plus the retention (PHP resolveTempExpirationAt). ok is false for a
// row that is not temporary or has no usable time.
func (c *Core) ExpiresAt(row Row) (time.Time, bool) {
	if !IsTemp(str1(row, "visibility")) {
		return time.Time{}, false
	}
	if v := str1(row, "temp_timeout"); strings.TrimSpace(v) != "" {
		return parseTime(v)
	}
	created, ok := parseTime(str1(row, "created_at"))
	if !ok || c.Settings.TempLifetime <= 0 {
		return time.Time{}, false
	}
	return created.Add(c.Settings.tempLifetime()), true
}

// Expired reports whether a temporary row's time is up.
func (c *Core) Expired(ctx context.Context, row Row) bool {
	at, ok := c.ExpiresAt(row)
	return ok && !at.After(c.now(ctx))
}

// Lookups -------------------------------------------------------------------

func (c *Core) rows(ctx context.Context, caller crud.Caller, table string, q crud.RowsQuery) ([]Row, error) {
	out, err := c.Records.Rows(ctx, c.table(table), caller, q)
	if err != nil {
		var env *envelope.Error
		if errors.As(err, &env) {
			return nil, err
		}
		return nil, storeFail(ctx, "database read failed", err)
	}
	return out, nil
}

// Find loads the attachment with id within the caller's tenant. A missing id, a
// malformed one and another tenant's all give the same *Error (KindNotFound).
// A trashed attachment (soft deletes on) is not found.
func (c *Core) Find(ctx context.Context, caller crud.Caller, id string) (Row, error) {
	return c.find(ctx, caller, id, false)
}

// find is Find that can also see a trashed row, for the removal of its file.
func (c *Core) find(ctx context.Context, caller crud.Caller, id string, withTrashed bool) (Row, error) {
	if !c.ValidID(id) {
		return nil, errNotFound()
	}
	rows, err := c.rows(ctx, caller, Table, crud.RowsQuery{Equal: map[string]any{"id": strings.ToLower(id)}, Limit: 1, IncludeTrashed: withTrashed})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errNotFound()
	}
	return rows[0], nil
}

// ListFilter selects attachments for List.
type ListFilter struct {
	RecordType, RecordID, Collection, FolderID string
	Cursor                                     string
	Limit                                      int // 1..100, 25 when 0
}

// List returns attachments in ascending id order. Cursor is exclusive and
// compared as text; next is the last id of the page when more rows follow.
func (c *Core) List(ctx context.Context, caller crud.Caller, f ListFilter) (rows []Row, next string, err error) {
	limit := f.Limit
	if limit < 1 {
		limit = 25
	}
	limit = min(limit, 100)
	q := crud.RowsQuery{Equal: map[string]any{}, AfterKey: f.Cursor, Limit: limit + 1}
	if f.FolderID != "" {
		q.Equal["folder_id"] = f.FolderID
	}
	if f.RecordType != "" || f.RecordID != "" || f.Collection != "" {
		link := map[string]any{}
		if f.RecordType != "" {
			link["record_type"] = f.RecordType
		}
		if f.RecordID != "" {
			link["record_id"] = f.RecordID
		}
		if f.Collection != "" {
			link["collection_name"] = f.Collection
		}
		links, lerr := c.rows(ctx, caller, LinksTable, crud.RowsQuery{Equal: link})
		if lerr != nil {
			return nil, "", lerr
		}
		ids := make([]any, 0, len(links))
		for _, l := range links {
			ids = append(ids, str1(l, "attachment_id"))
		}
		if len(ids) == 0 {
			return nil, "", nil
		}
		q.In = map[string][]any{"id": ids}
	}
	got, err := c.rows(ctx, caller, Table, q)
	if err != nil {
		return nil, "", err
	}
	if len(got) > limit {
		got = got[:limit]
		next = str1(got[len(got)-1], "id")
	}
	return got, next, nil
}

// purge removes a row this module made or expired itself (a replaced file's
// row, an expired temporary file) for good. With soft deletes on a plain delete
// would only trash it and leave a tombstone for a file that is gone, so it
// force-deletes; the link table and a module without soft deletes delete as usual.
func (c *Core) purge(ctx context.Context, caller crud.Caller, table, id string) error {
	t := c.table(table)
	var err error
	if t.HasSoftDeletes() {
		_, err = c.Records.ForceDelete(ctx, t, caller, id)
	} else {
		_, err = c.Records.Delete(ctx, t, caller, id)
	}
	return err
}

// FirstLink is the first link of an attachment, "" values when it has none.
func (c *Core) FirstLink(ctx context.Context, caller crud.Caller, id string) (Row, error) {
	links, err := c.rows(ctx, caller, LinksTable, crud.RowsQuery{Equal: map[string]any{"attachment_id": id}, Limit: 1})
	if err != nil || len(links) == 0 {
		return nil, err
	}
	return links[0], nil
}

// Reading -------------------------------------------------------------------

// ReadSlice is a slice of a stored file.
type ReadSlice struct {
	Bytes []byte
	Total int64
}

func safeRelativePath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\x00\\") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// Disk is the named storage disk.
func (c *Core) Disk(name string) *storage.Disk { return storage.Use(name) }

// ReadRange reads length bytes from offset without reading the whole object.
// A file that is expired, missing or unreadable is KindNotFound, so the caller
// cannot tell the cases apart; an offset at or past the end is KindRange (a
// zero-byte file with offset 0 is the exception).
func (c *Core) ReadRange(ctx context.Context, row Row, offset, length int64) (*ReadSlice, error) {
	if c.Expired(ctx, row) {
		return nil, errNotFound()
	}
	disk, path := str1(row, "disk"), str1(row, "path")
	if disk == "" || !safeRelativePath(path) {
		return nil, errNotFound()
	}
	f, err := c.Disk(disk).ReadStream(ctx, path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			warn(ctx, "read failed", err)
		}
		return nil, errNotFound()
	}
	defer f.Close()
	total := f.Size
	rangeErr := newError(KindRange, http.StatusRequestedRangeNotSatisfiable, "Range not satisfiable.")
	if total == 0 {
		if offset == 0 {
			return &ReadSlice{Bytes: []byte{}, Total: 0}, nil
		}
		return nil, rangeErr
	}
	if offset < 0 || offset >= total {
		return nil, rangeErr
	}
	n := min(length, total-offset)
	if n <= 0 {
		return &ReadSlice{Bytes: []byte{}, Total: total}, nil
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		warn(ctx, "seek failed", err)
		return nil, errNotFound()
	}
	buf := make([]byte, n)
	got, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		warn(ctx, "read failed", err)
		return nil, errNotFound()
	}
	return &ReadSlice{Bytes: buf[:got], Total: total}, nil
}

// Presenting ----------------------------------------------------------------

// Present is the row as a client sees it: no `disk`, no `path`, and the
// `url`, `download_url` and (when enabled) `preview_url` of the file.
func (c *Core) Present(ctx context.Context, row Row) map[string]any {
	out := make(map[string]any, len(row)+3)
	for k, v := range row {
		if k == "disk" || k == "path" {
			continue
		}
		out[k] = v
	}
	c.appendURLs(ctx, row, out)
	return out
}

// ReadHook is the crud read hook of sp_attachments (PHP AttachmentTrigger::
// afterRead and the include resolver): every attachment a list, a show or an
// include returns gets `url`, `download_url` and (when enabled) `preview_url`.
// The hidden `disk`, `path` and the visibility are read from the table in one
// query, so a client `select` that leaves them out still gets the same URLs.
func (c *Core) ReadHook(ctx context.Context, caller crud.Caller, rows []map[string]any) error {
	var ids []any
	for _, r := range rows {
		if id := str1(r, "id"); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	full, err := c.rows(ctx, caller, Table, crud.RowsQuery{In: map[string][]any{"id": ids}})
	if err != nil {
		return err
	}
	byID := make(map[string]Row, len(full))
	for _, r := range full {
		byID[strings.ToLower(str1(r, "id"))] = r
	}
	for _, r := range rows {
		src, ok := byID[strings.ToLower(str1(r, "id"))]
		if !ok {
			src = r
		}
		c.appendURLs(ctx, src, r)
	}
	return nil
}

func (c *Core) fnURL(ctx context.Context, id string, tail ...string) string {
	u := c.root(ctx) + c.APIPath + "/" + Table
	if c.RPCPrefix != "" {
		u += "/" + c.RPCPrefix
	}
	return u + "/" + id + "/" + strings.Join(tail, "/")
}

func (c *Core) appendURLs(ctx context.Context, row Row, out map[string]any) {
	id := str1(row, "id")
	if id == "" {
		return
	}
	vis := str1(row, "visibility")
	if vis == "" {
		vis = "private"
	}
	view := c.fnURL(ctx, id, "view")
	out["download_url"] = c.fnURL(ctx, id, "download")
	out["url"] = c.resolveURL(ctx, row, vis, view)
	if u, _, ok := c.PreviewURL(ctx, row); ok {
		out["preview_url"] = u
	}
}

func (c *Core) canUseDirectURL(vis string) bool {
	switch vis {
	case "public":
		return true
	case "temp_public":
		return !c.Settings.ProtectTempPublic
	}
	return false
}

func (c *Core) resolveURL(ctx context.Context, row Row, vis, view string) string {
	if !c.canUseDirectURL(vis) || c.Settings.URLStrategy == "api" {
		return view
	}
	disk, path := str1(row, "disk"), strings.TrimLeft(str1(row, "path"), "/")
	if disk == "" || path == "" {
		return view
	}
	d := c.Disk(disk)
	var link string
	var err error
	if c.Settings.URLStrategy == "temporary" {
		link, err = d.TemporaryURL(ctx, path, time.Duration(max(1, c.Settings.TemporaryURLTTL))*time.Minute)
	} else {
		link, err = d.URL(ctx, path)
	}
	if err != nil || link == "" {
		return view
	}
	return link
}

// PreviewURL is the signed preview link of a row and its expiry, when preview
// signing is on and the visibility allows it: never for `public`, and for
// `temp_public` only when it is protected through download.
func (c *Core) PreviewURL(ctx context.Context, row Row) (link string, expires time.Time, ok bool) {
	vis := str1(row, "visibility")
	if !c.Settings.PreviewURLEnabled || c.Settings.AppKey == "" || vis == "public" || (vis == "temp_public" && !c.Settings.ProtectTempPublic) {
		return "", time.Time{}, false
	}
	id := str1(row, "id")
	tenant := ""
	if c.Settings.TenantColumn != "" {
		tenant = str1(row, c.Settings.TenantColumn)
	}
	exp := c.now(ctx).Add(time.Duration(max(1, c.Settings.PreviewURLTTL)) * time.Second)
	sig := PreviewSignature(c.Settings.AppKey, id, tenant, exp.Unix())
	return c.fnURL(ctx, id, "preview") + "?tenant=" + PercentEncode(tenant) + "&expires=" + fmt.Sprint(exp.Unix()) + "&signature=" + sig, exp, true
}

// Meta is the MCP row shape (wire spec `AttachmentMeta`): no path, disk or URL.
func (c *Core) Meta(row Row, link Row, withCreatedBy bool) map[string]any {
	out := map[string]any{
		"id": str1(row, "id"), "title": nilIfEmpty(row, "title"), "file_name": str1(row, "filename"),
		"mime_type": str1(row, "mime_type"), "size": intOf(row, "size"), "visibility": str1(row, "visibility"),
		"folder_id": nilIfEmpty(row, "folder_id"), "created_at": isoTime(row, "created_at"),
	}
	if link != nil {
		out["collection_name"] = nilIfEmpty(link, "collection_name")
		out["record_type"] = str1(link, "record_type")
		out["record_id"] = str1(link, "record_id")
	}
	if cb, ok := row["created_by"]; ok && withCreatedBy && cb != nil {
		out["created_by"] = fmt.Sprint(cb)
	}
	return out
}

func nilIfEmpty(row Row, key string) any {
	if v := str1(row, key); v != "" {
		return v
	}
	return nil
}

// ISOTime is a row timestamp as the MCP tools present it, nil when unset.
func ISOTime(row Row, key string) any { return isoTime(row, key) }

func isoTime(row Row, key string) any {
	t, ok := parseTime(str1(row, key))
	if !ok {
		return nil
	}
	return t.Format("2006-01-02T15:04:05.000000Z")
}

func (c *Core) newKey(ctx context.Context, visibility, name string) string {
	return NewKey(c.Settings.StoragePrefix, IsPublicVisibility(visibility), c.now(ctx).Format("2006/01/02"), str.UUID(), SafeExtension(name))
}

// readHead reads up to SniffBytes from r and rewinds it.
func readHead(r io.ReadSeeker) ([]byte, error) {
	buf, err := io.ReadAll(io.LimitReader(r, SniffBytes))
	if err != nil {
		return nil, err
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return buf, nil
}

func bytesReader(b []byte) io.ReadSeeker { return bytes.NewReader(b) }

// fnEndpoint is the URL of a table function of the module (`complete-upload`).
func (c *Core) fnEndpoint(ctx context.Context, name string) string {
	u := c.root(ctx) + c.APIPath + "/" + Table
	if c.RPCPrefix != "" {
		u += "/" + c.RPCPrefix
	}
	return u + "/" + name
}
