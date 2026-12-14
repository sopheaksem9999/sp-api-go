package attachments

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/handlers"
)

// Server is the HTTP side of the module: the functions under
// `/{table}/{rpc}/...` of sp_attachments. It parses, authorizes and renders;
// everything else is Core.
type Server struct {
	Core *Core
}

// UploadLimit is the body size the upload routes must accept: the file cap
// plus room for the form fields.
func (s *Server) UploadLimit() int64 { return s.Core.Settings.MaxUploadBytes + (1 << 20) }

func (s *Server) ok(r *web.Request, data any) *web.Response {
	return envelope.OK(r, http.StatusOK, data, nil)
}

// statusCode is the envelope code of a failure the core reports.
func statusCode(status int) envelope.ErrorCode {
	switch status {
	case http.StatusForbidden:
		return envelope.PermissionDenied
	case http.StatusNotFound:
		return envelope.ResourceNotFound
	case http.StatusUnprocessableEntity, http.StatusBadRequest, http.StatusConflict:
		return envelope.InvalidRequest
	case http.StatusInternalServerError:
		return envelope.InternalError
	}
	return envelope.GeneralError
}

func (s *Server) fail(r *web.Request, err error) *web.Response {
	var e *Error
	if errors.As(err, &e) {
		switch {
		case e.Bare:
			return web.JSON(map[string]any{"message": e.Message}).WithStatus(e.Status)
		case len(e.Fields) > 0:
			return envelope.Failure(r, envelope.ValidationError(e.Message, e.Fields))
		}
		return envelope.Failure(r, envelope.NewError(e.Status, statusCode(e.Status), e.Message))
	}
	var env *envelope.Error
	if errors.As(err, &env) {
		return envelope.Failure(r, env)
	}
	return web.Fail(err)
}

func methodNotAllowed(r *web.Request, allow string) *web.Response {
	e := envelope.NewError(http.StatusMethodNotAllowed, envelope.GeneralError, "Method not allowed")
	e.Allow = allow
	return envelope.Failure(r, e)
}

func badBody(r *web.Request) *web.Response {
	return envelope.Failure(r, envelope.NewError(http.StatusUnprocessableEntity, envelope.InvalidRequest, "The request body must be valid JSON."))
}

// Hook is the handlers.TableHook of sp_attachments. It returns nil for a path
// the module does not serve, which the function registry then answers.
func (s *Server) Hook(r *web.Request, h handlers.CRUD, fn string, extra []string) *web.Response {
	r = r.WithContext(WithRoot(r.Context(), r.Root()))
	switch len(extra) {
	case 0:
		switch fn {
		case "upload":
			return s.only(r, http.MethodPost, func() *web.Response { return s.upload(r, h) })
		case "clone-temp":
			return s.only(r, http.MethodPost, func() *web.Response { return s.cloneTemp(r, h) })
		case "create-upload-url":
			return s.only(r, http.MethodPost, func() *web.Response { return s.createUploadURL(r, h) })
		case "complete-upload":
			return s.only(r, http.MethodPost, func() *web.Response { return s.completeUpload(r, h) })
		case "create-multipart-upload":
			return s.only(r, http.MethodPost, func() *web.Response { return s.createMultipart(r, h) })
		case "sign-multipart-part":
			return s.only(r, http.MethodPost, func() *web.Response { return s.signPart(r, h) })
		case "abort-multipart-upload":
			return s.only(r, http.MethodPost, func() *web.Response { return s.abortMultipart(r, h) })
		case "complete-multipart-upload":
			return s.only(r, http.MethodPost, func() *web.Response { return s.completeMultipart(r, h) })
		case "folders":
			switch r.Method {
			case http.MethodGet:
				return s.listFolders(r, h)
			case http.MethodPost:
				return s.createFolder(r, h)
			}
			return methodNotAllowed(r, "GET, POST")
		}
	case 1:
		if fn == "folders" {
			switch r.Method {
			case http.MethodPut, http.MethodPatch:
				return s.updateFolder(r, h, extra[0])
			case http.MethodDelete:
				return s.deleteFolder(r, h, extra[0])
			}
			return methodNotAllowed(r, "PUT, PATCH, DELETE")
		}
		switch extra[0] {
		case "view", "download", "preview":
			return s.only(r, http.MethodGet, func() *web.Response { return s.file(r, h, fn, extra[0]) })
		}
	case 2, 3:
		if fn != "record" {
			return nil
		}
		if len(extra) == 3 {
			return s.only(r, http.MethodDelete, func() *web.Response { return s.unlink(r, h, extra[0], extra[1], extra[2]) })
		}
		switch r.Method {
		case http.MethodGet:
			return s.recordLinks(r, h, extra[0], extra[1])
		case http.MethodPost:
			return s.link(r, h, extra[0], extra[1])
		}
		return methodNotAllowed(r, "GET, POST")
	}
	return nil
}

func (s *Server) only(r *web.Request, method string, run func() *web.Response) *web.Response {
	if r.Method != method {
		return methodNotAllowed(r, method)
	}
	return run()
}

func (s *Server) auth(r *web.Request, h handlers.CRUD, table string, actions ...access.Action) (crud.Caller, *web.Response) {
	_, caller, res := h.Authorize(r, table, actions...)
	return caller, res
}

// options reads the fields every way of making an attachment shares, with the
// validation of PHP's `upload`.
func (s *Server) options(in *input, p problems) Options {
	set := s.Core.Settings
	o := Options{
		FolderID: in.str(p, "folder_id", 0, false),
		Title:    in.str(p, "title", 255, false),
		Caption:  in.str(p, "caption", 0, false),
		AsTemp:   in.flag("as_temp"),
	}
	o.Visibility = in.oneOf(p, "visibility", false, Visibilities...)
	if n, ok := in.integer(p, "temp_timeout_minutes", 1, int64(set.MaxTempTimeoutMin), false); ok {
		o.TempTimeoutMinutes = int(n)
	}
	o.TempTimeoutAt = in.date(p, "temp_timeout_at")
	o.Target = Target{
		Table:      in.str(p, "record_type", 0, false),
		RecordID:   in.str(p, "record_id", 0, false),
		Collection: in.str(p, "collection_name", 0, false),
		ReplaceOld: in.flag("replace_old"),
	}
	return o
}

func (s *Server) timeoutTooFar(r *web.Request, o Options) *web.Response {
	if o.TempTimeoutAt != nil && s.Core.TimeoutTooFar(r.Context(), o.TempTimeoutAt) {
		return envelope.Failure(r, envelope.NewError(http.StatusUnprocessableEntity, envelope.InvalidRequest, "Temporary timeout exceeds maximum allowed minutes"))
	}
	return nil
}

func (s *Server) upload(r *web.Request, h handlers.CRUD) *web.Response {
	caller, res := s.auth(r, h, Table, access.Create)
	if res != nil {
		return res
	}
	in, err := readInput(r)
	if err != nil {
		return s.inputFailure(r, err)
	}
	if in.flag("replace_old") {
		if _, res := s.auth(r, h, Table, access.Delete); res != nil {
			return res
		}
	}
	p := problems{}
	if in.file == nil {
		p.add("file", "The file field is required.")
	}
	o := s.options(in, p)
	var rz *ResizeRequest
	w, hasW := in.integer(p, "w", 10, 3000, false)
	hh, hasH := in.integer(p, "h", 10, 3000, false)
	fit := in.oneOf(p, "fit", false, FitCrop, FitContain)
	size := in.str(p, "size_name", 0, false)
	if hasW || hasH || size != "" {
		if fit == "" {
			fit = FitContain
		}
		rz = &ResizeRequest{SizeName: size, Width: int(w), Height: int(hh), Fit: fit}
	}
	if e := p.err(); e != nil {
		return s.fail(r, e)
	}
	if res := s.timeoutTooFar(r, o); res != nil {
		return res
	}
	f, err := in.file.Open()
	if err != nil {
		return s.fail(r, errStorage(err))
	}
	defer f.Close()
	row, err := s.Core.Upload(r.Context(), caller, UploadRequest{Name: in.file.Name, Body: f, Size: in.file.Size, Options: o, Resize: rz})
	if err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, s.Core.Present(r.Context(), row))
}

func (s *Server) inputFailure(r *web.Request, err error) *web.Response {
	var we *web.Error
	if errors.As(err, &we) && we.Status != http.StatusBadRequest {
		return web.Fail(err)
	}
	return badBody(r)
}

func (s *Server) cloneTemp(r *web.Request, h handlers.CRUD) *web.Response {
	caller, res := s.auth(r, h, Table, access.Create)
	if res != nil {
		return res
	}
	in, err := readInput(r)
	if err != nil {
		return s.inputFailure(r, err)
	}
	if in.flag("replace_old") {
		if _, res := s.auth(r, h, Table, access.Delete); res != nil {
			return res
		}
	}
	p := problems{}
	id := in.str(p, "attachment_id", 0, true)
	o := s.options(in, p)
	if e := p.err(); e != nil {
		return s.fail(r, e)
	}
	if res := s.timeoutTooFar(r, o); res != nil {
		return res
	}
	req := CloneRequest{SourceID: id, Options: o}
	_, req.HasFolder = in.vals["folder_id"]
	_, req.HasTitle = in.vals["title"]
	_, req.HasCaption = in.vals["caption"]
	if _, given := in.vals["as_temp"]; given {
		v := in.flag("as_temp")
		req.AsTempOverride = &v
		req.AsTemp = v
	}
	row, err := s.Core.CloneTemp(r.Context(), caller, req)
	if err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, s.Core.Present(r.Context(), row))
}

func (s *Server) createUploadURL(r *web.Request, h handlers.CRUD) *web.Response {
	caller, res := s.auth(r, h, Table, access.Create)
	if res != nil {
		return res
	}
	in, err := readInput(r)
	if err != nil {
		return s.inputFailure(r, err)
	}
	p := problems{}
	req := UploadURLRequest{
		FileName:    in.str(p, "filename", 255, true),
		ContentType: in.str(p, "content_type", 255, false),
		Visibility:  in.oneOf(p, "visibility", false, Visibilities...),
		FolderID:    in.str(p, "folder_id", 0, false),
	}
	if e := p.err(); e != nil {
		return s.fail(r, e)
	}
	out, err := s.Core.CreateUploadURL(r.Context(), caller, req)
	if err != nil {
		return s.fail(r, err)
	}
	data := map[string]any{
		"key": out.Key, "upload_token": out.Token, "expires_at": out.ExpiresAt,
		"visibility": out.Visibility, "method": out.Method, "headers": out.Headers, "disk": out.Disk,
	}
	if out.UploadURL != "" {
		data["upload_url"] = out.UploadURL
	} else {
		data["upload_url"] = nil
		data["complete_endpoint"] = s.Core.fnEndpoint(r.Context(), "complete-upload")
	}
	return s.ok(r, data)
}

func (s *Server) completeUpload(r *web.Request, h handlers.CRUD) *web.Response {
	caller, res := s.auth(r, h, Table, access.Create)
	if res != nil {
		return res
	}
	in, err := readInput(r)
	if err != nil {
		return s.inputFailure(r, err)
	}
	if in.flag("replace_old") {
		if _, res := s.auth(r, h, Table, access.Delete); res != nil {
			return res
		}
	}
	p := problems{}
	req := CompleteRequest{
		Key:      in.str(p, "key", 0, true),
		Token:    in.str(p, "upload_token", 0, true),
		FileName: in.str(p, "filename", 255, false),
	}
	if n, ok := in.integer(p, "expires_at", 0, 0, true); ok {
		req.Expires = n
	}
	in.str(p, "content_type", 255, false)
	req.Visibility = in.oneOf(p, "visibility", false, Visibilities...)
	req.Options = s.options(in, p)
	if e := p.err(); e != nil {
		return s.fail(r, e)
	}
	if res := s.timeoutTooFar(r, req.Options); res != nil {
		return res
	}
	if in.file != nil {
		f, oerr := in.file.Open()
		if oerr != nil {
			return s.fail(r, errStorage(oerr))
		}
		defer f.Close()
		req.Body, req.Size = f, in.file.Size
		if req.FileName == "" {
			req.FileName = in.file.Name
		}
	}
	row, err := s.Core.CompleteUpload(r.Context(), caller, req)
	if err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, s.Core.Present(r.Context(), row))
}

func (s *Server) createMultipart(r *web.Request, h handlers.CRUD) *web.Response {
	caller, res := s.auth(r, h, Table, access.Create)
	if res != nil {
		return res
	}
	in, err := readInput(r)
	if err != nil {
		return s.inputFailure(r, err)
	}
	p := problems{}
	req := UploadURLRequest{
		FileName:    in.str(p, "filename", 255, true),
		ContentType: in.str(p, "content_type", 255, false),
		Visibility:  in.oneOf(p, "visibility", false, Visibilities...),
		FolderID:    in.str(p, "folder_id", 0, false),
	}
	if e := p.err(); e != nil {
		return s.fail(r, e)
	}
	m, err := s.Core.CreateMultipart(r.Context(), caller, req)
	if err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, map[string]any{
		"key": m.Key, "upload_id": m.UploadID, "part_size": m.PartSize,
		"upload_token": m.Token, "expires_at": m.ExpiresAt, "disk": m.Disk,
	})
}

func (s *Server) ref(in *input, p problems, visibilityRequired bool) MultipartRef {
	ref := MultipartRef{
		Key: in.str(p, "key", 0, true), UploadID: in.str(p, "upload_id", 0, true), Token: in.str(p, "upload_token", 0, true),
	}
	if n, ok := in.integer(p, "expires_at", 0, 0, true); ok {
		ref.Expires = n
	}
	ref.Visibility = in.oneOf(p, "visibility", visibilityRequired, Visibilities...)
	return ref
}

func (s *Server) signPart(r *web.Request, h handlers.CRUD) *web.Response {
	caller, res := s.auth(r, h, Table, access.Create)
	if res != nil {
		return res
	}
	in, err := readInput(r)
	if err != nil {
		return s.inputFailure(r, err)
	}
	p := problems{}
	ref := s.ref(in, p, false)
	part, _ := in.integer(p, "part_number", 1, 0, true)
	if e := p.err(); e != nil {
		return s.fail(r, e)
	}
	signed, expires, err := s.Core.SignMultipartPart(r.Context(), caller, ref, int(part))
	if err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, map[string]any{"url": signed.URL, "headers": signed.Headers, "expires_at": expires})
}

func (s *Server) abortMultipart(r *web.Request, h handlers.CRUD) *web.Response {
	caller, res := s.auth(r, h, Table, access.Create)
	if res != nil {
		return res
	}
	in, err := readInput(r)
	if err != nil {
		return s.inputFailure(r, err)
	}
	p := problems{}
	ref := s.ref(in, p, true)
	if e := p.err(); e != nil {
		return s.fail(r, e)
	}
	if err := s.Core.AbortMultipart(r.Context(), caller, ref); err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, map[string]any{"aborted": true})
}

func (s *Server) completeMultipart(r *web.Request, h handlers.CRUD) *web.Response {
	caller, res := s.auth(r, h, Table, access.Create)
	if res != nil {
		return res
	}
	in, err := readInput(r)
	if err != nil {
		return s.inputFailure(r, err)
	}
	if in.flag("replace_old") {
		if _, res := s.auth(r, h, Table, access.Delete); res != nil {
			return res
		}
	}
	p := problems{}
	req := MultipartComplete{Ref: s.ref(in, p, false), FileName: in.str(p, "filename", 255, false)}
	req.Options = s.options(in, p)
	list, _ := in.vals["parts"].([]any)
	if len(list) == 0 {
		p.add("parts", "The parts field is required.")
	}
	for i, item := range list {
		m, _ := item.(map[string]any)
		sub := &input{vals: m}
		if m == nil {
			p.add("parts."+strconv.Itoa(i), "The parts."+strconv.Itoa(i)+" field must be an object.")
			continue
		}
		n, _ := sub.integer(p, "part_number", 1, 0, true)
		etag := sub.str(p, "etag", 0, true)
		req.Parts = append(req.Parts, PartETag{PartNumber: int(n), ETag: etag})
	}
	if e := p.err(); e != nil {
		return s.fail(r, e)
	}
	if res := s.timeoutTooFar(r, req.Options); res != nil {
		return res
	}
	row, err := s.Core.CompleteMultipart(r.Context(), caller, req)
	if err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, s.Core.Present(r.Context(), row))
}

// Folders -------------------------------------------------------------------

func (s *Server) listFolders(r *web.Request, h handlers.CRUD) *web.Response {
	caller, res := s.auth(r, h, FoldersTable, access.View)
	if res != nil {
		return res
	}
	page, err := s.Core.ListFolders(r.Context(), caller, r.URL.Query())
	if err != nil {
		return s.fail(r, err)
	}
	out := envelope.OK(r, http.StatusOK, page.Rows, page.Meta)
	for k, v := range page.Headers {
		out = out.WithHeader(k, v)
	}
	return out
}

func (s *Server) folderBody(r *web.Request, create bool) (map[string]any, *web.Response) {
	in, err := readInput(r)
	if err != nil {
		return nil, s.inputFailure(r, err)
	}
	vals, verr := FolderInput(in.vals, create)
	if verr != nil {
		return nil, s.fail(r, verr)
	}
	return vals, nil
}

func (s *Server) createFolder(r *web.Request, h handlers.CRUD) *web.Response {
	caller, res := s.auth(r, h, FoldersTable, access.Create)
	if res != nil {
		return res
	}
	body, res := s.folderBody(r, true)
	if res != nil {
		return res
	}
	row, err := s.Core.CreateFolder(r.Context(), caller, body)
	if err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, row)
}

func (s *Server) updateFolder(r *web.Request, h handlers.CRUD, id string) *web.Response {
	caller, res := s.auth(r, h, FoldersTable, access.Update)
	if res != nil {
		return res
	}
	body, res := s.folderBody(r, false)
	if res != nil {
		return res
	}
	row, err := s.Core.UpdateFolder(r.Context(), caller, id, body)
	if err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, row)
}

func (s *Server) deleteFolder(r *web.Request, h handlers.CRUD, id string) *web.Response {
	caller, res := s.auth(r, h, FoldersTable, access.Delete)
	if res != nil {
		return res
	}
	if err := s.Core.DeleteFolder(r.Context(), caller, id); err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, map[string]any{"deleted": true})
}

// Record links --------------------------------------------------------------

func (s *Server) recordLinks(r *web.Request, h handlers.CRUD, table, id string) *web.Response {
	caller, res := s.auth(r, h, LinksTable, access.View)
	if res != nil {
		return res
	}
	links, err := s.Core.RecordAttachments(r.Context(), caller, table, id, r.URL.Query().Get("collection_name"))
	if err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, links)
}

func (s *Server) link(r *web.Request, h handlers.CRUD, table, id string) *web.Response {
	caller, res := s.auth(r, h, LinksTable, access.Create)
	if res != nil {
		return res
	}
	in, err := readInput(r)
	if err != nil {
		return s.inputFailure(r, err)
	}
	p := problems{}
	collection := in.str(p, "collection_name", 0, false)
	var ids []string
	legacy := false
	if list, isList := in.vals["attachment_ids"].([]any); isList && len(list) > 0 {
		for i, v := range list {
			str, ok := v.(string)
			if !ok || str == "" {
				p.add("attachment_ids."+strconv.Itoa(i), "The attachment_ids."+strconv.Itoa(i)+" field is required.")
				continue
			}
			ids = append(ids, str)
		}
	} else if in.has("attachment_id") {
		legacy = true
		ids = []string{in.str(p, "attachment_id", 0, true)}
	} else if _, given := in.vals["attachment_ids"]; given && !isList {
		p.add("attachment_ids", "The attachment_ids field must be an array.")
	} else {
		p.add("attachment_id", "The attachment id field is required when attachment ids is not present.")
		p.add("attachment_ids", "The attachment ids field is required when attachment id is not present.")
	}
	if e := p.err(); e != nil {
		return s.fail(r, e)
	}
	out, err := s.Core.LinkToRecord(r.Context(), caller, table, id, collection, ids, legacy)
	if err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, out)
}

func (s *Server) unlink(r *web.Request, h handlers.CRUD, table, id, attachmentID string) *web.Response {
	caller, res := s.auth(r, h, LinksTable, access.Delete)
	if res != nil {
		return res
	}
	if err := s.Core.Unlink(r.Context(), caller, table, id, attachmentID, r.URL.Query().Get("collection_name")); err != nil {
		return s.fail(r, err)
	}
	return s.ok(r, map[string]any{"deleted": true})
}

// Serving files -------------------------------------------------------------

func gone(r *web.Request, message string) *web.Response {
	return envelope.Failure(r, envelope.NewError(http.StatusGone, envelope.GeneralError, message))
}

// file serves view, download and preview. A preview is open to anyone holding a
// valid signature, which is checked before any lookup; view and download need
// the caller to be allowed to read attachments.
func (s *Server) file(r *web.Request, h handlers.CRUD, id, kind string) *web.Response {
	ctx := r.Context()
	var caller crud.Caller
	if kind == "preview" {
		q := r.URL.Query()
		expires, _ := strconv.ParseInt(q.Get("expires"), 10, 64)
		tenant := q.Get("tenant")
		if !VerifyPreview(s.Core.Settings.AppKey, id, tenant, expires, s.Core.now(ctx).Unix(), q.Get("signature")) {
			return gone(r, "Invalid or expired preview URL")
		}
		caller = crud.Caller{TenantID: tenant}
	} else {
		var res *web.Response
		if caller, res = s.auth(r, h, Table, access.View); res != nil {
			return res
		}
	}
	row, err := s.Core.Find(ctx, caller, id)
	if err != nil {
		return s.fail(r, err)
	}
	if s.Core.Expired(ctx, row) {
		return gone(r, "Attachment has expired")
	}
	disk, path := str1(row, "disk"), str1(row, "path")
	if disk == "" || !safeRelativePath(path) {
		return s.fail(r, errFileMissing())
	}
	if _, serr := s.Core.Disk(disk).Stat(ctx, path); serr != nil {
		return s.fail(r, errFileMissing())
	}
	inline := kind != "download"
	if inline {
		if res := s.resized(r, row); res != nil {
			return res
		}
	}
	return s.serve(r, row, inline)
}

// serve streams the stored file with ranges and conditional requests, under
// headers that keep a stored document from running in the API's origin.
func (s *Server) serve(r *web.Request, row Row, inline bool) *web.Response {
	mime := str1(row, "mime_type")
	if mime == "" {
		mime = "application/octet-stream"
	}
	res := web.DiskFile(s.Core.Disk(str1(row, "disk")), str1(row, "path"))
	res.Header.Set("Content-Type", mime)
	return hardenFile(res, ContentDisposition(inline, mime, str1(row, "filename")))
}

// hardenFile sets the headers of a served file after the framework's own
// (which run last): a sandboxed `default-src 'none'` policy, nosniff, a
// Content-Disposition of ours, and no shared caching of private files.
func hardenFile(res *web.Response, disposition string) *web.Response {
	res.Header.Set("Content-Disposition", disposition)
	return res.Then(func(_ *web.Request, res *web.Response) error {
		res.Header.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		res.Header.Set("X-Content-Type-Options", "nosniff")
		res.Header.Set("Content-Disposition", disposition)
		res.Header.Set("Referrer-Policy", "no-referrer")
		if res.Header.Get("Cache-Control") == "" {
			res.Header.Set("Cache-Control", "private, no-store")
		}
		return nil
	})
}

func readParam(q interface{ Get(string) string }, key string) string {
	return strings.TrimSpace(q.Get(key))
}

func unprocessable(r *web.Request, message string) *web.Response {
	return envelope.Failure(r, envelope.NewError(http.StatusUnprocessableEntity, envelope.InvalidRequest, message))
}

// resized answers a read-time resize (`w`, `h`, `size_name`, `format`), or nil
// when the request asks for none or the file is not an image.
func (s *Server) resized(r *web.Request, row Row) *web.Response {
	set := s.Core.Settings
	q := r.URL.Query()
	if !set.ReadResizing || !strings.HasPrefix(str1(row, "mime_type"), "image/") {
		return nil
	}
	if !(q.Has("w") || q.Has("h") || q.Has("format") || q.Has("size_name")) {
		return nil
	}
	wRaw, hRaw := readParam(q, "w"), readParam(q, "h")
	fit := q.Get("fit")
	if fit == "" {
		fit = FitContain
	}
	format := q.Get("format")
	if name := q.Get("size_name"); name != "" {
		size, ok := set.ImageSizes[name]
		if !ok {
			return unprocessable(r, "Unknown size_name")
		}
		if size.Width > 0 {
			wRaw = strconv.Itoa(size.Width)
		}
		if size.Height > 0 {
			hRaw = strconv.Itoa(size.Height)
		}
		if size.Fit != "" {
			fit = size.Fit
		}
	}
	if fit != FitContain && fit != FitCrop {
		return unprocessable(r, "Invalid fit value")
	}
	dim := func(raw string) (int, *web.Response) {
		if raw == "" {
			return 0, nil
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < set.ReadResizeMin || n > set.ReadResizeMax {
			return 0, unprocessable(r, fmt.Sprintf("Dimension must be between %d and %d", set.ReadResizeMin, set.ReadResizeMax))
		}
		return n, nil
	}
	w, res := dim(wRaw)
	if res != nil {
		return res
	}
	hgt, res := dim(hRaw)
	if res != nil {
		return res
	}
	if w == 0 && hgt == 0 {
		return nil
	}
	if format == "" {
		format = "jpg"
	}
	allowed := false
	for _, f := range set.ReadResizeFormats {
		if f == format {
			allowed = true
		}
	}
	if !allowed {
		return unprocessable(r, "Invalid format value")
	}
	if format == "jpeg" {
		format = "jpg"
	}
	return s.resizedBytes(r, row, ResizeSpec{Width: w, Height: hgt, Fit: fit, Format: format})
}

func (s *Server) resizedBytes(r *web.Request, row Row, spec ResizeSpec) *web.Response {
	ctx := r.Context()
	set := s.Core.Settings
	cacheDisk, cachePath := "", ""
	if set.ReadResizeCache {
		sum := md5.Sum([]byte(fmt.Sprintf("%s|%d|%d|%s|%s|%s", str1(row, "id"), spec.Width, spec.Height, spec.Fit, spec.Format, str1(row, "updated_at"))))
		cacheDisk = set.ReadResizeCacheDisk
		cachePath = "attachments/resized/" + hex.EncodeToString(sum[:]) + "." + spec.Format
		if f, err := s.Core.Disk(cacheDisk).ReadStream(ctx, cachePath); err == nil {
			defer f.Close()
			fresh := f.LastModified.IsZero() || f.LastModified.After(s.Core.now(ctx).Add(-time.Duration(max(1, set.ReadResizeCacheTTL))*time.Minute))
			if fresh {
				if b, rerr := io.ReadAll(f); rerr == nil {
					return s.imageResponse(b, mimeOfFormat(spec.Format))
				}
			}
		}
	}
	f, err := s.Core.Disk(str1(row, "disk")).ReadStream(ctx, str1(row, "path"))
	if err != nil {
		return s.fail(r, errFileMissing())
	}
	defer f.Close()
	src, err := io.ReadAll(io.LimitReader(f, s.Core.Settings.MaxUploadBytes+1))
	if err != nil {
		return s.fail(r, errStorage(err))
	}
	out, err := s.Core.Resizer.Resize(ctx, src, spec)
	if err != nil {
		return s.fail(r, resizeError(err))
	}
	if cachePath != "" {
		if werr := s.Core.Disk(cacheDisk).WriteStream(ctx, cachePath, bytesReader(out.Bytes)); werr != nil {
			warn(ctx, "storing the resized image failed", werr)
		}
	}
	return s.imageResponse(out.Bytes, out.MIME)
}

func mimeOfFormat(f string) string {
	if f == "jpg" {
		return "image/jpeg"
	}
	return "image/" + f
}

func (s *Server) imageResponse(b []byte, mime string) *web.Response {
	res := web.Text(string(b))
	res.Header.Set("Content-Type", mime)
	if age := s.Core.Settings.ReadResizeMaxAge; age > 0 {
		res.Header.Set("Cache-Control", "public, max-age="+strconv.Itoa(age))
	}
	return hardenFile(res, ContentDisposition(true, mime, "image"))
}
