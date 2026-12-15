package attachments

import "github.com/sopheaksem9999/sp-api-go/schema"

// IsAttachmentTable reports whether name is one of the module's own tables.
func IsAttachmentTable(name string) bool {
	return name == Table || name == FoldersTable || name == LinksTable
}

// Tables are the built-in tables served over the CRUD routes when the module is
// on (PHP config/sp-attachments.php). `disk` and `path` are hidden: no response,
// event payload or include ever carries where a file is stored. Rows are made
// by the upload functions, so POST /sp_attachments is off (PHP canCreate:
// false). The keys follow the id type (PHP config/sp-attachments.php and its
// migration use record.id_type; the config comment that says "always uuid" is
// stale): UUIDs under SP_API_ID_TYPE=uuid, else integers. The link table always
// keeps an integer key.
func Tables(tenantColumn string, uuidKeys bool) []*schema.TableSchema {
	return TablesWith(tenantColumn, uuidKeys, false)
}

// TablesWith is Tables with softDeletes (SP_ATTACHMENTS_SOFT_DELETES): the
// attachment and folder tables then expect a host-owned `deleted_at` column,
// hide trashed rows from every read and soft-delete over CRUD. The link table
// has no trash column and stays off; a link to a trashed attachment is hidden
// because the attachment is.
func TablesWith(tenantColumn string, uuidKeys, softDeletes bool) []*schema.TableSchema {
	key := schema.IDInt
	if uuidKeys {
		key = schema.IDUUID
	}
	stamps := func(t *schema.TableSchema) *schema.TableSchema {
		t.Column("created_at", schema.TypeTemporal).Column("updated_at", schema.TypeTemporal)
		if tenantColumn != "" {
			// PHP's config does not declare the column, so the document leaves it out.
			t.Column(tenantColumn, schema.TypeText).Detail(tenantColumn, schema.ColumnInfo{Undocumented: true}).TenantColumn(tenantColumn)
		}
		return t
	}
	return []*schema.TableSchema{
		stamps(schema.NewTable(Table).IDType(key).PmsName(Table, "attachment").
			Column("folder_id", schema.TypeText).Column("title", schema.TypeText).Column("caption", schema.TypeText).
			Column("disk", schema.TypeText).Column("path", schema.TypeText).Column("filename", schema.TypeText).
			Column("mime_type", schema.TypeText).Column("size", schema.TypeNumber).Column("visibility", schema.TypeText).
			Column("temp_timeout", schema.TypeTemporal).
			Detail("size", schema.ColumnInfo{DBType: "integer"}). // documentation only (PHP integer)
			Hidden("disk", "path").Required("disk", "path", "filename", "mime_type", "size", "visibility").
			Default("visibility", "private").Searchable("title", "filename").
			Disable("create").SoftDeletes(softDeletes)),
		stamps(schema.NewTable(FoldersTable).IDType(key).PmsName("attachment").
			Column("name", schema.TypeText).Column("parent_id", schema.TypeText).Column("scope", schema.TypeText).
			Column("visibility", schema.TypeText).Column("owner_type", schema.TypeText).Column("owner_id", schema.TypeText).
			Column("metadata", schema.TypeJSON).
			Required("name", "scope", "visibility").Default("scope", "internal").Default("visibility", "private").
			Searchable("name").SoftDeletes(softDeletes)),
		// the link key is an integer (int32 in PHP's document) whatever the id type
		stamps(schema.NewTable(LinksTable).PmsName("attachment").
			Column("id", schema.TypeNumber).Detail("id", schema.ColumnInfo{DBType: "integer"}).
			Column("attachment_id", schema.TypeText).Column("record_id", schema.TypeText).
			Column("record_type", schema.TypeText).Column("collection_name", schema.TypeText).
			Required("attachment_id", "record_id", "record_type")),
	}
}
