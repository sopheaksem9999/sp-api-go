---
title: "Console Commands"
description: "The sp-api:* console commands of sp-api-go: setup, validate, export, cleanup, RLS and the MCP stdio server."
keywords:
  - console commands
  - sp-api
  - validate
  - export openapi
  - clean audit logs
  - mcp stdio
---

# Console Commands

The package registers these commands. Each is also registered under its PHP name `sp-laravel-api:*` with the same flags, output and exit codes, so existing runbooks and cron entries keep working (see [Aliases](#aliases)). Output names settings, tables and counts, never environment values, connection strings or tokens.

Examples use `go run .` as the console entry point; use whatever starts your application's console.

| Command | Description |
| --- | --- |
| `sp-api:setup [--force]` | Explains the environment keys and next steps. Publishes nothing; `--force` is accepted and ignored |
| `sp-api:validate [--fix]` | Checks configuration, database, migrations and registered tables. Exit code `1` on errors; `--fix` is accepted and ignored |
| `sp-api:list-tables [--source all\|file\|attributes]` | Lists the registered tables (Go tables are registered in code, so `file`; `attributes` is always empty) |
| `sp-api:generate-tables [--table T] [--output FILE] [--force]` | Writes `TableSchema` Go source for database tables that are not registered |
| `sp-api:export-openapi [--output FILE] [--format json\|yaml] [--pretty]` | Writes the OpenAPI 3.0.3 specification (default `openapi-schema.json`) |
| `sp-api:export-bruno [--output DIR] [--regen T,...\|all] [--force] [--dry-run]` | Exports a Bruno collection (default `api-client/bruno`) |
| `sp-api:export-postman [--output FILE] [--regen T,...\|all] [--force] [--dry-run]` | Exports a Postman collection (default `api-client/postman/collection.json`) |
| `sp-api:clean-audit-logs` | Deletes audit rows past retention |
| `sp-api:clean-temp-attachments [--minutes N]` | Deletes expired temporary attachments |
| `sp-api:clean-webhook-deliveries` | Deletes old delivery rows (Go-only) |
| `sp-api:cache:status [table] [--tenant ID]` | Shows query cache namespace versions, plus the tenant you pass |
| `sp-api:enable-pgsql-rls [--dry-run] [--table T]` | Enables Postgres row level security policies (refuses other databases) |
| `sp-api:mcp [--principal ID] [--tenant ID] [--schema-only]` | Runs the MCP server over stdio |

## Aliases

| Command | Also answers to |
| --- | --- |
| `sp-api:setup` | `sp-laravel-api:setup` |
| `sp-api:validate` | `sp-laravel-api:validate` |
| `sp-api:list-tables` | `sp-laravel-api:list-tables` |
| `sp-api:generate-tables` | `sp-laravel-api:generate-tables`, `sp-api:generate-all-configs`, `sp-laravel-api:generate-all-configs`, `sp-api:generate-record-tables-from-db`, `sp-laravel-api:generate-record-tables-from-db` |
| `sp-api:export-openapi` | `sp-laravel-api:export-openapi` |
| `sp-api:export-bruno` | `sp-laravel-api:export-bruno` |
| `sp-api:export-postman` | `sp-laravel-api:export-postman` |
| `sp-api:clean-audit-logs` | `sp-laravel-api:clean-audit-logs` |
| `sp-api:clean-temp-attachments` | `sp-laravel-api:clean-temp-attachments` |
| `sp-api:enable-pgsql-rls` | `sp-laravel-api:enable-pgsql-rls` |
| `sp-api:cache:status` | `sp-laravel-api:cache:status` |
| `sp-api:mcp` | `sp-laravel-api:mcp` |

`sp-api:clean-webhook-deliveries` has no alias: the PHP package has no such command.

## Validate

`sp-api:validate` prints `[ok]`, `[info]`, `[warn]` and `[error]` lines and a summary. It checks the settings, the database connection and driver, the migrations table and pending package migrations, the tables of the enabled modules, PostgreSQL row-level security on tenant tables, and that registered tables and relations are consistent. It also reports when:

- audit retention is `0` (entries are kept forever)
- `SP_LARAVEL_API_AUDIT_LOG_ARCHIVE_ENABLED` is on, which is not ported
- `SP_BROADCAST_TABLES` lists a table that is not registered
- a tenant table has no active RLS policy on PostgreSQL

It exits `1` only on errors. It does not compare columns or indexes of your own tables with the database.

## Retention commands

```bash
go run . sp-api:clean-audit-logs --dry-run
go run . sp-api:clean-audit-logs --days 90 --batch-size 500
go run . sp-api:clean-webhook-deliveries --dry-run
```

The audit and webhook commands accept `--dry-run`, `--force`, `--days N` and `--batch-size N` (default `1000`). Without `--force` they ask before deleting (a non-interactive run must pass `--force` or `--dry-run`). `--days` overrides the retention setting; a zero or missing retention is an error. They cover all tenants and delete in batches by key, with raw deletes, so no record events fire and the query cache is not bumped. A command refuses when its module is off, and `sp-api:clean-audit-logs` refuses when audit archiving is on.

The three cleanups are scheduled daily with `--force`, one after another and without overlapping. A task whose module is off or whose retention is `0` is skipped. Run `schedule:work`, or `schedule:run` every minute from cron. Overlap protection needs a shared `CACHE_STORE`.

## PostgreSQL RLS

`sp-api:enable-pgsql-rls` accepts `--dry-run` and repeated `--table`. It refuses non-PostgreSQL connections and prints or runs the statements for every tenant-scoped table. It runs `ENABLE ROW LEVEL SECURITY` and never `FORCE ROW LEVEL SECURITY`; see [Store requirements](./store-requirements) for what that means. The cast follows `SP_API_TENANT_COLUMN_TYPE`.

## MCP over stdio

```bash
go run . sp-api:mcp --principal user-42 --tenant tenant-123
go run . sp-api:mcp --schema-only
```

The data server needs `--principal`. `--tenant` sets the tenant and `--schema-only` serves only the schema tools. Diagnostics go to standard error.

## Not ported

The PHP `make:*` generators (`MakeRecordTable`, `MakeMcpClass`), `boost`, `agent` setup, the column sync (`SyncRecordColumns`) and `MigrateFromLegacy` commands have no Go counterpart. See [Differences from PHP](./differences-from-php).

## Related Docs

- [Configuration](./configuration)
- [Modules](./modules)
