package attachments

import "github.com/sopheaksem9999/sp-api-go/modules/rpc"

// DocFunction is a function of sp_attachments as the OpenAPI document lists it.
// The routes themselves are served by Server.Hook; this is the metadata PHP's
// config/sp-attachments.php declares for them (methods, description and the
// payload, query and response schemas), kept here so the document and the
// typegen clients see the same operations as PHP. Nothing dispatches on it.
type DocFunction struct {
	// Gate is "" (always documented), "direct_upload" or "preview_url".
	Gate string
	rpc.Function
}

// DocFunctions are the documented functions of sp_attachments: the ones that
// are always on, plus the direct-upload and preview ones when their setting is.
func DocFunctions(directUpload, previewURL bool) []*rpc.Function {
	var out []*rpc.Function
	for i := range docFunctions {
		f := docFunctions[i]
		switch f.Gate {
		case "direct_upload":
			if !directUpload {
				continue
			}
		case "preview_url":
			if !previewURL {
				continue
			}
		}
		fn := f.Function
		out = append(out, &fn)
	}
	return out
}

var docFunctions = []DocFunction{
	{Gate: "", Function: rpc.Function{
		Name:        "upload",
		Methods:     []string{"POST"},
		Description: "Upload a new attachment",
		PayloadSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"file": map[string]any{
					"type":        "string",
					"format":      "binary",
					"description": "The file to upload",
				},
				"visibility": map[string]any{
					"type":        "string",
					"description": "Visibility level of the attachment",
					"enum": []any{
						"private",
						"public",
						"temp_private",
						"temp_public",
					},
				},
				"as_temp": map[string]any{
					"type":        "boolean",
					"description": "Mark as temporary file",
				},
				"temp_timeout_minutes": map[string]any{
					"type":        "integer",
					"description": "Minutes until temporary file expires",
				},
				"temp_timeout_at": map[string]any{
					"type":        "string",
					"format":      "date-time",
					"description": "Exact date-time when temporary file expires",
				},
				"folder_id": map[string]any{
					"type":        "string",
					"description": "Folder ID to store the attachment",
				},
				"title": map[string]any{
					"type":        "string",
					"description": "Title of the attachment",
				},
				"caption": map[string]any{
					"type":        "string",
					"description": "Caption for the attachment",
				},
				"record_id": map[string]any{
					"type":        "string",
					"description": "ID of the record to link",
				},
				"record_type": map[string]any{
					"type":        "string",
					"description": "Table name of the record to link",
				},
				"collection_name": map[string]any{
					"type":        "string",
					"description": "Collection name for the link",
				},
				"replace_old": map[string]any{
					"type":        "boolean",
					"description": "Replace existing attachment in collection",
				},
			},
			"required": []any{
				"file",
			},
		},
		ResponseSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id": map[string]any{
					"type": "string",
				},
				"url": map[string]any{
					"type": "string",
				},
				"filename": map[string]any{
					"type": "string",
				},
				"mime_type": map[string]any{
					"type": "string",
				},
				"size": map[string]any{
					"type": "integer",
				},
				"visibility": map[string]any{
					"type": "string",
				},
			},
		},
	}},
	{Gate: "", Function: rpc.Function{
		Name:        "clone-temp",
		Methods:     []string{"POST"},
		Description: "Clone an existing attachment as temporary attachment",
		PayloadSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"attachment_id": map[string]any{
					"type":        "string",
					"description": "ID of the source attachment to clone",
				},
				"visibility": map[string]any{
					"type":        "string",
					"description": "Visibility level of the new attachment",
					"enum": []any{
						"temp_private",
						"temp_public",
					},
				},
				"temp_timeout_minutes": map[string]any{
					"type":        "integer",
					"description": "Minutes until temporary file expires",
				},
				"temp_timeout_at": map[string]any{
					"type":        "string",
					"format":      "date-time",
					"description": "Exact date-time when temporary file expires",
				},
			},
			"required": []any{
				"attachment_id",
			},
		},
		ResponseSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id": map[string]any{
					"type": "string",
				},
				"url": map[string]any{
					"type": "string",
				},
				"filename": map[string]any{
					"type": "string",
				},
				"mime_type": map[string]any{
					"type": "string",
				},
				"size": map[string]any{
					"type": "integer",
				},
				"visibility": map[string]any{
					"type": "string",
				},
				"temp_timeout": map[string]any{
					"type":   "string",
					"format": "date-time",
				},
			},
		},
	}},
	{Gate: "direct_upload", Function: rpc.Function{
		Name:        "create-upload-url",
		Methods:     []string{"POST"},
		Description: "Request a presigned upload URL for a direct browser upload",
		PayloadSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"filename": map[string]any{
					"type": "string",
				},
				"content_type": map[string]any{
					"type": "string",
				},
				"visibility": map[string]any{
					"type": "string",
				},
				"folder_id": map[string]any{
					"type": "string",
				},
			},
			"required": []any{
				"filename",
			},
		},
	}},
	{Gate: "direct_upload", Function: rpc.Function{
		Name:        "complete-upload",
		Methods:     []string{"POST"},
		Description: "Persist an attachment after a direct upload",
		PayloadSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"key": map[string]any{
					"type": "string",
				},
				"upload_token": map[string]any{
					"type": "string",
				},
				"expires_at": map[string]any{
					"type": "integer",
				},
				"filename": map[string]any{
					"type": "string",
				},
				"content_type": map[string]any{
					"type": "string",
				},
				"visibility": map[string]any{
					"type": "string",
				},
				"file": map[string]any{
					"type":   "string",
					"format": "binary",
				},
			},
			"required": []any{
				"key",
				"upload_token",
				"expires_at",
			},
		},
	}},
	{Gate: "direct_upload", Function: rpc.Function{
		Name:        "create-multipart-upload",
		Methods:     []string{"POST"},
		Description: "Start an S3 multipart upload",
		PayloadSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"filename": map[string]any{
					"type": "string",
				},
				"content_type": map[string]any{
					"type": "string",
				},
				"visibility": map[string]any{
					"type": "string",
				},
				"folder_id": map[string]any{
					"type": "string",
				},
			},
			"required": []any{
				"filename",
			},
		},
	}},
	{Gate: "direct_upload", Function: rpc.Function{
		Name:        "sign-multipart-part",
		Methods:     []string{"POST"},
		Description: "Sign an S3 multipart part",
		PayloadSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"key": map[string]any{
					"type": "string",
				},
				"upload_id": map[string]any{
					"type": "string",
				},
				"upload_token": map[string]any{
					"type": "string",
				},
				"expires_at": map[string]any{
					"type": "integer",
				},
				"part_number": map[string]any{
					"type": "integer",
				},
				"visibility": map[string]any{
					"type": "string",
				},
			},
			"required": []any{
				"key",
				"upload_id",
				"upload_token",
				"expires_at",
				"part_number",
			},
		},
	}},
	{Gate: "direct_upload", Function: rpc.Function{
		Name:        "complete-multipart-upload",
		Methods:     []string{"POST"},
		Description: "Complete an S3 multipart upload",
		PayloadSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"key": map[string]any{
					"type": "string",
				},
				"upload_id": map[string]any{
					"type": "string",
				},
				"upload_token": map[string]any{
					"type": "string",
				},
				"expires_at": map[string]any{
					"type": "integer",
				},
				"parts": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"part_number": map[string]any{
								"type": "integer",
							},
							"etag": map[string]any{
								"type": "string",
							},
						},
					},
				},
				"visibility": map[string]any{
					"type": "string",
				},
				"folder_id": map[string]any{
					"type": "string",
				},
				"filename": map[string]any{
					"type": "string",
				},
			},
			"required": []any{
				"key",
				"upload_id",
				"upload_token",
				"expires_at",
				"parts",
			},
		},
	}},
	{Gate: "direct_upload", Function: rpc.Function{
		Name:        "abort-multipart-upload",
		Methods:     []string{"POST"},
		Description: "Abort an S3 multipart upload",
		PayloadSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"key": map[string]any{
					"type": "string",
				},
				"upload_id": map[string]any{
					"type": "string",
				},
				"upload_token": map[string]any{
					"type": "string",
				},
				"expires_at": map[string]any{
					"type": "integer",
				},
				"visibility": map[string]any{
					"type": "string",
				},
			},
			"required": []any{
				"key",
				"upload_id",
				"upload_token",
				"expires_at",
				"visibility",
			},
		},
	}},
	{Gate: "", Function: rpc.Function{
		Name:        "{id}/download",
		Methods:     []string{"GET"},
		Description: "Download an attachment",
		ResponseSchema: map[string]any{
			"type":   "string",
			"format": "binary",
		},
	}},
	{Gate: "preview_url", Function: rpc.Function{
		Name:        "{id}/preview",
		Methods:     []string{"GET"},
		Description: "Serve an attachment inline using a signed preview URL",
		Public:      true,
		ResponseSchema: map[string]any{
			"type":   "string",
			"format": "binary",
		},
	}},
	{Gate: "", Function: rpc.Function{
		Name:        "{id}/view",
		Methods:     []string{"GET"},
		Description: "View an attachment inline",
		ResponseSchema: map[string]any{
			"type":   "string",
			"format": "binary",
		},
	}},
	{Gate: "", Function: rpc.Function{
		Name:        "folders",
		Methods:     []string{"GET", "POST"},
		Description: "List or create folders",
		PayloadSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{
					"type":        "string",
					"description": "Folder name (required for POST)",
				},
				"parent_id": map[string]any{
					"type":        "string",
					"description": "Parent folder ID",
				},
				"scope": map[string]any{
					"type":        "string",
					"description": "Resource scope such as internal or public",
				},
				"visibility": map[string]any{
					"type":        "string",
					"description": "Default visibility for resources organized under this folder",
					"enum": []any{
						"private",
						"public",
						"temp_private",
						"temp_public",
					},
				},
				"owner_type": map[string]any{
					"type":        "string",
					"description": "Optional owner type for application-specific folder ownership",
				},
				"owner_id": map[string]any{
					"type":        "string",
					"description": "Optional owner ID for application-specific folder ownership",
				},
				"metadata": map[string]any{
					"type":        "object",
					"description": "Optional folder metadata",
				},
			},
			"required": []any{
				"name",
			},
		},
		QuerySchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"parent_id": map[string]any{
					"type":        "string",
					"description": "Parent folder ID",
				},
			},
		},
		ResponseSchema: map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id": map[string]any{
						"type": "string",
					},
					"name": map[string]any{
						"type": "string",
					},
					"parent_id": map[string]any{
						"type": "string",
					},
					"scope": map[string]any{
						"type": "string",
					},
					"visibility": map[string]any{
						"type": "string",
					},
					"owner_type": map[string]any{
						"type": "string",
					},
					"owner_id": map[string]any{
						"type": "string",
					},
					"metadata": map[string]any{
						"type": "object",
					},
				},
			},
		},
	}},
	{Gate: "", Function: rpc.Function{
		Name:        "folders/{id}",
		Methods:     []string{"PUT", "PATCH", "DELETE"},
		Description: "Update or delete folder",
		PayloadSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{
					"type":        "string",
					"description": "New folder name",
				},
				"parent_id": map[string]any{
					"type":        "string",
					"description": "New parent folder ID",
				},
				"scope": map[string]any{
					"type":        "string",
					"description": "Resource scope such as internal or public",
				},
				"visibility": map[string]any{
					"type":        "string",
					"description": "Default visibility for resources organized under this folder",
					"enum": []any{
						"private",
						"public",
						"temp_private",
						"temp_public",
					},
				},
				"owner_type": map[string]any{
					"type":        "string",
					"description": "Optional owner type for application-specific folder ownership",
				},
				"owner_id": map[string]any{
					"type":        "string",
					"description": "Optional owner ID for application-specific folder ownership",
				},
				"metadata": map[string]any{
					"type":        "object",
					"description": "Optional folder metadata",
				},
			},
		},
	}},
	{Gate: "", Function: rpc.Function{
		Name:        "record/{table}/{record_id}",
		Methods:     []string{"GET", "POST"},
		Description: "Get or link attachments for a specific record",
		PayloadSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"attachment_ids": map[string]any{
					"type":        "array",
					"description": "Array of attachment IDs to link (idempotent per id); required for POST unless attachment_id is sent",
					"items": map[string]any{
						"type": "string",
					},
				},
				"attachment_id": map[string]any{
					"type":        "string",
					"description": "Single attachment ID to link (legacy form; use attachment_ids)",
				},
				"collection_name": map[string]any{
					"type":        "string",
					"description": "Collection name for the link",
				},
			},
			"anyOf": []any{
				map[string]any{
					"required": []any{
						"attachment_ids",
					},
				},
				map[string]any{
					"required": []any{
						"attachment_id",
					},
				},
			},
		},
		QuerySchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"collection_name": map[string]any{
					"type":        "string",
					"description": "Filter by collection name",
				},
			},
		},
	}},
	{Gate: "", Function: rpc.Function{
		Name:        "record/{table}/{record_id}/{attachment_id}",
		Methods:     []string{"DELETE"},
		Description: "Unlink an attachment from a record",
	}},
}
