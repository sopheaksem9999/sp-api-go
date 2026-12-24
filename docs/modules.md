---
title: "Modules"
description: "Permissions, audit, webhooks, attachments, realtime, OpenAPI, exporters and MCP tools in sp-api-go, with the environment switch each needs."
keywords:
  - permissions
  - audit
  - webhooks
  - attachments
  - realtime
  - openapi
  - mcp
---

# Modules

Each module is an environment switch plus its own keys (see [Configuration](./configuration)). The behaviour follows the PHP module of the same name unless noted. Links lead to the PHP page that documents the shared behaviour.

::: warning Queue worker
Audit, webhooks, async bulk (`async=1`) and queued realtime broadcasts are Laravel for Go queue jobs. Run `queue:work`, or set `QUEUE_CONNECTION=sync` for development. A write never fails because a job could not be queued or published.
:::

## Permissions

Switch `SP_PERMISSIONS_ENABLED=true` (or `Registry.BuiltinPermissions()`). Built-in `sp_roles` and `sp_permissions` tables, own-records (`viewOwn`) scoping and hidden columns. Shared behaviour: [Built-in roles and permissions](/guide/features/feature-permission).

- A host `Authorizer` (`Registry.Authorizer`) replaces the built-in one. With neither, every permissioned action is denied. A table without a `PmsName` needs only authentication, and `AuthRead(false)`, `AuthWrite(false)` and `Public()` make actions public.
- The package imports no auth module. Supply the caller with `Registry.Principals` (`access.FrameworkPrincipals` reads Laravel for Go's guard, and `sp-jwt-go` plugs in from the host), and use `Registry.SuperAdmin` to name callers that bypass checks.
- The order is `404` for an unknown table, `401` / `10002` for no caller, then `403` / `10008`.
- Own-records scoping applies to list, show, update, delete, restore, force delete, bulk, record RPC, includes, relation filters, nested writes and MCP. A foreign row answers the same `404` as a missing one.
- A committed write to the roles, permissions or their pivot tables flushes the permission cache.
- PostgreSQL RLS is defence in depth, not the only tenant filter. The policy is enabled without `FORCE`, so the table owner bypasses it: connect as a non-owner role. A connection with no tenant setting sees every row.

## Audit

Switch `SP_LARAVEL_API_AUDIT_LOG_ENABLED=true`. Built-in read-only `sp_audit_logs` table; created, updated and deleted records are written with old and new values, user, tenant, request id, address and user agent by the `sp-api.audit.write` job. Shared behaviour: [Audit module](/features/audit-logging).

- Excluded attributes and events and diff-only storage follow the PHP settings; no-op updates are skipped.
- Audit rows carry the presented record, so timestamps and typed values match what the API returns.
- Functions on the table: `stats`, `field-timeline` and `field-stats`. They need the `manage-audit-logs` permission.
- Restore and upsert are not audited.

## Webhooks

Switch `SP_LARAVEL_API_WEBHOOKS_ENABLED=true`. Tables `sp_webhook_endpoints`, `sp_webhook_subscriptions` and `sp_webhook_deliveries`. Shared behaviour: [Webhooks](/guide/modules/module-webhooks).

- Deliveries are signed: `X-Webhook-Signature` is a lowercase hex HMAC-SHA256 of the exact body (encoded like PHP `json_encode`), sent with `X-Webhook-Event: table.action`. There is no prefix or timestamp, so existing verifiers keep working.
- Endpoint URLs pass an SSRF check at send time (as in PHP, not at save time), with DNS pinned to the validated address, no proxy and no redirects.
- A failed delivery (any non-2xx answer or transport error) is tried three times, with retries after 60 s, 300 s and 600 s. A payload over the cap (`413`) or a refused target (`400`) is not retried.
- The job carries neither URL nor secret: both are re-read at run time, so an edited or deactivated endpoint is honoured.
- Per-tenant spacing (`SP_API_WEBHOOKS_TENANT_RATE`) keeps one busy tenant from delaying others.

## Attachments

Switch `SP_ATTACHMENTS_ENABLED` (on by default, so the three attachment tables must exist: run `migrate`). Uploads, temporary files, folders and links, direct (presigned) and multipart upload, read-time resizing and `Range` requests. Shared behaviour: [Attachments module](/features/attachments).

- Storage uses the host's Laravel for Go `storage` disks. `disk` and `path` never appear in generic reads; reads of `sp_attachments` carry `url`, `download_url` and, when enabled, `preview_url`.
- `view`, `download` and `preview` support single `Range` requests (`206`, `416`).
- The stored `mime_type` is the content-sniffed one. Dangerous extensions and executable types are blocked, and only a few image types are served inline.
- Direct upload is off by default. S3 multipart upload is a small client inside the package and needs explicit keys on the disk, or `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN` and `AWS_REGION`.
- Resizing is pure Go. WebP is decoded and encoded (the encoder is lossless, PHP's is lossy).
- A reused completed upload token answers `422` / `10004`, never `409`.

### Trash (soft deletes)

Set `SP_ATTACHMENTS_SOFT_DELETES=true` to move deleted attachments and folders to the trash instead of removing the row. The host owns the `deleted_at` column (nullable timestamp) on `sp_attachments` and `sp_attachment_folders`; the link table has no trash column and is unchanged. Trashed rows are hidden from lists, folder reads, record-linked lists (a link to a trashed attachment is dropped from the response), `view`, `download`, `preview` and linking (`404`). Trashing keeps the stored file, so `POST /sp_attachments/{id}/restore` brings the attachment back with its file; `DELETE /sp_attachments/{id}/force` removes row and file. Expired temporary files and files replaced by `replace_old` are removed permanently, leaving no trashed row behind. Off by default; with it off nothing changes.

## Realtime

Switch `SP_BROADCAST_EVENTS=true`. Record events go to `private-tenant.{id}` (`private-tenant.global` with no tenant) as `{table}.{action}` through `broadcast.Send`.

- Hidden columns are stripped; `deleted` and `restored` events carry `{deleted: 1, id}` and `{restored: 1, id}`. Payloads over 10,000 bytes are dropped and logged.
- Channel authorization requires the tenant header to match the channel tenant and the `view:realtime` permission. It fails closed with no `Authorizer`. PHP ships no channel auth, so this is a Go addition.
- Publish failures are logged and never fail the request.

## OpenAPI, docs UI and exporters

Switch `SP_LARAVEL_API_DOCS_ENABLED` (on by default). Live OpenAPI 3.0.3, `llms.txt` and a Scalar UI at `/api-docs`, plus Bruno and Postman collection export. Shared behaviour: [API client exporters](/guide/modules/module-api-clients).

- `SP_LARAVEL_API_DOCS_ENABLED=false` removes the docs routes entirely.
- Private docs make `/{api}/docs/*` answer `404` and require authentication for the OpenAPI JSON.
- The docs login blocks private addresses unless `APP_ENV` is `local` or `testing`. Scalar is loaded from a CDN, as in PHP.

## MCP

Shared behaviour: [MCP support](/guide/modules/module-mcp).

Two endpoints, both off by default:

- Schema: `POST /{api}/mcp/schema`, guarded by `SP_API_MCP_TOKEN`, exposes the `sp_api_*` schema tools.
- Data: `POST /{api}/mcp` and `POST /{api}/mcp/message`, with an authenticated caller. `GET /{api}/mcp/sse` answers `405` (the legacy SSE transport is not served, as in PHP). It exposes the schema tools plus `list_`, `read_`, `create_`, `update_` and `delete_` tools per table, all running the REST pipeline (permissions, own-records, hidden columns, triggers).

Exposure defaults are stricter than PHP: `SP_MCP_MODE=allowlist` shows only tables with `MCP(true)`, `SP_MCP_READ_ONLY=true` removes write tools, and a set schema token must be at least 16 bytes with 8 distinct bytes. A principal with no rate-limit key is never limited, as in PHP.

### MCP principal

The host's authentication middleware can narrow a caller with `mcp.WithPrincipal`:

```go
ctx = mcp.WithPrincipal(r.Context(), mcp.Principal{
	Scopes:       []string{"mcp:read"},
	RateLimitKey: key.ID,
	AllowedTools: []string{"list_orders", "read_orders", "sp_api_list_endpoints"},
	Tenants: []mcp.Tenant{
		{ID: "1", Name: "North", Aliases: []string{"NTH"}},
		{ID: "2", Name: "South"},
	},
})
```

- `AllowedTools` limits discovery and execution to the named tools; another tool answers `-32601`. Resources and endpoint descriptions stop at the tables that the `list_`, `read_`, `create_`, `update_` and `delete_` names mention. `nil` is no restriction, an empty list allows nothing. It does not restrict relations that an allowed read includes; table permissions still apply to those.
- `Tenants` grants a set of tenants. The `tenantId` argument picks one per call, by id, name or alias, and the request's tenant header is not consulted. With one tenant the argument is optional. A read plan takes one `tenantId` beside its steps. `sp_api_list_granted_tenants` returns the set; an allowlist must name it for the caller to see it. `nil` keeps the request's tenant, an empty list grants none.

### MCP OAuth protected resource

Set any of `SP_MCP_OAUTH_RESOURCE`, `SP_MCP_OAUTH_AUTHORIZATION_SERVERS` or `SP_MCP_OAUTH_RESOURCE_METADATA_URL` to publish the data endpoints as an OAuth 2.1 protected resource (RFC 9728):

- `GET /.well-known/oauth-protected-resource` and `/.well-known/oauth-protected-resource/{path}` serve the metadata.
- A `401` from the data endpoints, including one from your own middleware, carries `WWW-Authenticate: Bearer resource_metadata="..."`, with `scope` when scopes are configured.
- A principal with neither the read nor the write scope gets `403` with `error="insufficient_scope"`.

The package does not verify tokens: your middleware authenticates the bearer token, checks that it was issued for this resource, and sets the actor and principal. Any authorization server works.

### MCP read plans

`sp_api_run_plan` runs dependent generated reads under the same caller and tenant over Data MCP HTTP and stdio. Enable it with `SP_MCP_READ_PLAN_ENABLED=true` and set `SP_MCP_READ_PLAN_ALLOWLIST` to a comma-separated list such as `list_orders,read_orders`. The feature is off by default. Only eligible generated reads enter the allowlist. Schema MCP never registers the tool.

The optional limits use these environment variables:

| Setting | Default |
| --- | ---: |
| `SP_MCP_READ_PLAN_MAX_BYTES` | 16384 |
| `SP_MCP_READ_PLAN_MAX_DEPTH` | 24 |
| `SP_MCP_READ_PLAN_MAX_STEPS` | 8 |
| `SP_MCP_READ_PLAN_MAX_CALLS` | 8 |
| `SP_MCP_READ_PLAN_MAX_ROWS` | 100 |
| `SP_MCP_READ_PLAN_MAX_DURATION_MS` | 2000 |
| `SP_MCP_READ_PLAN_MAX_INTERMEDIATE_BYTES` | 131072 |
| `SP_MCP_READ_PLAN_MAX_RESULT_BYTES` | 32768 |

Out-of-range limits disable the plan tool. Each attempted inner read consumes a principal rate-limit charge. A request or batch message that was already charged uses that charge for its first read.

```json
{
  "version": 1,
  "steps": [
    {
      "id": "latest",
      "tool": "list_orders",
      "arguments": {"queryParams": {"limit": 1, "select": "id"}}
    },
    {
      "id": "order",
      "tool": "read_orders",
      "bindings": [{"target": ["id"], "step": "latest", "path": [0, "id"]}]
    }
  ],
  "output": {"step": "order", "op": "value", "path": ["status"]}
}
```

The result appears as structured content and compact JSON text. A list that reaches the row limit can be incomplete, so this example can return `{"version":1,"value":"open","complete":false,"incompleteSteps":["latest"]}`. Use a direct tool for relationship includes or pagination. A plan only accepts flat read arguments and can return a value, project fields, count rows, or count groups from its selected step.

The plan deadline travels in the query context. If a database driver cannot interrupt the statement, set a database statement timeout for a hard bound on its execution.

### MCP attachment tools

Set `SP_MCP_ATTACHMENTS=true` (requires the attachments module) to register ten tools (`attachment_list`, `attachment_get`, `attachment_read`, `attachment_upload`, `attachment_create_upload_url`, `attachment_complete_upload`, `attachment_folder_list`, `attachment_folder_create`, `attachment_move`, `attachment_delete`), governed by the exposure of the `sp_attachments` table, `SP_MCP_READ_ONLY`, two-layer scopes (`mcp:read|mcp:write` plus `attachment:read|attachment:write`) and the attachment permissions. In `allowlist` mode the host must register `sp_attachments` with `MCP(true)` itself.

- `attachment_folder_list` (`name` exact, `parent_id`, `limit`, `cursor`) and `attachment_folder_create` (`name`, `parent_id`) find and create folders (`view:attachment`, `create:attachment`). Names are not unique.
- `attachment_move` (`id`, `folder_id`; `null` is the root and may not be omitted) needs `view:attachment` and `update:attachment`.
- `attachment_delete` (`id`) needs `view:attachment` and `delete:attachment`. It trashes when `SP_ATTACHMENTS_SOFT_DELETES=true`, keeping file and links; otherwise row, file and links are removed for good. A file linked to records needs `unlink` access to each one from the record authorizer (`AttachmentRecords`); one refusal keeps the file.
- `attachment_upload` with `replace_old` and only `folder_id` deletes the other files of that folder with exactly the same file name once the new one is stored, except those linked to a record. The folder must exist. Only files already there when the upload starts are deleted, so parallel uploads of one name can leave two copies.

These four tools name what is missing in a refusal (`Forbidden: missing permission delete:attachment`). Own-records scoping applies to move, delete and folder replacement.

### Allowed origins

Browser requests to the HTTP endpoints carry an `Origin` header. A request from an origin that is not allowed gets `403` (JSON-RPC `-32000`) before authentication. Requests without `Origin` are not checked.

- `SP_MCP_ALLOWED_ORIGINS` empty: same host as the `Host` header, or a loopback origin.
- `SP_MCP_ALLOWED_ORIGINS` set, for example `https://app.example.com,https://admin.example.com`: exactly these origins and nothing else.

## Related Docs

- [Configuration](./configuration)
- [Console commands](./console-commands)
- [Differences from PHP](./differences-from-php)
