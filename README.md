# sp-api-go

Config-driven REST API package for [Laravel for Go](https://laravel.com/go/docs/installation): declarative `TableSchema` CRUD endpoints, standardized response envelopes, multi-tenant isolation, PostgREST-style filtering, cursor keyset pagination, bulk/RPC operations, OpenAPI 3.0.3 + Scalar UI, permissions/RLS, audit logs, webhooks, attachments, realtime broadcasts, and MCP tools.

It is the Go counterpart of [`sopheak/sp-laravel-api`](https://packagist.org/packages/sopheak/sp-laravel-api) and speaks the same wire contract, so the existing JavaScript, Dart, and Flutter client SDKs work against both backends.

- **Module:** `github.com/sopheaksem9999/sp-api-go`
- **Repository:** [github.com/sopheaksem9999/sp-api-go](https://github.com/sopheaksem9999/sp-api-go)
- **PHP package (contract owner):** [packagist.org/packages/sopheak/sp-laravel-api](https://packagist.org/packages/sopheak/sp-laravel-api)
- **Rust counterpart:** [github.com/sopheaksem9999/sp-api-rust](https://github.com/sopheaksem9999/sp-api-rust)
- **JavaScript / TypeScript SDK:** [`@sokpheak/sp-laravel-api`](https://www.npmjs.com/package/@sokpheak/sp-laravel-api)
- **Dart / Flutter SDK:** [`sp_laravel_api`](https://pub.dev/packages/sp_laravel_api)

---

## Requirements

- **Go:** 1.27+
- **Laravel for Go:** `go.laravel.com v0.3.0` (beta, `0.x`: pin the exact version and re-check on every upgrade)

## Installation

```bash
go get github.com/sopheaksem9999/sp-api-go
```

`go get` resolves a released version (a `vX.Y.Z` tag created by the release workflow). To try an unreleased commit from a checkout, use a `replace` directive in your application's `go.mod`:

```go
require github.com/sopheaksem9999/sp-api-go v0.0.0

replace github.com/sopheaksem9999/sp-api-go => ../sp-api-go
```

The database is the application's own connection (SQLite, PostgreSQL, MySQL/MariaDB through Laravel for Go). The package ships PHP-named migrations that are no-ops on a database PHP already migrated. There are no build tags or feature flags: every module is compiled in and switched by an environment variable.

### Modules

| Module | Switch | Default | What it provides |
|---|---|---|---|
| CRUD | built in | on | `TableSchema` registry, `GET`/`POST`/`PUT`/`PATCH`/`DELETE`, soft delete/restore/force delete, atomic `upsert`, nested writes, optimistic concurrency (`If-Match`, `409`) |
| Bulk and RPC | `SP_BULK_OPERATIONS` | on | `/bulk` and typed bulk routes (`SP_API_BULK_MAX`), `async=1` queueing, global, table and record RPC functions |
| OpenAPI and exporters | `SP_LARAVEL_API_DOCS_ENABLED` | on | OpenAPI 3.0.3, `llms.txt`, Scalar UI, `sp-api:export-openapi`, `sp-api:export-bruno`, `sp-api:export-postman` |
| Attachments | `SP_ATTACHMENTS_ENABLED` | on | Uploads, folders, direct (presigned) and multipart upload, byte-range reads, image resizing |
| Permissions | `SP_PERMISSIONS_ENABLED` | off | Roles/permissions tables, own-records (`viewOwn`) scoping, Postgres RLS helper |
| Audit | `SP_LARAVEL_API_AUDIT_LOG_ENABLED` | off | `sp_audit_logs` with old/new diffs, queue job, retention command |
| Webhooks | `SP_LARAVEL_API_WEBHOOKS_ENABLED` | off | HMAC-signed outgoing deliveries, SSRF guard, retries, per-tenant fairness |
| Realtime | `SP_BROADCAST_EVENTS` | off | Reverb/Pusher broadcasts of record events |
| Query cache | `SP_LARAVEL_API_CACHE_API` | off | Versioned per-table cache, each table opts in |
| MCP | `SP_API_MCP_ENABLED`, `SP_RECORD_MCP_ENABLED` | off | Schema and data servers over HTTP, stdio via `sp-api:mcp`, attachment tools |

---

## Quick Start

Define your tables and list the package in your application's options:

```go
import (
    spapi "github.com/sopheaksem9999/sp-api-go"
    "github.com/sopheaksem9999/sp-api-go/schema"
    laravel "go.laravel.com"
)

func Options() laravel.Options {
    return laravel.Options{
        Packages: []laravel.Package{
            spapi.New(func(r *spapi.Registry) {
                r.RegisterTable(
                    schema.NewTable("customers").
                        Column("name", schema.TypeText).
                        Column("total", schema.TypeNumber).
                        Searchable("name").
                        SoftDeletes(true),
                )
            }),
        },
    }
}
```

Relations use `schema.HasMany(name, table, foreignKey)`, `BelongsTo`, `HasOne` and `BelongsToMany`; hidden columns, tenant column, version column, and own-records scoping are configured via builder methods on `TableSchema`.

Validate and run migrations in your application:

```bash
go run . sp-api:setup                          # explains the environment keys, the layout and next steps
go run . sp-api:generate-tables --dir tables   # optional: one file per table already in the database
go run . migrate
go run . sp-api:validate                       # validates configuration, database and registered tables
```

Recommended layout: one `tables/<name>_table.go` per table with a `Register<Name>(r *spapi.Registry)` function, and a generated `tables/register_all.go` (`RegisterAll`) that you pass to `spapi.New`. `sp-api:make-table` and `sp-api:generate-tables --dir` write both. See `docs/getting-started.md`.

### Dynamic Endpoints

For each registered table, `sp-api-go` mounts the standard REST routes under your configured API prefix (`SP_API_PREFIX`, default `api/v1`):

| Method | Endpoint | Description |
|---|---|---|
| `GET` | `/{table}` | List with filtering, sorting, cursor pagination, aggregates, and `with=` includes |
| `GET` | `/{table}/{id}` | Retrieve one record |
| `POST` | `/{table}` | Create |
| `PUT` / `PATCH` | `/{table}/{id}` | Update (honours `If-Match`) |
| `DELETE` | `/{table}/{id}` | Delete (soft delete when enabled) |
| `POST` | `/{table}/upsert` | Atomically insert or update |
| `POST` | `/{table}/bulk` | Mixed batch operations |

### Querying & Response Envelope

```bash
curl "https://api.example.com/api/v1/customers?status=eq.active&order=desc&per_page=15" \
  -H "Authorization: Bearer <token>" \
  -H "X-Tenant-ID: tenant-123"
```

```json
{
  "success": true,
  "error_code": 0,
  "data": [{ "id": 101, "name": "Acme Corp" }],
  "meta": {
    "cursor": null,
    "next_cursor": null,
    "total": 1,
    "direction": "desc"
  }
}
```

Pagination is cursor-only (passing `page` is rejected with `422` / error code `10004`).

---

## Console Commands (`sp-api:*`)

| Command | Description |
|---|---|
| `sp-api:setup` | Explain the environment keys and next steps (publishes nothing) |
| `sp-api:validate` | Validate configuration, database, migrations and registered tables |
| `sp-api:list-tables` | List registered tables |
| `sp-api:make-table` | Write a table stub `tables/<name>_table.go` and refresh `register_all.go` |
| `sp-api:generate-tables` | Inspect the database schema and generate `TableSchema` Go source (stdout, `--output`, or one file per table with `--dir`) |
| `sp-api:cache:status` | Inspect query cache namespace versions |
| `sp-api:enable-pgsql-rls` | Enable PostgreSQL row-level security policies |
| `sp-api:export-openapi` | Export the OpenAPI 3.0.3 specification |
| `sp-api:export-bruno` | Export a Bruno API client collection |
| `sp-api:export-postman` | Export a Postman API client collection |
| `sp-api:mcp` | Run the MCP server over stdio |
| `sp-api:clean-audit-logs` | Delete audit log rows past retention |
| `sp-api:clean-temp-attachments` | Delete expired temporary attachments |
| `sp-api:clean-webhook-deliveries` | Delete old webhook delivery rows |

The three `clean-*` commands are also scheduled daily. Every command also answers to its PHP name `sp-laravel-api:*`.

---

## Docs UI Settings

| Variable | Default | Meaning |
|---|---|---|
| `SP_LARAVEL_API_DOCS_ENABLED` | `true` | Set `false` to omit `/{api}/docs/*` and `/api-docs*` |
| `SP_LARAVEL_API_DOCS_PRIVATE` | `false` | Require authentication for `/api-docs/openapi.json` and return `404` for `/{api}/docs/*` |
| `SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS` | `false` | Dev/test only: allow docs login against loopback/private IPs (`APP_ENV=local\|testing`) |
| `SP_LARAVEL_API_DOCS_ALLOW_PRIVATE_IPS_IN_PRODUCTION` | `false` | Explicit opt-in to allow private-IP docs login outside local/testing |

Other modules (audit, attachments, webhooks, MCP, realtime, cache) are configured with `SP_*` environment variables, most of them with the same names as `sopheak/sp-laravel-api`.

---

## Notes & Host Responsibilities

- **Authentication:** the package imports no auth module. The host supplies the caller with `Registry.Principals` (or `crud.WithActor` in middleware) and permissions with `Registry.Authorizer` or the built-in `sp_permissions` tables. `sp-jwt-go` plugs in from the host.
- **Queue worker:** audit, webhooks, async bulk and queued broadcasts are Laravel for Go jobs. Run `queue:work`, or set `QUEUE_CONNECTION=sync`.
- **Attachments:** use the host's `storage` disks. S3 multipart upload needs explicit keys on the disk (or `AWS_*` variables).
- **MCP over HTTP:** rejects cross-origin browser requests unless listed in `SP_MCP_ALLOWED_ORIGINS`.

---

## License

MIT, see [`LICENSE`](LICENSE).
