package mcp_test

import (
	"context"
	"slices"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/storage"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/internal/testapp"
	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

const (
	mineID   = "11111111-1111-4111-8111-111111111111"
	theirsID = "22222222-2222-4222-8222-222222222222"
)

func manageApp(t *testing.T, env, perms []string, softDeletes bool) *laraveltest.Client {
	t.Helper()
	vars := map[string]string{"SP_MCP_ATTACHMENTS": "true", "APP_KEY": vectorKey, "SP_API_ID_TYPE": "uuid"}
	for i := 0; i+1 < len(env); i += 2 {
		vars[env[i]] = env[i+1]
	}
	if softDeletes {
		vars["SP_ATTACHMENTS_SOFT_DELETES"] = "true"
	}
	c := newAppWith(t, vars, map[string][]string{"1": perms}, laraveltest.FakeDisk("local", "public"))
	testapp.CreateAttachmentTables(t, c, false)
	ctx := c.Context()
	for id, owner := range map[string]string{mineID: "1", theirsID: "2"} {
		if err := storage.Use("local").Put(ctx, id, []byte("x")); err != nil {
			t.Fatal(err)
		}
		if err := db.Table("sp_attachments").Insert(ctx, map[string]any{"id": id, "disk": "local", "path": id, "filename": "a.txt", "mime_type": "text/plain", "size": 1, "visibility": "private"}); err != nil {
			t.Fatal(err)
		}
		if err := db.Table("sp_attachment_links").Insert(ctx, map[string]any{"attachment_id": id, "record_type": "orders", "record_id": owner}); err != nil {
			t.Fatal(err)
		}
	}
	return as(c, "1")
}

func countWhere(t *testing.T, c *laraveltest.Client, table, column, value string) int {
	t.Helper()
	n, err := db.Table(table).Where(column, "=", value).Count(c.Context())
	if err != nil {
		t.Fatal(err)
	}
	return int(n)
}

var manageAll = []string{"view:attachment", "create:attachment", "update:attachment", "delete:attachment"}

func TestAttachmentDeleteTrashesWithSoftDeletesAndKeepsFileAndLinks(t *testing.T) {
	c := manageApp(t, nil, manageAll, true)
	structured(t, call(t, c, "attachment_delete", map[string]any{"id": mineID}))
	if countWhere(t, c, "sp_attachments", "id", mineID) != 1 || countWhere(t, c, "sp_attachment_links", "attachment_id", mineID) != 1 {
		t.Fatal("a trashed file keeps its row and link")
	}
	if found, err := storage.Use("local").Exists(c.Context(), mineID); err != nil || !found {
		t.Fatalf("file gone: %v", err)
	}
	if got := isErrorText(t, call(t, c, "attachment_delete", map[string]any{"id": mineID})); got != "Attachment not found" {
		t.Fatal(got)
	}
}

func TestAttachmentDeleteRemovesTheLinks(t *testing.T) {
	c := manageApp(t, nil, manageAll, false)
	structured(t, call(t, c, "attachment_delete", map[string]any{"id": mineID}))
	if countWhere(t, c, "sp_attachments", "id", mineID) != 0 || countWhere(t, c, "sp_attachment_links", "attachment_id", mineID) != 0 {
		t.Fatal("row and links must be gone")
	}
}

func TestAttachmentMoveAndDeleteStayInTheCallersOwnRecords(t *testing.T) {
	c := manageApp(t, nil, append([]string{"viewOwn:attachment"}, manageAll...), false)
	table, _ := spapi.From(c.Context()).Tables().Get(attachments.Table)
	table.Column("created_by", schema.TypeText)
	ctx := c.Context()
	if _, err := db.From(ctx).Exec(ctx, "alter table sp_attachments add column created_by varchar(255)"); err != nil {
		t.Fatal(err)
	}
	for id, owner := range map[string]string{mineID: "1", theirsID: "2"} {
		if _, err := db.Table("sp_attachments").Where("id", "=", id).Update(ctx, map[string]any{"created_by": owner}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{"attachment_delete", "attachment_move"} {
		args := map[string]any{"id": theirsID}
		if tool == "attachment_move" {
			args["folder_id"] = nil
		}
		if got := isErrorText(t, call(t, c, tool, args)); got != "Attachment not found" {
			t.Fatalf("%s: %s", tool, got)
		}
	}
	structured(t, call(t, c, "attachment_delete", map[string]any{"id": mineID}))
	if countWhere(t, c, "sp_attachments", "id", theirsID) != 1 {
		t.Fatal("another user's file must stay")
	}
}

// Another upload of the same name lands while this one is storing: it must survive, or two
// uploads can delete each other and leave nothing.
func TestAttachmentFolderReplaceKeepsACopyStoredMeanwhile(t *testing.T) {
	const folder, rival = "70000000-0000-4000-8000-000000000001", "33333333-3333-4333-8333-333333333333"
	c := manageApp(t, nil, manageAll, false)
	ctx := c.Context()
	if err := db.Table("sp_attachment_folders").Insert(ctx, map[string]any{"id": folder, "name": "Spec", "scope": "internal", "visibility": "private"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.From(ctx).Exec(ctx, "delete from sp_attachment_links"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Table("sp_attachments").Where("id", "=", mineID).Update(ctx, map[string]any{"folder_id": folder}); err != nil {
		t.Fatal(err)
	}
	insert := `insert into sp_attachments (id, folder_id, disk, path, filename, mime_type, size, visibility)
		values ('` + rival + `', new.folder_id, 'local', 'rival', new.filename, 'text/plain', 1, 'private');`
	trigger := []string{`create trigger rival after insert on sp_attachments begin ` + insert + ` end`}
	if db.From(ctx).Dialect() == db.Postgres {
		// The rival's own insert fires the trigger again, hence the depth check.
		trigger = []string{
			`create or replace function rival_upload() returns trigger language plpgsql as $$
				begin if pg_trigger_depth() = 1 then ` + insert + ` end if; return new; end $$`,
			`create trigger rival after insert on sp_attachments for each row execute function rival_upload()`,
		}
	}
	for _, statement := range trigger {
		if _, err := db.From(ctx).Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	structured(t, call(t, c, "attachment_upload", map[string]any{"file_name": "a.txt", "content_base64": "aGVsbG8=", "folder_id": folder, "replace_old": true}))
	if countWhere(t, c, "sp_attachments", "id", mineID) != 0 {
		t.Fatal("the older copy must be replaced")
	}
	if countWhere(t, c, "sp_attachments", "id", rival) != 1 {
		t.Fatal("a copy stored meanwhile must stay")
	}
}

func TestAttachmentDeleteNeedsUnlinkAccessToEveryLinkedRecord(t *testing.T) {
	var asked []string
	locked := true
	recordAccess = func(_ context.Context, a attachments.RecordAccess) bool {
		asked = append(asked, a.Action+" "+a.Table+"/"+a.RecordID)
		return !locked || a.RecordID != "locked"
	}
	t.Cleanup(func() { recordAccess = nil })
	c := manageApp(t, nil, manageAll, false)
	if err := db.Table("sp_attachment_links").Insert(c.Context(), map[string]any{"attachment_id": mineID, "record_type": "orders", "record_id": "locked"}); err != nil {
		t.Fatal(err)
	}
	res := call(t, c, "attachment_delete", map[string]any{"id": mineID})
	if res.Error == nil || res.Error.Message != "Forbidden: no unlink access to a linked record" {
		t.Fatalf("want a refusal, got %+v", res)
	}
	if !slices.Contains(asked, "unlink orders/locked") {
		t.Fatal(asked)
	}
	if countWhere(t, c, "sp_attachments", "id", mineID) != 1 || countWhere(t, c, "sp_attachment_links", "attachment_id", mineID) != 2 {
		t.Fatal("a refused delete changes nothing")
	}
	locked = false
	structured(t, call(t, c, "attachment_delete", map[string]any{"id": mineID}))
}
