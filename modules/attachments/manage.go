package attachments

import (
	"context"
	"fmt"
	"strings"

	"github.com/sopheaksem9999/sp-api-go/crud"
)

// Folder returns the folder with id within the caller's tenant. It is checked
// whatever the folder validation setting; a missing, malformed, trashed or
// foreign id is KindFolder.
func (c *Core) Folder(ctx context.Context, caller crud.Caller, id string) (Row, error) {
	if c.ValidID(id) {
		rows, err := c.rows(ctx, caller, FoldersTable, crud.RowsQuery{Equal: map[string]any{"id": strings.ToLower(id)}, Limit: 1})
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			return rows[0], nil
		}
	}
	return nil, newError(KindFolder, 422, "Folder not found")
}

// FolderFilter selects folders for Folders; empty fields do not filter.
type FolderFilter struct {
	Name, ParentID, Cursor string
	Limit                  int // at least 1
}

// Folders returns folders in ascending id order, paged as List is.
func (c *Core) Folders(ctx context.Context, caller crud.Caller, f FolderFilter) (rows []Row, next string, err error) {
	q := crud.RowsQuery{Equal: map[string]any{}, AfterKey: f.Cursor, Limit: f.Limit + 1}
	if f.Name != "" {
		q.Equal["name"] = f.Name
	}
	if f.ParentID != "" {
		q.Equal["parent_id"] = f.ParentID
	}
	got, err := c.rows(ctx, caller, FoldersTable, q)
	if err != nil {
		return nil, "", err
	}
	if len(got) > f.Limit {
		got = got[:f.Limit]
		next = str1(got[len(got)-1], "id")
	}
	return got, next, nil
}

// FindOwned is Find for a change: under own-records scoping (caller.Own) another
// user's attachment is not found.
func (c *Core) FindOwned(ctx context.Context, caller crud.Caller, id string) (Row, error) {
	row, err := c.Find(ctx, caller, id)
	if err != nil {
		return nil, err
	}
	if !owns(c, caller, row) {
		return nil, errNotFound()
	}
	return row, nil
}

func owns(c *Core, caller crud.Caller, row Row) bool {
	own := caller.Own
	if own == nil || own.Table != Table || own.Column == "" || !c.table(Table).HasColumn(own.Column) {
		return true
	}
	return fmt.Sprint(row[own.Column]) == own.Owner
}

// Move puts an attachment in a folder, or at the root when folderID is "".
func (c *Core) Move(ctx context.Context, caller crud.Caller, id, folderID string) error {
	var folder any
	if folderID != "" {
		row, err := c.Folder(ctx, caller, folderID)
		if err != nil {
			return err
		}
		folder = str1(row, "id")
	}
	_, err := c.Records.Update(ctx, c.table(Table), caller, id, map[string]any{"folder_id": folder}, "")
	return err
}

// MayUnlink reports whether the host's record authorizer lets the caller unlink
// the file from every record it is linked to, which deleting it does.
func (c *Core) MayUnlink(ctx context.Context, caller crud.Caller, id string) (bool, error) {
	links, err := c.rows(ctx, caller, LinksTable, crud.RowsQuery{Equal: map[string]any{"attachment_id": id}})
	if err != nil {
		return false, err
	}
	for _, l := range links {
		if !c.TargetAuthorized(ctx, caller, "unlink", str1(l, "record_type"), str1(l, "record_id")) {
			return false, nil
		}
	}
	return true, nil
}

// Remove deletes an attachment as DELETE does: trashed with soft deletes on,
// keeping the file and links for a restore; otherwise the row, the file and the
// links go for good.
func (c *Core) Remove(ctx context.Context, caller crud.Caller, id string) error {
	if _, err := c.Records.Delete(ctx, c.table(Table), caller, id); err != nil {
		return err
	}
	if c.table(Table).HasSoftDeletes() {
		return nil
	}
	links, err := c.rows(ctx, caller, LinksTable, crud.RowsQuery{Equal: map[string]any{"attachment_id": id}})
	if err != nil {
		return err
	}
	for _, l := range links {
		if _, err := c.Records.Delete(ctx, c.table(LinksTable), caller, str1(l, "id")); err != nil {
			return err
		}
	}
	return nil
}

// FolderFiles lists the attachments of a folder, for RemoveFolderCopies to be
// called with after an upload.
func (c *Core) FolderFiles(ctx context.Context, caller crud.Caller, folderID string) ([]Row, error) {
	return c.rows(ctx, caller, Table, crud.RowsQuery{Equal: map[string]any{"folder_id": folderID}})
}

// RemoveFolderCopies is replace_old for a folder upload: of the files listed
// before kept was stored, it deletes those with exactly its file name. A file
// linked to a record belongs to that record and stays, as does one outside the
// caller's own-records scope. kept is stored by now, so a failure is logged and
// left.
func (c *Core) RemoveFolderCopies(ctx context.Context, caller crud.Caller, kept Row, before []Row) {
	keptID, name := str1(kept, "id"), str1(kept, "filename")
	for _, row := range before {
		id := str1(row, "id")
		if id == keptID || str1(row, "filename") != name || !owns(c, caller, row) {
			continue
		}
		links, err := c.rows(ctx, caller, LinksTable, crud.RowsQuery{Equal: map[string]any{"attachment_id": id}, Limit: 1})
		if err == nil && len(links) == 0 {
			err = c.Remove(ctx, caller, id)
		}
		if err != nil {
			warn(ctx, "sp-api: attachment replace failed", err)
		}
	}
}
