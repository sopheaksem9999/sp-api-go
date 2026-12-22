---
title: "Configuration"
description: "Every sp-api-go environment key with its default, grouped by module, with Go-only keys marked."
keywords:
  - environment variables
  - configuration
  - SP_API_PREFIX
  - SP_MCP_ALLOWED_ORIGINS
  - defaults
---

# Configuration

Configuration comes from environment variables read through Laravel for Go's `app.Env()`. There is no published config file. Keys marked **Go-only** have no PHP counterpart. Keys that mirror a PHP setting keep the PHP behaviour unless [Differences from PHP](./differences-from-php) says otherwise. Boolean keys take `true` or `false`; list keys are comma separated. An invalid value stops startup.

Run `sp-api:validate` after changing configuration. It checks consistency and prints setting names, never values.

## Core

| Key | Default | Meaning |
| --- | --- | --- |
| `SP_API_PREFIX` | `api/v1` | Route prefix for the API |
| `SP_API_RPC_PREFIX` | `rpc` | Prefix of RPC function routes |
| `SP_ENABLE_TENANT_ID` | `false` | Turn tenant scoping on |
| `SP_API_TENANT_COLUMN` | `tenant_id` | Tenant column name |
| `SP_API_TENANT_HEADER` | `X-Tenant-ID` | Tenant request header |
| `SP_API_ID_TYPE` | `integer` | Primary key type of the built-in tables: `integer` or `uuid` |
| `SP_API_DEFAULT_PER_PAGE` | `25` | Default page size |
| `SP_API_PER_PAGE_MAX` | `10000` | Largest accepted page size |
| `SP_API_LIMIT_MAX` | `10000` | **Go-only** name. Largest `limit` in limit-only mode |
| `SP_BULK_OPERATIONS` | `true` | Serve the bulk routes |
| `SP_API_BULK_MAX` | `1000` | Most items in one bulk request |
| `SP_API_BULK_BODY_BYTES` | `16777216` | **Go-only.** Body limit of the bulk and upsert routes |
| `SP_PAGINATION_SKIP_TOTAL` | `false` | Skip the total count by default |
| `SP_PAGINATION_CURSOR_COMPOSITE` | `true` | **Go-only** name. Use `c1.` tokens when paging off the key |
| `SP_PAGINATION_CURSOR_BOUNDARY` | `true` | **Go-only** name. Compute `last_cursor` |
| `SP_BROADCAST_EVENTS` | `false` | Publish realtime events |

Other framework variables matter too: `DATABASE_URL`, `APP_ENV`, `APP_KEY`, `CACHE_STORE`, `QUEUE_CONNECTION` and `BROADCAST_CONNECTION`. See [Record tenancy](/guide/records/record-tenancy) for how the tenant is resolved.

## PostgreSQL tenant context

| Key | Default | Meaning |
| --- | --- | --- |
| `SP_API_TENANT_COLUMN_TYPE` | `string` | Type the RLS policy casts to: `string`, `integer`, `bigint` or `uuid`. Use `bigint` or `uuid` to match the column |

The tenant setting is applied per transaction (there is no session mode). See [Store requirements](./store-requirements).

## Docs UI and OpenAPI

| Key | Default | Meaning |
| --- | --- | --- |
| `SP_LARAVEL_API_DOCS_ENABLED` | `true` | **Go-only.** `false` leaves out `/{api}/docs/*` and `/api-docs*` |
| `SP_LARAVEL_API_DOCS_PRIVATE` | `false` | Private docs: `/{api}/docs/*` answer `404`, the OpenAPI JSON needs an authenticated caller |
| `SP_LARAVEL_API_DOCS_LOGIN_API` | `/v1/auth/login` | Where the docs login form signs in |
| `SP_LARAVEL_API_DOCS_EMAIL` | unset | When set, the only account the docs login accepts |
| `SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS` | `false` | Development only: lets the docs login reach loopback and private addresses. Ignored unless `APP_ENV` is `local` or `testing` |
| `SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS_IN_PRODUCTION` | `false` | **Go-only.** Explicit opt-in that keeps the switch above effective elsewhere |
| `SP_LARAVEL_API_FILTER_DOCUMENTATION_URL` | unset | Link to filter documentation written into the spec |
| `APP_NAME`, `APP_URL`, `APP_EMAIL` | `Laravel`, unset, unset | Document title, `servers[0].url` and `info.contact.email` |

`sp-api:export-openapi` writes `openapi-schema.json` by default (override with `--output`).

## Permissions

| Key | Default | Meaning |
| --- | --- | --- |
| `SP_PERMISSIONS_ENABLED` | `false` | Enable the built-in roles and permissions tables as the `Authorizer` (`SP_PERMISSION_ENABLED` also works) |
| `SP_PERMISSIONS_CACHE_TTL` | `3600` | Seconds the permission service caches grants |
| `SP_PERMISSION_SEPARATOR` | `:` | Separator in permission names (`view:invoice`) |
| `SP_PERMISSION_TENANT_SCOPED` | `false` | Filter a user's direct permissions by the pivot tenant |
| `SP_PERMISSIONS_MODEL_TYPE` | empty | **Go-only.** Also match assignments on this `model_type`; empty matches on `model_id` alone |
| `SP_OWN_RECORDS_PERMISSION_PREFIX` | `viewOwn` | Own-records permission prefix; empty turns own-records scoping off |
| `SP_OWN_RECORDS_OWNER_COLUMNS` | `created_by_id,created_by` | Owner column candidates, the first one the table declares wins |

## Audit

| Key | Default | Meaning |
| --- | --- | --- |
| `SP_LARAVEL_API_AUDIT_LOG_ENABLED` | `false` | Write the audit trail and serve `sp_audit_logs` |
| `SP_LARAVEL_API_AUDIT_LOG_DIFF_ONLY` | `false` | Store only changed fields |
| `SP_API_AUDIT_EXCLUDED_EVENTS` | empty | Events never audited |
| `SP_API_AUDIT_EXCLUDED_ATTRIBUTES` | `password`, `remember_token`, `email_verified_at`, `created_at`, `updated_at`, `deleted_at` | Attributes never stored |
| `SP_LARAVEL_API_AUDIT_LOG_RETENTION_DAYS` | `365` | Age used by `sp-api:clean-audit-logs`. `0` keeps entries forever (the command then needs `--days`) |
| `SP_LARAVEL_API_AUDIT_LOG_ARCHIVE_ENABLED` | `false` | Archiving is not ported: with `true`, `sp-api:clean-audit-logs` refuses to run and `sp-api:validate` warns |

## Webhooks

| Key | Default | Meaning |
| --- | --- | --- |
| `SP_LARAVEL_API_WEBHOOKS_ENABLED` | `false` | Register the webhook tables and fire deliveries |
| `SP_LARAVEL_API_WEBHOOKS_QUEUE` | `default` | Queue name |
| `SP_LARAVEL_API_WEBHOOKS_MAX_PAYLOAD` | `1048576` | Largest payload in bytes; a larger body is not sent (delivery status `413`). `0` is no limit |
| `SP_LARAVEL_API_WEBHOOKS_ALLOW_PRIVATE_IPS` | `false` | Development only: skips the private-address (SSRF) checks |
| `SP_API_WEBHOOKS_TENANT_RATE` | `4` | **Go-only.** Deliveries one tenant may dispatch per second before the rest are spaced out |
| `SP_LARAVEL_API_WEBHOOKS_RETENTION_DAYS` | `30` | **Go-only.** Age used by `sp-api:clean-webhook-deliveries`. `0` keeps them |

## Attachments

| Key | Default | Meaning |
| --- | --- | --- |
| `SP_ATTACHMENTS_ENABLED` | `true` | Register the attachment tables and functions |
| `SP_ATTACHMENTS_MAX_UPLOAD_KB` | `10240` | Largest upload in kilobytes |
| `SP_ATTACHMENTS_DEFAULT_TEMP_VISIBILITY` | `temp_private` | `temp_private` or `temp_public` for a new temporary attachment |
| `SP_ATTACHMENTS_MAX_TEMP_TIMEOUT_MINUTES` | `43200` | Longest allowed `temp_timeout` |
| `SP_ATTACHMENTS_TEMP_LIFETIME_MINUTES` | `1440` | Minutes before a temporary attachment expires |
| `SP_ATTACHMENTS_DISK_PUBLIC` | `public` | Public disk name |
| `SP_ATTACHMENTS_DISK_PRIVATE` | `local` | Private disk name |
| `SP_ATTACHMENTS_PROTECT_TEMP_PUBLIC_VIA_DOWNLOAD` | `false` | Protect public temporary files |
| `SP_ATTACHMENTS_URL_STRATEGY` | `auto` | How file URLs are built |
| `SP_ATTACHMENTS_TEMPORARY_URL_TTL_MINUTES` | `5` | Lifetime of temporary disk URLs |
| `SP_ATTACHMENTS_PREVIEW_URL_ENABLED` | `false` | Signed preview links |
| `SP_ATTACHMENTS_PREVIEW_URL_TTL_SECONDS` | `300` | Preview link lifetime in seconds |
| `SP_ATTACHMENTS_READ_RESIZING` | `false` | Resize images on read |
| `SP_ATTACHMENTS_READ_RESIZING_MIN` / `_MAX` | `32` / `2000` | Size bounds |
| `SP_ATTACHMENTS_READ_RESIZING_FORMATS` | `webp,jpg,jpeg,png,gif` | Output formats |
| `SP_ATTACHMENTS_READ_RESIZE_CACHE` | `false` | Cache resized images (disk `SP_ATTACHMENTS_READ_RESIZE_CACHE_DISK`, default `public`; TTL `SP_ATTACHMENTS_READ_RESIZE_CACHE_TTL_MINUTES`, default `10080`; `SP_ATTACHMENTS_READ_RESIZE_CACHE_MAX_AGE`, default `0`) |
| `SP_ATTACHMENTS_IMAGE_SIZES` | empty | Named image sizes |
| `SP_ATTACHMENTS_FOLDER_DELETE_STRATEGY` | `legacy` | `legacy` or `restrict` |
| `SP_ATTACHMENTS_SOFT_DELETES` | `false` | Trash for `sp_attachments` and `sp_attachment_folders`; needs a host-owned `deleted_at` column on both (see [Trash](/modules#trash-soft-deletes)) |
| `SP_ATTACHMENTS_VALIDATE_FOLDER_EXISTS` | `false` | Require a folder to exist |
| `SP_ATTACHMENTS_VALIDATE_RECORD_EXISTS` | `false` | Require the linked record to exist |
| `SP_ATTACHMENTS_FAIL_UNKNOWN_RECORD_TABLES` | `false` | Refuse links to unregistered tables |
| `SP_ATTACHMENTS_DIRECT_UPLOAD_ENABLED` | `false` | Presigned and multipart direct upload |
| `SP_ATTACHMENTS_DIRECT_UPLOAD_PRESIGN_TTL_SECONDS` | `1800` | Presigned URL lifetime in seconds |
| `SP_ATTACHMENTS_DIRECT_UPLOAD_MIN_MULTIPART_SIZE_BYTES` | `104857600` | Multipart part size in bytes |
| `SP_ATTACHMENTS_DIRECT_UPLOAD_STORAGE_PREFIX` | `attachments` | Storage key prefix |
| `SP_ATTACHMENTS_BLOCKED_EXTENSIONS` | executable and script extensions | Refused extensions |
| `SP_ATTACHMENTS_ALLOWED_EXTENSIONS` | empty | When set, only these extensions; empty allows every non-blocked one |
| `SP_ATTACHMENTS_MAX_PIXELS` | `40000000` | **Go-only.** Largest image decoded for a resize; checked on the header first |

Upload tokens and preview signatures use `APP_KEY`.

## Realtime

| Key | Default | Meaning |
| --- | --- | --- |
| `SP_BROADCAST_EVENTS` | `false` | Publish record events |
| `SP_BROADCAST_TABLES` | empty | Tables that broadcast; empty means all |
| `SP_BROADCAST_NOW` | `false` | **Go-only.** Publish immediately instead of queueing; for hosts without a queue worker |

The connection itself (Reverb or a Pusher-protocol app) is the framework's `BROADCAST_CONNECTION` configuration.

## Query cache

| Key | Default | Meaning |
| --- | --- | --- |
| `SP_LARAVEL_API_CACHE_API` | `false` | Global cache switch. Each table must also opt in with `Cache(true)` |
| `SP_LARAVEL_API_CACHE_API_TTL` | `3600` | Time to live in seconds |

The cache uses the application's cache store. A store shared by every instance (`database` or `redis`) is needed when more than one instance runs.

## MCP

| Key | Default | Meaning |
| --- | --- | --- |
| `SP_API_MCP_ENABLED` | `false` | Serve the schema endpoint `POST /{api}/mcp/schema` |
| `SP_RECORD_MCP_ENABLED` | `false` | Serve the data endpoints (`SP_MCP_ENABLED` also works) |
| `SP_API_MCP_TOKEN` | unset | Bearer token of the schema endpoint. Unset, the endpoint refuses every call; set but under 16 bytes or with fewer than 8 distinct bytes, startup fails |
| `SP_MCP_READ_ONLY` | `true` | Remove the create, update and delete tools |
| `SP_MCP_MODE` | `allowlist` | `allowlist` exposes only tables with `MCP(true)`; `all` exposes every table unless `MCP(false)`. PHP defaults to `all` |
| `SP_MCP_SCOPE_READ` / `SP_MCP_SCOPE_WRITE` | `mcp:read` / `mcp:write` | Required scopes |
| `SP_MCP_RATE_LIMIT_PER_MINUTE` | `0` | Messages per minute per key; `0` is off |
| `SP_MCP_MAX_BODY_BYTES` | `1048576` | Largest request body |
| `SP_MCP_MAX_BATCH` | `20` | Most messages in a JSON-RPC batch |
| `SP_MCP_MAX_RESULT_BYTES` | `1048576` | Largest tool result |
| `SP_MCP_TOOL_TIMEOUT` | `30` | Seconds one read tool call may run |
| `SP_MCP_MAX_PER_PAGE` | `100` | Rows a `list_*` tool returns per page |
| `SP_MCP_REQUEST_DEADLINE` | `60` | Seconds a whole request may run |
| `SP_MCP_SCHEMA_FAILURE_LIMIT` | `10` | Failed token attempts per minute before `429`; `0` is off |
| `SP_MCP_ALLOWED_ORIGINS` | empty | Browser origins allowed to call the HTTP endpoints. See [Modules](./modules#mcp) |
| `SP_MCP_OAUTH_RESOURCE` | unset | Public URL of the data endpoint as an OAuth protected resource. See [Modules](./modules#mcp-oauth-protected-resource) |
| `SP_MCP_OAUTH_AUTHORIZATION_SERVERS` | empty | Comma-separated authorization server issuers |
| `SP_MCP_OAUTH_SCOPES_SUPPORTED` | empty | Comma-separated scopes advertised to clients |
| `SP_MCP_OAUTH_RESOURCE_METADATA_URL` | derived | Metadata URL named by the challenges; by default `<origin>/.well-known/oauth-protected-resource<path>` of the resource |
| `SP_MCP_ATTACHMENTS` | `false` | Expose the six MCP attachment tools (`attachment_*`); requires `SP_ATTACHMENTS_ENABLED=true` |
| `SP_MCP_ATTACHMENTS_MAX_INLINE_READ_BYTES` | `262144` | Max bytes returned inline by `attachment_read` |
| `SP_MCP_ATTACHMENTS_MAX_INLINE_UPLOAD_BYTES` | `1048576` | Max decoded bytes accepted by `attachment_upload` |
| `SP_MCP_ATTACHMENTS_READ_SCOPE` / `SP_MCP_ATTACHMENTS_WRITE_SCOPE` | `attachment:read` / `attachment:write` | Required attachment-layer MCP scopes |

## Related Docs

- [Console commands](./console-commands)
- [Modules](./modules)
- [Differences from PHP](./differences-from-php)
