package attachments

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/triggers"
)

// Folders -------------------------------------------------------------------

var folderFields = []string{"name", "parent_id", "scope", "visibility", "owner_type", "owner_id", "metadata"}

// FolderInput checks the body of a folder create or update (PHP validation:
// name required string max 255 on create, scope max 64, visibility in the four
// values, owner fields max 255, metadata an object). Absent keys stay absent.
func FolderInput(in map[string]any, create bool) (map[string]any, *Error) {
	problems := map[string][]string{}
	out := map[string]any{}
	strField := func(key string, max int, required bool) {
		v, present := in[key]
		if !present || v == nil {
			if required && (create || present) {
				problems[key] = append(problems[key], "The "+key+" field is required.")
			}
			if present {
				out[key] = nil
			}
			return
		}
		s, ok := v.(string)
		switch {
		case !ok:
			problems[key] = append(problems[key], "The "+key+" field must be a string.")
		case required && strings.TrimSpace(s) == "":
			problems[key] = append(problems[key], "The "+key+" field is required.")
		case max > 0 && len([]rune(s)) > max:
			problems[key] = append(problems[key], "The "+key+" field must not be greater than "+itoa(int64(max))+" characters.")
		default:
			out[key] = s
		}
	}
	strField("name", 255, true)
	strField("parent_id", 0, false)
	strField("scope", 64, false)
	strField("owner_type", 255, false)
	strField("owner_id", 255, false)
	if v, ok := in["visibility"]; ok && v != nil {
		if s, isStr := v.(string); isStr && ValidVisibility(s) {
			out["visibility"] = s
		} else {
			problems["visibility"] = append(problems["visibility"], "The selected visibility is invalid.")
		}
	} else if ok {
		out["visibility"] = nil
	}
	if v, ok := in["metadata"]; ok {
		if v == nil {
			out["metadata"] = nil
		} else if _, isMap := v.(map[string]any); isMap {
			out["metadata"] = v
		} else if _, isList := v.([]any); isList {
			out["metadata"] = v
		} else {
			problems["metadata"] = append(problems["metadata"], "The metadata field must be an array.")
		}
	}
	if len(problems) > 0 {
		e := errInvalid("Validation failed")
		e.Fields = problems
		return nil, e
	}
	return out, nil
}

func parentMissing() *Error {
	return newError(KindFolder, http.StatusUnprocessableEntity, "Parent folder not found")
}

// ListFolders is GET folders: the folder table's own list, filters included.
func (c *Core) ListFolders(ctx context.Context, caller crud.Caller, values url.Values) (*crud.ListResult, error) {
	return c.Records.List(ctx, c.table(FoldersTable), caller, values)
}

// CreateFolder is POST folders; in is the validated input (FolderInput).
func (c *Core) CreateFolder(ctx context.Context, caller crud.Caller, in map[string]any) (map[string]any, error) {
	if p, _ := in["parent_id"].(string); p != "" && c.Settings.ValidateFolder {
		if err := c.CheckFolder(ctx, caller, p); err != nil {
			return nil, parentMissing()
		}
	}
	payload := map[string]any{"scope": "internal", "visibility": "private"}
	for _, k := range folderFields {
		if v, ok := in[k]; ok && v != nil {
			payload[k] = v
		}
	}
	return c.Records.Create(ctx, c.table(FoldersTable), caller, payload)
}

// UpdateFolder is PUT/PATCH folders/{id}.
func (c *Core) UpdateFolder(ctx context.Context, caller crud.Caller, id string, in map[string]any) (map[string]any, error) {
	if p, _ := in["parent_id"].(string); p != "" && c.Settings.ValidateFolder {
		if err := c.CheckFolder(ctx, caller, p); err != nil {
			return nil, parentMissing()
		}
	}
	payload := map[string]any{}
	for _, k := range folderFields {
		if v, ok := in[k]; ok {
			payload[k] = v
		}
	}
	return c.Records.Update(ctx, c.table(FoldersTable), caller, id, payload, "")
}

// DeleteFolder is DELETE folders/{id}. With the `restrict` strategy a folder
// that still holds folders or attachments is KindInvalid with 409.
func (c *Core) DeleteFolder(ctx context.Context, caller crud.Caller, id string) error {
	if c.Settings.FolderDeleteStrict {
		kids, err := c.rows(ctx, caller, FoldersTable, crud.RowsQuery{Equal: map[string]any{"parent_id": id}, Limit: 1})
		if err != nil {
			return err
		}
		files, err := c.rows(ctx, caller, Table, crud.RowsQuery{Equal: map[string]any{"folder_id": id}, Limit: 1})
		if err != nil {
			return err
		}
		if len(kids) > 0 || len(files) > 0 {
			return newError(KindInvalid, http.StatusConflict, "Folder is not empty")
		}
	}
	_, err := c.Records.Delete(ctx, c.table(FoldersTable), caller, id)
	return err
}

// Record links --------------------------------------------------------------

// RecordAttachments lists the links of a record, each with its attachment (as
// Present shows it).
func (c *Core) RecordAttachments(ctx context.Context, caller crud.Caller, table, recordID, collection string) ([]map[string]any, error) {
	if err := c.CheckTarget(ctx, caller, "read", Target{Table: table, RecordID: recordID}); err != nil {
		return nil, err
	}
	eq := map[string]any{"record_type": table, "record_id": recordID}
	if collection != "" {
		eq["collection_name"] = collection
	}
	links, err := c.rows(ctx, caller, LinksTable, crud.RowsQuery{Equal: eq})
	if err != nil || len(links) == 0 {
		return []map[string]any{}, err
	}
	ids := make([]any, 0, len(links))
	for _, l := range links {
		ids = append(ids, str1(l, "attachment_id"))
	}
	atts, err := c.rows(ctx, caller, Table, crud.RowsQuery{In: map[string][]any{"id": ids}})
	if err != nil {
		return nil, err
	}
	byID := map[string]map[string]any{}
	for _, a := range atts {
		byID[str1(a, "id")] = c.Present(ctx, a)
	}
	hideTrashed := c.table(Table).HasSoftDeletes()
	out := make([]map[string]any, 0, len(links))
	for _, l := range links {
		l = Row(crud.Present(c.table(LinksTable), l))
		if a, ok := byID[str1(l, "attachment_id")]; ok {
			l["attachment"] = a
		} else if hideTrashed {
			// the link has no trash column; it is hidden with its attachment
			continue
		} else {
			l["attachment"] = nil
		}
		out = append(out, l)
	}
	return out, nil
}

func (c *Core) exists(ctx context.Context, caller crud.Caller, id string) (bool, error) {
	if !c.ValidID(id) {
		return false, nil
	}
	rows, err := c.rows(ctx, caller, Table, crud.RowsQuery{Equal: map[string]any{"id": strings.ToLower(id)}, Limit: 1})
	return len(rows) > 0, err
}

// linkOne links idempotently; nil when the attachment does not exist.
func (c *Core) linkOne(ctx context.Context, caller crud.Caller, id, table, recordID, collection string) (map[string]any, error) {
	ok, err := c.exists(ctx, caller, id)
	if err != nil || !ok {
		return nil, err
	}
	existing, err := c.rows(ctx, caller, LinksTable, crud.RowsQuery{Equal: map[string]any{
		"attachment_id": id, "record_type": table, "record_id": recordID, "collection_name": collection,
	}, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(existing) > 0 {
		return crud.Present(c.table(LinksTable), existing[0]), nil
	}
	return c.Records.Create(ctx, c.table(LinksTable), caller, map[string]any{
		"attachment_id": id, "record_id": recordID, "record_type": table, "collection_name": collection,
	})
}

// LinkToRecord links attachments to a record (PHP `linkToRecord`). ids is the
// `attachment_ids` list (every id is checked first, so a bad one never leaves a
// partial batch); with legacy the single `attachment_id` form answers one link.
// The result is the link (legacy) or the list of links.
func (c *Core) LinkToRecord(ctx context.Context, caller crud.Caller, table, recordID, collection string, ids []string, legacy bool) (any, error) {
	if collection == "" {
		collection = "default"
	}
	if err := c.CheckTarget(ctx, caller, "link", Target{Table: table, RecordID: recordID}); err != nil {
		return nil, err
	}
	if legacy {
		link, err := c.linkOne(ctx, caller, ids[0], table, recordID, collection)
		if err != nil {
			return nil, err
		}
		if link == nil {
			return nil, errNotFound()
		}
		return link, nil
	}
	var unique []string
	for _, id := range ids {
		if !slices.Contains(unique, id) {
			unique = append(unique, id)
		}
	}
	for _, id := range unique {
		ok, err := c.exists(ctx, caller, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			e := errNotFound()
			e.Fields = map[string][]string{"attachment_id": {id}}
			return nil, e
		}
	}
	links := make([]map[string]any, 0, len(unique))
	for _, id := range unique {
		link, err := c.linkOne(ctx, caller, id, table, recordID, collection)
		if err != nil {
			return nil, err
		}
		links = append(links, link)
	}
	return links, nil
}

// Unlink removes the links of an attachment from a record (PHP
// `unlinkFromRecord`). The attachment itself stays.
func (c *Core) Unlink(ctx context.Context, caller crud.Caller, table, recordID, attachmentID, collection string) error {
	if err := c.CheckTarget(ctx, caller, "unlink", Target{Table: table, RecordID: recordID}); err != nil {
		return err
	}
	eq := map[string]any{"attachment_id": attachmentID, "record_type": table, "record_id": recordID}
	if collection != "" {
		eq["collection_name"] = collection
	}
	links, err := c.rows(ctx, caller, LinksTable, crud.RowsQuery{Equal: eq})
	if err != nil {
		return err
	}
	if len(links) == 0 {
		return bare(KindNotFound, http.StatusNotFound, "Link not found")
	}
	for _, l := range links {
		if _, err := c.Records.Delete(ctx, c.table(LinksTable), caller, str1(l, "id")); err != nil {
			return err
		}
	}
	return nil
}

// Trigger ------------------------------------------------------------------

// Trigger is PHP AttachmentTrigger: deleting an attachment row removes its
// file, once the delete commits.
type Trigger struct {
	triggers.Base
	Core *Core
}

// BeforeDelete implements triggers.RecordTrigger.
func (t Trigger) BeforeDelete(ctx context.Context, tc triggers.TriggerContext) error {
	id, _ := tc.Current["id"].(string)
	if id == "" {
		return nil
	}
	// A trashed row keeps its file so it can be restored; only a permanent
	// delete removes it.
	if !tc.Force && t.Core.table(Table).HasSoftDeletes() {
		return nil
	}
	row, err := t.Core.find(ctx, crud.Caller{TenantID: tc.TenantID}, id, true)
	if err != nil {
		var e *Error
		var env *envelope.Error
		if errors.As(err, &e) || errors.As(err, &env) {
			return nil // already gone
		}
		return err
	}
	t.Core.RemoveAfterCommit(ctx, row)
	return nil
}
