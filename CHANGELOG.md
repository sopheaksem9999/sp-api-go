# Changelog

## Releasing

This repo has no release workflow and nothing here creates tags: the owner tags by hand.

1. Work on `develop`. Run `gofmt -l .` (empty), `go vet ./...` and `go test -race -count=1 ./...`; CI (`.github/workflows/ci.yml`) runs the same plus the PostgreSQL live tests.
2. On `develop`, rename `## Unreleased` below to `## [X.Y.Z] - date`, keep an empty `## Unreleased`, and commit `chore(release): X.Y.Z`.
3. Merge `develop` into `main` locally (`--no-ff`); never merge a feature branch straight into `main`.
4. The owner pushes `develop` and `main` and tags `main` as `vX.Y.Z` (for a pre-release, `vX.Y.Z-beta.N` on `develop`). Go modules are versioned by that tag alone; there is no version file.
5. The tag must match the module path (see the open decision below), or `go get` cannot resolve it.

### Open decision for the owner: module path and remote differ

`go.mod` declares `module github.com/sopheak/sp-api-go`, but the remote is `https://github.com/sopheaksem9999/sp-api-go`. `go get github.com/sopheak/sp-api-go` resolves through the `sopheak` GitHub account, not through the `sopheaksem9999` repository, so a tag pushed to the remote is not installable under the declared path. Either create the repository (or a redirect) under `github.com/sopheak/sp-api-go`, or change the module path to `github.com/sopheaksem9999/sp-api-go` (a breaking change for every import, to do before the first tag). This is not decided here: the module path is unchanged, and `sp-jwt-go` and the Rust counterpart should follow whichever is chosen.

## Unreleased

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

- Hidden columns in filters, sort, select and `group_by` are ignored like PHP; only `aggregate` and `cursor_column` on a hidden column answer `422`.
- Error envelopes always carry `errors` as an object; success envelopes carry no `message` key.
- The OpenAPI document is 3.0.3, like PHP.
- `docs/getting-started.md`: folder layout, the first-run flow `setup`, `generate-tables --dir`, `migrate`, `validate`, a quick start that is compiled by the test suite, and `/guide/...` links that point at the real pages of the PHP docs (SPAPI-157).
- Documented that `agent`, `boost` and `make-mcp-*` are PHP-only by design, because Laravel for Go has no Laravel Boost (SPAPI-158).
- `LICENSE` (MIT) and the CI workflow `.github/workflows/ci.yml`: gofmt, vet, `go test -race`, a coupling guard against `sp-jwt` dependencies, and the PostgreSQL live tests (SPAPI-160).
