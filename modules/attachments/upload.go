package attachments

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/storage"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
)

// Target is the record a file is linked to.
type Target struct {
	Table      string
	RecordID   string
	Collection string // "default" when empty
	ReplaceOld bool
}

func (t Target) set() bool { return t.Table != "" && t.RecordID != "" }

func (t Target) collection() string {
	if t.Collection == "" {
		return "default"
	}
	return t.Collection
}

// Options are the fields every way of making an attachment shares.
type Options struct {
	FolderID string
	Title    string
	Caption  string
	// Visibility is the requested one ("" private, or the temp default with
	// AsTemp). AsTemp forces a temporary visibility.
	Visibility string
	AsTemp     bool
	// TempTimeoutMinutes / TempTimeoutAt set when a temporary file expires; the
	// retention applies when neither is set.
	TempTimeoutMinutes int
	TempTimeoutAt      *time.Time
	Target             Target
}

// ResizeRequest asks for a resize on upload.
type ResizeRequest struct {
	SizeName      string
	Width, Height int
	Fit           string
}

// UploadRequest is one file to store. Body is read once for the head (to sniff
// its type) and once to store; Size is its length.
type UploadRequest struct {
	Name string
	Body io.ReadSeeker
	Size int64
	Options
	Resize *ResizeRequest
	// TypeAfterChecks runs the content-type check after the folder and record
	// checks (the MCP order); the HTTP order checks the type first.
	TypeAfterChecks bool
}

// ResolveVisibility is PHP resolveVisibility.
func (c *Core) ResolveVisibility(requested string, asTemp bool, def string) string {
	temp := func(v string) bool { return v == "temp_private" || v == "temp_public" }
	if strings.TrimSpace(requested) != "" {
		if asTemp && !temp(requested) {
			return c.Settings.DefaultTempVis
		}
		return requested
	}
	if asTemp {
		return c.Settings.DefaultTempVis
	}
	return def
}

// TempTimeout is when a file of this visibility expires: nil for a permanent
// one (PHP resolveTempTimeout).
func (c *Core) TempTimeout(ctx context.Context, visibility string, minutes int, at *time.Time) any {
	if !IsTemp(visibility) {
		return nil
	}
	switch {
	case at != nil:
		return sqlTime(*at)
	case minutes > 0:
		return sqlTime(c.now(ctx).Add(time.Duration(minutes) * time.Minute))
	}
	return sqlTime(c.now(ctx).Add(c.Settings.tempLifetime()))
}

// TimeoutTooFar reports a `temp_timeout_at` beyond the maximum.
func (c *Core) TimeoutTooFar(ctx context.Context, at *time.Time) bool {
	return at != nil && at.After(c.now(ctx).Add(time.Duration(max(1, c.Settings.MaxTempTimeoutMin))*time.Minute))
}

// CheckFolder is PHP folderExists: a folder id is checked only when the
// operator turned folder validation on.
func (c *Core) CheckFolder(ctx context.Context, caller crud.Caller, folderID string) error {
	if strings.TrimSpace(folderID) == "" || !c.Settings.ValidateFolder {
		return nil
	}
	if c.ValidID(folderID) {
		rows, err := c.rows(ctx, caller, FoldersTable, crud.RowsQuery{Equal: map[string]any{"id": strings.ToLower(folderID)}, Limit: 1})
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			return nil
		}
	}
	return newError(KindFolder, http.StatusUnprocessableEntity, "Folder not found")
}

// TargetAuthorized asks the host's record authorizer (PHP targetRecordAuthorized).
func (c *Core) TargetAuthorized(ctx context.Context, caller crud.Caller, action, table, recordID string) bool {
	if c.RecordAuthorizer == nil {
		return true
	}
	return c.RecordAuthorizer(ctx, RecordAccess{Actor: caller.ActorID, Action: action, Table: table, RecordID: recordID, Tenant: caller.TenantID})
}

// TargetExists is PHP targetRecordExists: checked only when record validation is
// on; an unknown table passes unless FailUnknownTables.
func (c *Core) TargetExists(ctx context.Context, caller crud.Caller, table, recordID string) (bool, error) {
	if !c.Settings.ValidateRecord {
		return true, nil
	}
	if strings.TrimSpace(table) == "" || recordID == "" {
		return false, nil
	}
	t, ok := c.Records.Tables().Get(table)
	if !ok {
		return !c.Settings.FailUnknownTables, nil
	}
	var key any = recordID
	if t.KeyType() == "uuid" {
		if !IsUUID(recordID) {
			return false, nil
		}
		key = strings.ToLower(recordID)
	}
	rows, err := c.rows(ctx, crud.Caller{TenantID: caller.TenantID, ActorID: caller.ActorID}, table, crud.RowsQuery{Equal: map[string]any{t.Key(): key}, Limit: 1})
	if err != nil {
		var env *envelope.Error
		if errors.As(err, &env) {
			return false, nil
		}
		return false, err
	}
	return len(rows) > 0, nil
}

// CheckTarget refuses a link the caller may not make or to a record that does
// not exist, with PHP's bare `{"message"}` answers (403 and 404).
func (c *Core) CheckTarget(ctx context.Context, caller crud.Caller, action string, t Target) error {
	if !t.set() {
		return nil
	}
	if !c.TargetAuthorized(ctx, caller, action, t.Table, t.RecordID) {
		return bare(KindForbidden, http.StatusForbidden, "Attachment access denied")
	}
	ok, err := c.TargetExists(ctx, caller, t.Table, t.RecordID)
	if err != nil {
		return err
	}
	if !ok {
		return bare(KindRecord, http.StatusNotFound, "Target record not found")
	}
	return nil
}

// UploadBytes is Upload over an in-memory body.
func (c *Core) UploadBytes(ctx context.Context, caller crud.Caller, name string, body []byte, o Options) (Row, error) {
	return c.Upload(ctx, caller, UploadRequest{Name: name, Body: bytesReader(body), Size: int64(len(body)), Options: o, TypeAfterChecks: true})
}

// Upload checks, stores and records one file (PHP `upload`): the size, the
// blocked types, the folder and the record link, then the object, then the row
// and its link in one transaction. The stored type is the sniffed one: the
// bytes beat the client's word. On any failure the object is removed.
func (c *Core) Upload(ctx context.Context, caller crud.Caller, req UploadRequest) (Row, error) {
	if req.Size > c.Settings.MaxUploadBytes {
		return nil, errField("file", "The file field must not be greater than "+itoa(c.Settings.MaxUploadBytes/1024)+" kilobytes.")
	}
	ext := Extension(req.Name)
	head, err := readHead(req.Body)
	if err != nil {
		return nil, storeFail(ctx, "reading the upload failed", err)
	}
	mime := SniffMIME(head)
	typeCheck := func() error {
		if c.Settings.Policy.IsBlockedSniffed(ext, mime) {
			return errTypeBlocked()
		}
		return nil
	}
	if req.TypeAfterChecks {
		if c.Settings.Policy.IsBlocked(ext, "") {
			return nil, errTypeBlocked()
		}
	} else if err := typeCheck(); err != nil {
		return nil, err
	}
	if err := c.CheckFolder(ctx, caller, req.FolderID); err != nil {
		return nil, err
	}
	if err := c.CheckTarget(ctx, caller, "link", req.Target); err != nil {
		return nil, err
	}
	if req.TypeAfterChecks {
		if err := typeCheck(); err != nil {
			return nil, err
		}
	}

	body, size := req.Body, req.Size
	if rz := req.Resize; rz != nil && strings.HasPrefix(mime, "image/") && mime != "image/svg+xml" {
		w, h, fit := rz.Width, rz.Height, rz.Fit
		if s, ok := c.Settings.ImageSizes[rz.SizeName]; ok && rz.SizeName != "" {
			if s.Width > 0 {
				w = s.Width
			}
			if s.Height > 0 {
				h = s.Height
			}
			if s.Fit != "" {
				fit = s.Fit
			}
		}
		if w > 0 || h > 0 {
			raw, rerr := io.ReadAll(body)
			if rerr != nil {
				return nil, storeFail(ctx, "reading the upload failed", rerr)
			}
			out, rerr := c.Resizer.Resize(ctx, raw, ResizeSpec{Width: w, Height: h, Fit: fit})
			if rerr != nil {
				return nil, resizeError(rerr)
			}
			body, size, mime = bytesReader(out.Bytes), int64(len(out.Bytes)), out.MIME
		}
	}

	visibility := c.ResolveVisibility(req.Visibility, req.AsTemp, "private")
	disk := c.Settings.DiskFor(visibility)
	key := c.newKey(ctx, visibility, req.Name)
	if err := c.Disk(disk).WriteStream(ctx, key, body); err != nil {
		_ = c.Disk(disk).Delete(ctx, key)
		return nil, storeFail(ctx, "storing the upload failed", err)
	}
	row, err := c.persist(ctx, caller, persistInput{
		Options: req.Options, Disk: disk, Key: key, FileName: StoredFileName(req.Name),
		MIME: mime, Size: size, Visibility: visibility,
	})
	if err != nil {
		c.discard(ctx, disk, key)
		return nil, err
	}
	return row, nil
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func resizeError(err error) *Error {
	switch {
	case errors.Is(err, ErrTooManyPixels):
		return errInvalid("The image is too large to process")
	case errors.Is(err, ErrUnsupportedImage):
		return errInvalid("The image could not be processed")
	}
	return errInvalid("The image could not be processed")
}

// discard removes an object a failed operation left behind.
func (c *Core) discard(ctx context.Context, disk, key string) {
	if err := c.Disk(disk).Delete(ctx, key); err != nil && !errors.Is(err, fs_notExist) {
		warn(ctx, "removing a stored object failed", err)
	}
}

type persistInput struct {
	Options
	Disk, Key, FileName, MIME string
	Size                      int64
	Visibility                string
	Caption                   string
}

// persist writes the attachment row and its link in one transaction. The
// record service dispatches the audit, webhook and broadcast events inside it,
// so they fire after the commit and never for a rolled back write.
func (c *Core) persist(ctx context.Context, caller crud.Caller, in persistInput) (Row, error) {
	payload := map[string]any{
		"folder_id": nilStr(in.FolderID), "title": nilStr(in.Title), "caption": nilStr(in.Caption),
		"disk": in.Disk, "path": in.Key, "filename": in.FileName, "mime_type": in.MIME,
		"size": in.Size, "visibility": in.Visibility,
		"temp_timeout": c.TempTimeout(ctx, in.Visibility, in.TempTimeoutMinutes, in.TempTimeoutAt),
	}
	var created map[string]any
	err := c.Records.Transaction(ctx, caller, func(ctx context.Context) error {
		var err error
		var old []Row
		if in.Target.set() && in.Target.ReplaceOld {
			if old, err = c.rows(ctx, caller, LinksTable, crud.RowsQuery{Equal: map[string]any{
				"record_type": in.Target.Table, "record_id": in.Target.RecordID, "collection_name": in.Target.collection(),
			}}); err != nil {
				return err
			}
		}
		if created, err = c.Records.Create(ctx, c.table(Table), caller, payload); err != nil {
			return err
		}
		if !in.Target.set() {
			return nil
		}
		if _, err = c.Records.Create(ctx, c.table(LinksTable), caller, map[string]any{
			"attachment_id": str1(created, "id"), "record_id": in.Target.RecordID,
			"record_type": in.Target.Table, "collection_name": in.Target.collection(),
		}); err != nil {
			return err
		}
		return c.dropReplaced(ctx, caller, old)
	})
	if err != nil {
		var env *envelope.Error
		if errors.As(err, &env) {
			return nil, err
		}
		return nil, storeFail(ctx, "recording the attachment failed", err)
	}
	row := Row{}
	for k, v := range created {
		row[k] = v
	}
	row["disk"], row["path"] = in.Disk, in.Key
	return row, nil
}

func nilStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// dropReplaced is replace_old: the links a record had in a collection go, and the
// attachments only those links used (row and, after the commit, file).
func (c *Core) dropReplaced(ctx context.Context, caller crud.Caller, old []Row) error {
	for _, link := range old {
		if _, err := c.Records.Delete(ctx, c.table(LinksTable), caller, str1(link, "id")); err != nil {
			return err
		}
		attID := str1(link, "attachment_id")
		if attID == "" {
			continue
		}
		others, err := c.rows(ctx, caller, LinksTable, crud.RowsQuery{Equal: map[string]any{"attachment_id": attID}, Limit: 1})
		if err != nil {
			return err
		}
		if len(others) > 0 {
			continue
		}
		if _, err := c.Records.Delete(ctx, c.table(Table), caller, attID); err != nil {
			var env *envelope.Error
			if errors.As(err, &env) && env.Status == http.StatusNotFound {
				continue
			}
			return err
		}
	}
	return nil
}

// CloneRequest is a temporary copy of an attachment.
type CloneRequest struct {
	SourceID string
	Options
	// HasFolder, HasTitle and HasCaption say the request carried the field (so
	// null overrides the source's value).
	HasFolder, HasTitle, HasCaption bool
	// AsTempOverride is the request's `as_temp`; nil means true (a clone is
	// temporary unless told otherwise).
	AsTempOverride *bool
}

// CloneTemp copies an attachment's file to a new key as a temporary attachment
// (PHP `cloneTemp`). The copy is temporary unless the request turns that off.
func (c *Core) CloneTemp(ctx context.Context, caller crud.Caller, req CloneRequest) (Row, error) {
	if err := c.CheckFolder(ctx, caller, req.FolderID); err != nil {
		return nil, err
	}
	if err := c.CheckTarget(ctx, caller, "link", req.Target); err != nil {
		return nil, err
	}
	src, err := c.Find(ctx, caller, req.SourceID)
	if err != nil {
		return nil, err
	}
	asTemp := req.AsTempOverride == nil || *req.AsTempOverride
	vis := c.ResolveVisibility(req.Visibility, asTemp, str1(src, "visibility"))
	disk := c.Settings.DiskFor(vis)
	name := str1(src, "filename")
	ext := Extension(name)
	if ext == "" {
		ext = Extension(str1(src, "path"))
	}
	key := c.newKey(ctx, vis, "x."+ext)
	srcDisk, srcPath := str1(src, "disk"), str1(src, "path")
	if !safeRelativePath(srcPath) {
		return nil, errFileMissing()
	}
	if err := c.copyObject(ctx, srcDisk, srcPath, disk, key); err != nil {
		return nil, err
	}
	in := persistInput{
		Options: req.Options, Disk: disk, Key: key, FileName: name, MIME: str1(src, "mime_type"),
		Size: intOf(src, "size"), Visibility: vis,
	}
	if !req.HasFolder {
		in.FolderID = str1(src, "folder_id")
	}
	if !req.HasTitle {
		in.Title = str1(src, "title")
	}
	if !req.HasCaption {
		in.Caption = str1(src, "caption")
	} else {
		in.Caption = req.Caption
	}
	if in.FileName == "" {
		in.FileName = key[strings.LastIndexByte(key, '/')+1:]
	}
	row, err := c.persist(ctx, caller, in)
	if err != nil {
		c.discard(ctx, disk, key)
		return nil, err
	}
	return row, nil
}

func (c *Core) copyObject(ctx context.Context, fromDisk, from, toDisk, to string) error {
	src := c.Disk(fromDisk)
	var err error
	if fromDisk == toDisk {
		err = src.Copy(ctx, from, to)
	} else {
		err = src.CopyToDisk(ctx, from, c.Disk(toDisk), to)
	}
	if err == nil {
		return nil
	}
	if errors.Is(err, fs_notExist) {
		return errFileMissing()
	}
	return storeFail(ctx, "cloning the file failed", err)
}

// Delete removes an object from a disk (used by the delete trigger).
func (c *Core) removeFile(ctx context.Context, disk, key string) {
	if disk == "" || !safeRelativePath(key) {
		return
	}
	var d *storage.Disk = c.Disk(disk)
	if err := d.Delete(ctx, key); err != nil && !errors.Is(err, fs_notExist) {
		warn(ctx, "removing a file failed", err)
	}
}

// RemoveAfterCommit deletes the file of an attachment row once the surrounding
// transaction commits (at once outside one); a rollback keeps it.
func (c *Core) RemoveAfterCommit(ctx context.Context, row Row) {
	disk, key := str1(row, "disk"), str1(row, "path")
	_ = db.AfterCommit(ctx, func(ctx context.Context) error {
		c.removeFile(ctx, disk, key)
		return nil
	})
}
