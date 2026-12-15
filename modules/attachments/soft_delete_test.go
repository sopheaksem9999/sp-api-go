package attachments_test

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
)

var softDeletes = map[string]string{"SP_ATTACHMENTS_SOFT_DELETES": "true"}

func TestTrashedAttachmentIsHiddenEverywhereAndRestorable(t *testing.T) {
	env := map[string]string{"SP_ATTACHMENTS_SOFT_DELETES": "true", "SP_ATTACHMENTS_PREVIEW_URL_ENABLED": "true"}
	c := newApp(t, env)
	d := mustUpload(t, c, "a.png", png10, url.Values{"record_type": {"customers"}, "record_id": {"1"}, "collection_name": {"avatars"}})
	id := d["id"].(string)
	_, path := storedPath(t, c, id)
	preview, _ := d["preview_url"].(string)
	u, _ := url.Parse(preview)
	previewPath := u.Path + "?" + u.RawQuery

	c.WithHeader("Accept", "application/json").Delete("/api/v1/sp_attachments/" + id).AssertStatus(200)

	// the row is kept, trashed, and so is the file
	c.AssertDatabaseCount("sp_attachments", 1)
	c.Disk("local").AssertExists(path)
	for _, p := range []string{base + id + "/view", base + id + "/download"} {
		c.WithHeader("Accept", "application/json").Get(p).AssertStatus(404)
	}
	guest(c).Get(previewPath).AssertStatus(404)
	if _, err := core(c).Find(c.Context(), crud.Caller{ActorID: "1"}, id); err == nil {
		t.Error("Core.Find returns a trashed attachment")
	}
	list := c.WithHeader("Accept", "application/json").Get("/api/v1/sp_attachments")
	if strings.Contains(list.Body, id) {
		t.Errorf("list shows the trashed row: %s", list.Body)
	}
	page, _, err := core(c).List(c.Context(), crud.Caller{ActorID: "1"}, attachments.ListFilter{RecordType: "customers", RecordID: "1"})
	if err != nil || len(page) != 0 {
		t.Errorf("record filter = %v, %v", page, err)
	}
	links := c.WithHeader("Accept", "application/json").Get(base + "record/customers/1")
	links.AssertStatus(200)
	var out struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal([]byte(links.Body), &out)
	if len(out.Data) != 0 {
		t.Errorf("record links show a trashed attachment: %s", links.Body)
	}
	// it cannot be linked either
	c.PostJSON(base+"record/customers/1", map[string]any{"attachment_ids": []string{id}}).AssertStatus(404)

	// restore brings it back with its file
	c.PostJSON("/api/v1/sp_attachments/"+id+"/restore", map[string]any{}).AssertStatus(200)
	c.Get(base + id + "/view").AssertStatus(200)
	c.Get(base + id + "/download").AssertStatus(200)
	if res := guest(c).Get(previewPath); res.Status != 200 {
		t.Errorf("preview after restore = %d", res.Status)
	}
	links = c.WithHeader("Accept", "application/json").Get(base + "record/customers/1")
	_ = json.Unmarshal([]byte(links.Body), &out)
	if len(out.Data) != 1 {
		t.Errorf("restored link is missing: %s", links.Body)
	}

	// a permanent delete removes the file
	c.WithHeader("Accept", "application/json").Delete("/api/v1/sp_attachments/" + id).AssertStatus(200)
	c.Disk("local").AssertExists(path)
	c.WithHeader("Accept", "application/json").Delete("/api/v1/sp_attachments/" + id + "/force").AssertStatus(200)
	c.AssertDatabaseEmpty("sp_attachments")
	c.Disk("local").AssertMissing(path)
}

func TestTrashedFolderIsHiddenFromListAndItem(t *testing.T) {
	c := newApp(t, softDeletes)
	f := decode(t, c.PostJSON(base+"folders", map[string]any{"name": "Docs"})).Data
	keep := decode(t, c.PostJSON(base+"folders", map[string]any{"name": "Keep"})).Data
	id := f["id"].(string)
	api := c.WithHeader("Accept", "application/json")
	api.Get("/api/v1/sp_attachment_folders/" + id).AssertStatus(200)

	c.DeleteJSON(base+"folders/"+id, nil).AssertStatus(200)
	c.AssertDatabaseCount("sp_attachment_folders", 2)
	list := api.Get(base + "folders")
	if strings.Contains(list.Body, id) || !strings.Contains(list.Body, keep["id"].(string)) {
		t.Errorf("folder list = %s", list.Body)
	}
	api.Get("/api/v1/sp_attachment_folders/" + id).AssertStatus(404)
	if res := api.Get("/api/v1/sp_attachment_folders"); strings.Contains(res.Body, id) {
		t.Errorf("generic list shows the trashed folder: %s", res.Body)
	}
}

func TestTrashedAttachmentStaysHiddenAcrossTenants(t *testing.T) {
	c := newApp(t, map[string]string{"SP_ATTACHMENTS_SOFT_DELETES": "true", "SP_ENABLE_TENANT_ID": "true"})
	a, b := c.WithHeader("X-Tenant-ID", "A"), c.WithHeader("X-Tenant-ID", "B")
	d := mustUpload(t, a, "a.png", png10, nil)
	id := d["id"].(string)
	a.Get(base + id + "/view").AssertStatus(200)
	b.Get(base + id + "/view").AssertStatus(404)
	a.WithHeader("Accept", "application/json").Delete("/api/v1/sp_attachments/" + id).AssertStatus(200)
	a.Get(base + id + "/view").AssertStatus(404)
	b.Get(base + id + "/view").AssertStatus(404)
}

func TestCleanTempPurgesExpiredRowsWithoutATombstone(t *testing.T) {
	c := newApp(t, softDeletes)
	d := mustUpload(t, c, "t.png", png10, url.Values{"as_temp": {"true"}, "record_type": {"customers"}, "record_id": {"1"}, "temp_timeout_minutes": {"30"}})
	trashed := mustUpload(t, c, "u.png", png10, url.Values{"as_temp": {"true"}, "temp_timeout_minutes": {"30"}})
	keep := mustUpload(t, c, "keep.png", png10, nil)
	_, path := storedPath(t, c, d["id"].(string))
	c.WithHeader("Accept", "application/json").Delete("/api/v1/sp_attachments/" + trashed["id"].(string)).AssertStatus(200)

	c.Travel(31 * time.Minute)
	rep, err := core(c).CleanTemp(c.Context(), attachments.CleanOptions{})
	if err != nil || rep.Found != 2 || rep.Deleted != 2 || rep.Failed != 0 {
		t.Fatalf("clean = %+v, %v", rep, err)
	}
	c.Disk("local").AssertMissing(path)
	c.AssertDatabaseCount("sp_attachments", 1) // no tombstones
	c.AssertDatabaseHas("sp_attachments", db.Values{"id": keep["id"]})
	c.AssertDatabaseCount("sp_attachment_links", 0)
}

func TestReplaceOldPurgesTheReplacedRowWithSoftDeletesOn(t *testing.T) {
	c := newApp(t, softDeletes)
	first := mustUpload(t, c, "a.png", png10, url.Values{"record_type": {"customers"}, "record_id": {"1"}, "collection_name": {"avatars"}})
	_, path := storedPath(t, c, first["id"].(string))
	mustUpload(t, c, "b.png", png10, url.Values{"record_type": {"customers"}, "record_id": {"1"}, "collection_name": {"avatars"}, "replace_old": {"true"}})
	c.AssertDatabaseCount("sp_attachments", 1)
	c.Disk("local").AssertMissing(path)
}
