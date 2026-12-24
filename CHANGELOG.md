# Changelog

## Releasing

Releases are automated by `.github/workflows/release.yml`; nothing is tagged by hand. The module path `github.com/sopheaksem9999/sp-api-go` matches the GitHub remote, so `go get` resolves a released tag.

- On a push to `main` the workflow runs gofmt, `go vet` and `go test -race`, then reads the version from the first `## [X.Y.Z]` heading in this file, creates the tag `vX.Y.Z` and a GitHub Release with that section as notes. If the tag already exists it does nothing.
- On a push to `develop` it creates a `vX.Y.Z-beta.N` pre-release.

Steps:

1. Work on `develop`. Run `gofmt -l .` (empty), `go vet ./...` and `go test -race -count=1 ./...`; CI (`.github/workflows/ci.yml`) runs the same plus the PostgreSQL live tests.
2. On `develop`, rename `## Unreleased` below to `## [X.Y.Z] - date`, keep an empty `## Unreleased` above it, and commit `chore(release): X.Y.Z`.
3. Merge `develop` into `main` locally (`--no-ff`); never merge a feature branch straight into `main`.
4. Push `main` (and `develop`). The workflow creates the tag and the release. Never create a tag by hand, never move or delete a tag, never force-push.

## Unreleased

## [0.5.0] - 2026-12-24

### Added

- **MCP attachment folders, move and delete** (SPAPI-181, SPAPI-182). `attachment_folder_list`, `attachment_folder_create`, `attachment_move` and `attachment_delete`, and `replace_old` on `attachment_upload` for folder uploads (same folder and file name; linked files are kept). `attachment_delete` is permanent unless `SP_ATTACHMENTS_SOFT_DELETES` is on, and needs `unlink` access from the record authorizer to every linked record.

## [0.4.0] - 2026-12-22

### Added

- **MCP OAuth 2.1 protected resource** (SPAPI-175). `SP_MCP_OAUTH_*` serves RFC 9728 metadata and puts `resource_metadata` challenges on `401` and `insufficient_scope` on `403` of the data endpoints.
- **Tool allowlist and granted tenant set** on `mcp.Principal` (`AllowedTools`, `Tenants`, `sp_api_list_granted_tenants`). Unkeyed `mcp.Principal` literals no longer compile.

### Changed

- `initialize` negotiates the MCP protocol version (`2024-11-05` to `2025-11-25`); a client that names none still gets `2024-11-05`.
- A notification-only `POST` answers `202` instead of `204`.

## [0.3.0] - 2026-12-15

### Added

- **Trash (soft deletes) for attachments** (SPAPI-171). `SP_ATTACHMENTS_SOFT_DELETES=true` (or `attachments.TablesWith(tenant, uuid, true)`) turns soft deletes on for `sp_attachments` and `sp_attachment_folders`, which then need a host-owned `deleted_at` column. Trashed rows are hidden from every read: lists, folders, record-linked lists (a link to a trashed attachment is dropped), `view`, `download` and `preview` (404), `Core.Find` and linking. A trashed attachment keeps its stored file for restore; only a force delete removes it. Temp-file cleanup and `replace_old` remove rows permanently. `crud.RowsQuery` now hides trashed rows unless `IncludeTrashed` is set. Off by default, so existing hosts are unchanged.

## [0.2.1] - 2026-12-14

### Fixed

- Fixed PostgreSQL 18 CI fixtures. The row-level security test provisions a temporary authenticated login, the MCP invoice fixture picks its DDL by dialect, and stdio and tenant-isolation checks avoid overlapping transactions on the shared PostgreSQL fixture.

## [0.2.0] - 2026-12-14

### Added

- **Read plans for Data MCP over HTTP and stdio** (SPAPI-168). Opt in to `sp_api_run_plan` with an explicit allowlist of generated record reads. Version 1 lets later steps use earlier results and return a value, projection, count, or grouped count. Each read uses the current caller and tenant, shares the principal rate limit, and is bounded by the configured row, time, and output limits. Counts from incomplete reads are marked incomplete.

## [0.1.0] - 2026-12-14

### Added

- Core (Tasks 1-4): `spapi.New`, `Register`, `Config` read from `SP_*`, fail-closed startup checks that name the setting and never its value, the `{ success, error_code, data, meta }` envelope with error codes `10000`-`10016` and `Errors.Render`, the `X-Tenant-ID` middleware, the PostgREST filter parser compiled onto `db.Query`, cursor pagination with PHP `c1.` tokens, CRUD, `upsert`, `restore`, `force`, optimistic concurrency (`If-Match`, `expected_version`), nested writes, bulk and RPC.
- PostgreSQL (Task 5): typed binds, per-transaction tenant context, `NULLIF(current_setting('app.tenant_id', true), '')` RLS policies and `access.EnableRLSStatements`.
- Access and events (Task 6): `Authorizer`, own-records (`viewOwn`) scoping, built-in `sp_permissions` / `sp_roles`, transactional `RecordTrigger` hooks, `RecordMutated`, `PublishEvent`.
- Includes, query cache, audit, webhooks and realtime (Task 7): `with=` includes, versioned query cache, audit job `sp-api.audit.write` with `stats`, `field-timeline` and `field-stats`, webhook job `sp-api.webhook.deliver` with HMAC signing and SSRF guard, tenant channel broadcasts.
- OpenAPI 3.0.3, `llms.txt`, Scalar UI, docs login and Bruno/Postman exporters (Task 8).
- Attachments (Task 9): context-free core with HTTP functions, direct and multipart upload, range reads, resizing, folders and links.
- MCP (Task 10): JSON-RPC 2.0 server over HTTP and stdio (`sp-api:mcp`), schema and data servers, six attachment tools (`SP_MCP_ATTACHMENTS`), shared vector fixture.
- Cutover (Task 11): the PHP-named migrations (`migrations.All`, guarded so they change nothing on a PHP-migrated database), the `sp-api:*` commands and the daily cleanup schedule.
- PHP parity batches (SPAPI-116): `aggregate=` and `group_by=` on lists, `async=1` / `X-Async-Process` bulk (202), PHP response casts for dates, booleans, integers and decimals, `sp_attachments` reads carrying `url`, `download_url` and `preview_url`, relation filters and nested writes scoped by `viewOwn`, opt-in `SP_PERMISSION_TENANT_SCOPED` and `SP_PERMISSIONS_MODEL_TYPE`, WebP resize, `AWS_*` fallback for S3 multipart.

- Every command also answers to its PHP name `sp-laravel-api:*`, and `sp-api:generate-tables` to PHP's `generate-all-configs` and `generate-record-tables-from-db` names (SPAPI-156).

- `sp-api:make-table` (PHP `sp-api:record`, with its aliases) writes a table stub `tables/NAME_table.go`; `sp-api:generate-tables --dir` writes one file per table; both write or refresh a generated `register_all.go` with `RegisterAll` (opt out with `--no-register-all`); `sp-api:setup` prints the recommended layout (SPAPI-154).

- `examples/quickstart` (the compiled quick start of the guide) and `internal/doccheck` (guide links and anchors) with tests (SPAPI-157).

### Changed

- The module path is `github.com/sopheaksem9999/sp-api-go` (matches the GitHub remote) and releases are automated by `.github/workflows/release.yml`.
- Hidden columns in filters, sort, select and `group_by` are ignored like PHP; only `aggregate` and `cursor_column` on a hidden column answer `422`.
- Error envelopes always carry `errors` as an object; success envelopes carry no `message` key.
- The OpenAPI document is 3.0.3, like PHP.
- `docs/getting-started.md`: folder layout, the first-run flow `setup`, `generate-tables --dir`, `migrate`, `validate`, a quick start that is compiled by the test suite, and `/guide/...` links that point at the real pages of the PHP docs (SPAPI-157).
- Documented that `agent`, `boost` and `make-mcp-*` are PHP-only by design, because Laravel for Go has no Laravel Boost (SPAPI-158).
- `LICENSE` (MIT) and the CI workflow `.github/workflows/ci.yml`: gofmt, vet, `go test -race`, a coupling guard against `sp-jwt` dependencies, and the PostgreSQL live tests (SPAPI-160).
