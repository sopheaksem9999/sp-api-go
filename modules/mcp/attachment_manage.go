package mcp

import (
	"context"

	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
)

// The folder, move and delete tools. Unlike the six file tools they name what is
// missing in a refusal.

func forbidden(missing string) error { return rpcErr(errForbidden.Code, "Forbidden: missing "+missing) }

// require runs the REST decision for action on a table of the module.
func (a *attCall) require(table string, action access.Action) error {
	t, found := a.s.Records.Tables().Get(table)
	if !found {
		return rpcErr(errForbidden.Code, "Forbidden")
	}
	err := a.s.decide(a.ctx, t, action)
	if err == errForbidden {
		verb := string(action)
		if action == access.View {
			verb = "view"
		}
		return forbidden("permission " + verb + ":attachment")
	}
	return err
}

// ownedCaller is the caller with the own-records scope of sp_attachments.
func (a *attCall) ownedCaller(ctx context.Context) error {
	caller, err := a.s.crudCaller(ctx, a.c, a.table)
	if err != nil {
		return err
	}
	a.caller = caller
	return nil
}

func folderMeta(row attachments.Row) map[string]any {
	var parent any
	if p := str(row["parent_id"]); p != "" {
		parent = p
	}
	return map[string]any{
		"id": str(row["id"]), "name": str(row["name"]), "parent_id": parent,
		"visibility": str(row["visibility"]), "created_at": attachments.ISOTime(row, "created_at"),
	}
}

func (a *attCall) folderList() (*toolResult, error) {
	if err := a.only("name", "parent_id", "limit", "cursor"); err != nil {
		return nil, err
	}
	var f attachments.FolderFilter
	var err error
	if f.Name, err = a.optionalString("name"); err != nil {
		return nil, err
	}
	if f.ParentID, err = a.optionalString("parent_id"); err != nil {
		return nil, err
	}
	if f.Cursor, err = a.optionalString("cursor"); err != nil {
		return nil, err
	}
	f.Limit = 25
	if v, has := a.args["limit"]; has && v != nil {
		n, isInt := integer(v)
		if !isInt || n < 1 || n > 100 {
			return nil, invalid("limit must be an integer from 1 to 100")
		}
		f.Limit = int(n)
	}
	if err := a.require(attachments.FoldersTable, access.View); err != nil {
		return nil, err
	}
	rows, next, lerr := a.s.Files.Folders(a.ctx, a.caller, f)
	if lerr != nil {
		return a.fail(lerr, false)
	}
	data := make([]any, 0, len(rows))
	for _, r := range rows {
		data = append(data, folderMeta(r))
	}
	var cursor any
	if next != "" {
		cursor = next
	}
	return ok(map[string]any{"data": data, "next_cursor": cursor})
}

func (a *attCall) folderCreate() (*toolResult, error) {
	if err := a.only("name", "parent_id"); err != nil {
		return nil, err
	}
	name, err := a.optionalString("name")
	if err != nil {
		return nil, err
	}
	if name == "" {
		return nil, invalid("name is required")
	}
	parent, err := a.optionalString("parent_id")
	if err != nil {
		return nil, err
	}
	if err := a.require(attachments.FoldersTable, access.Create); err != nil {
		return nil, err
	}
	in := map[string]any{"name": name}
	if parent != "" {
		row, ferr := a.s.Files.Folder(a.ctx, a.caller, parent)
		if ferr != nil {
			return errResult("Parent folder not found"), nil
		}
		in["parent_id"] = str(row["id"])
	}
	row, cerr := a.s.Files.CreateFolder(a.ctx, a.caller, in)
	if cerr != nil {
		return a.fail(cerr, true)
	}
	return ok(folderMeta(row))
}

// change checks the permission and finds the file a move or delete is about.
func (a *attCall) change(id string, action access.Action) (*toolResult, error) {
	if err := a.require(attachments.Table, action); err != nil {
		return nil, err
	}
	if !a.canView() {
		return errResult("Attachment not found"), nil
	}
	if err := a.ownedCaller(a.ctx); err != nil {
		return nil, err
	}
	if _, ferr := a.s.Files.FindOwned(a.ctx, a.caller, id); ferr != nil {
		return a.fail(ferr, false)
	}
	return nil, nil
}

func (a *attCall) move() (*toolResult, error) {
	if err := a.only("id", "folder_id"); err != nil {
		return nil, err
	}
	id, err := a.uuid("id")
	if err != nil {
		return nil, err
	}
	// An omitted folder_id must never read as "the root".
	v, has := a.args["folder_id"]
	folder, isString := v.(string)
	if !has || (v != nil && (!isString || folder == "" || len(folder) > 255)) {
		return nil, invalid("folder_id is required: a folder id, or null for the root")
	}
	if res, err := a.change(id, access.Update); res != nil || err != nil {
		return res, err
	}
	if merr := a.s.Files.Move(a.ctx, a.caller, id, folder); merr != nil {
		return a.fail(merr, true)
	}
	row, ferr := a.s.Files.Find(a.ctx, a.caller, id)
	if ferr != nil {
		return a.fail(ferr, false)
	}
	return ok(a.meta(row))
}

func (a *attCall) remove() (*toolResult, error) {
	if err := a.only("id"); err != nil {
		return nil, err
	}
	id, err := a.uuid("id")
	if err != nil {
		return nil, err
	}
	if res, err := a.change(id, access.Delete); res != nil || err != nil {
		return res, err
	}
	may, lerr := a.s.Files.MayUnlink(a.ctx, a.caller, id)
	if lerr != nil {
		return a.fail(lerr, true)
	}
	if !may {
		return nil, rpcErr(errForbidden.Code, "Forbidden: no unlink access to a linked record")
	}
	if derr := a.s.Files.Remove(a.ctx, a.caller, id); derr != nil {
		return a.fail(derr, true)
	}
	return ok(map[string]any{"id": id, "deleted": true})
}
