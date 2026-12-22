---
title: "Differences from PHP"
description: "Where sp-api-go deliberately differs from sp-laravel-api: Go surface, stricter defaults, behaviours kept the same as PHP, and what is not ported."
keywords:
  - php parity
  - differences
  - not ported
  - cursor pagination
  - mcp
---

# Differences from PHP

The PHP package and the JS client own the wire contract, and the Go package follows them. The same database serves both implementations: `migrate` is a no-op on a PHP-migrated database. The differences below fall into four groups: the Go surface, stricter or changed behaviour, behaviour kept the same as PHP on purpose, and features that are not ported.

The full deviations table, the framework findings and the cutover runbook live in the workspace compatibility notes at `docs/go/api-go/laravel-go-compat.md`.

## Go surface

- Console commands use the prefix `sp-api:` instead of `sp-laravel-api:`.
- Settings are environment variables; PHP config arrays become `SP_*` keys and the PHP names are kept where they exist. See [Configuration](./configuration).
- Tables are declared with the `schema.NewTable` builder in `spapi.New`, not in config files, attributes or by reflecting on models.
- There are no build tags: modules are environment switches.
- Pagination is cursor only (and limit-only). `page` is rejected with `422` and `error_code` `10004`. Neither client SDK reads offset metadata.
- `sp-api:clean-webhook-deliveries`, `SP_LARAVEL_API_DOCS_ENABLED` and `SP_API_WEBHOOKS_TENANT_RATE` have no PHP counterpart.
- Routes are mounted with the full `SP_API_PREFIX`, whatever the host's own API prefix is.
- The request id is the framework's: a client `X-Request-Id` of 1 to 128 characters from `[A-Za-z0-9-_.:]` is kept, anything else is replaced.
- Audit, webhooks, async bulk and queued broadcasts need a running queue worker (or `QUEUE_CONNECTION=sync`).

## Client-visible differences

| Area | Difference |
| --- | --- |
| Filter `is` | `is.true`, `is.false` and `is.not_null` follow PostgREST; PHP treats every `is.X` as `IS NULL`. Any other value is `422`. |
| Hidden columns | Ignored in filters, sort, select and `group_by` like PHP. `aggregate` and `cursor_column` on a hidden column are `422`. A relation filter on a hidden column of the related table is ignored. |
| `cursor_column` | Must be a known, non-hidden, sortable column (`422` otherwise); PHP passes it to `ORDER BY` unchecked. |
| Default sort | `created_at` when the table declares it sortable, otherwise the primary key. Declare `created_at` and `updated_at` yourself. |
| Bad cursor value | A value the column cannot hold is treated as no cursor (first page). |
| Update of a trashed row | `404`; PHP updates it and reads back `null`. |
| Nested writes | A child id that is not the parent's is `422`, not a silent no-op. `belongsToMany` links and unlinks existing rows by id only. |
| Unknown operation in `/bulk` | `422`; PHP silently ignores the item. |
| `override_timestamps` | Unlocks all six protected columns (timestamps and userstamps) per table; PHP has a separate userstamps switch. |
| Preview URLs | With tenancy on, `GET .../preview` needs no tenant header when its signature is present; all other routes still require it. |
| Attachment resize | WebP is encoded losslessly; PHP's encoder is lossy, so sizes differ, not format or dimensions. |
| S3 multipart | Needs explicit keys on the disk or `AWS_*` variables; shared credential files, role assumption and instance metadata are not read. |
| Docs login | No PHP-style session: a private `/api-docs/openapi.json` needs an authenticated caller. The login proxy answers `422` when blocked and `502` when unreachable. |
| Realtime channel auth | PHP ships none. Go requires the tenant match and the `view:realtime` permission. |

## Stricter than PHP

- **MCP exposure**: `SP_MCP_MODE` defaults to `allowlist` (PHP: `all`), writes are removed by default, and a set schema token must be at least 16 bytes with 8 distinct bytes (an unset one refuses everyone).
- **MCP browser origins**: a disallowed `Origin` is `403` (`SP_MCP_ALLOWED_ORIGINS`).
- **Authorization**: with no `Authorizer`, every permissioned action is denied. Unauthenticated callers are rejected first.
- **Webhooks**: stored responses and logs are redacted of the secret and signature and truncated to 2000 bytes; the job never carries the URL or secret.
- **Docs UI**: the private-address switch for the docs login is ignored outside `local` and `testing` unless explicitly kept on.
- **Attachments**: the pixel cap is checked on the image header before any decode; `disk` and `path` never leave the API (upload-session answers echo `disk`, as PHP does).

## Kept the same as PHP

These were checked against PHP and left alone even where a different choice was possible:

- Error envelopes always carry `errors` as an object; success envelopes carry no `message` key.
- `POST /{table}` answers `200`, like PHP's `successWrapped`.
- `async=1` or `X-Async-Process` queues bulk create, update and delete and answers `202` with `{status: "queued"}`. There is no job id and no status route, as in PHP.
- The OpenAPI document is `3.0.3`.
- Audit rows carry the cast record, like PHP.
- Permission role assignments are never tenant filtered (a PHP quirk); `tenant_scoped` filters direct permissions only.
- MCP rate limits apply only to a principal with a rate-limit key.
- MCP protocol versions `2024-11-05` to `2025-11-25` are negotiated, a notification-only `POST` answers `202`, and `GET /mcp/sse` answers `405`.
- RLS is enabled without `FORCE`, and a missing tenant setting sees every row.
- Webhook ports are not restricted and the signature has no prefix or timestamp.
- Unknown or non-filterable filter columns are ignored; `like` does not escape `%` or `_`.

## Not ported

- Commands: `SyncRecordColumns` and `MigrateFromLegacy`.
- PHP-only by design: `agent` (and `agent-init`), `boost` and the `make-mcp-*` generators (`make-mcp-tool`, `make-mcp-resource`, `make-mcp-prompt`, `make-mcp-class`). Laravel for Go has no Laravel Boost, so there is nothing to install or scaffold into. The framework ships `AGENTS.md`, `CLAUDE.md` and `.agents/skills/` instead; this package's MCP tools are built from the registered tables and need no generated classes.
- Relations: `hasManyThrough` and morph relations. Pivot tables are not served over CRUD.
- Query: the MySQL `MATCH ... AGAINST` branch for FULLTEXT indexes (it falls back to `LIKE`).
- MCP: tools for RPC functions, and use of the query cache for MCP reads.
- Audit: archiving (`SP_LARAVEL_API_AUDIT_LOG_ARCHIVE_ENABLED` makes the cleanup refuse), and auditing of restore and upsert.
- OpenAPI: the realtime extension (`x-sp-realtime`) and `OpenApiContributions`.
- RPC: function names that contain slashes (`reports/{year}`), per-function body caps and result caching. Global functions are one segment.
- PHP `can*` endpoint flags are only partly covered by `Disable`.

## Where the package is still incomplete

The Pusher Channels cloud connection is documented but was not exercised against a live service. MySQL/MariaDB is not part of the test suite. Check the compatibility notes for the version-specific findings before upgrading `go.laravel.com`.

## Related Docs

- [Error responses](/guide/api/api-errors-rate-security)
- [Pagination module](/guide/modules/module-pagination)
- [Modules](./modules)
- [Store requirements](./store-requirements)
