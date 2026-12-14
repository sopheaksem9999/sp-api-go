---
title: "Store Requirements"
description: "What database setup sp-api-go needs: the application's db connection, PHP-compatible migrations, PostgreSQL typed binds and tenant context, cursor columns, and the queue and cache stores."
keywords:
  - database
  - migrations
  - postgresql
  - row level security
  - cursor
  - transaction
  - queue
---

# Store Requirements

## What exists today

`sp-api-go` has no store of its own. Every read and write goes through Laravel for Go's `db` package on the application's connection, so the driver is the host's choice:

- **SQLite**: the whole test suite runs on it (in memory).
- **PostgreSQL**: the primary production target. Tests run against PostgreSQL 18 when `SP_API_TEST_PG_URL` points at a throwaway database, including a live test as a non-owner role with two tenants.
- **MySQL/MariaDB**: supported through the driver, but the suite does not exercise it. Validate your own deployment.

Every write runs in `db.TransactionWithAttempts` (deadlocks and lock timeouts retry), nested service calls are savepoints, and a service write inside a host transaction rolls back with it. Triggers receive the transaction's context.

## Migrations

`migrate` runs the package migrations under their PHP names (`2024_01_01_000000_create_sp_attachments_tables`, `2025_01_27_000000_create_audit_logs_table`, `2026_05_13_000000_create_sp_permissions_tables`, and the others). Each step is guarded with `schema.HasTable`, `HasColumn` and `HasIndex`, and Laravel for Go's `migrations` table (`id`, `migration`, `batch`) is identical to PHP's. A database PHP already migrated records nothing new and changes no schema.

- Set `SP_API_ID_TYPE`, `SP_API_TENANT_COLUMN_TYPE` and the module switches to the PHP values before running `migrate` on a PHP database.
- Attachments are on by default, so an app with the default needs the three attachment tables.
- Migrations are forward-only. `migrate:status` lists PHP-only names as ran but not registered, which is expected.
- Your own tables are yours: the package never creates or alters them. `sp-api:generate-tables` writes `TableSchema` source from an existing database.

A cutover from PHP is: back up, point `DATABASE_URL` at the database, set the environment values above, run `migrate:status` and `migrate`, then `sp-api:validate` and `sp-api:list-tables`, compare RLS with `sp-api:enable-pgsql-rls --dry-run` if you use it, and switch traffic.

## Known behaviours

- Dates and timestamps of the main record are cast like PHP: `date` reads `Y-m-d`, timestamp types read ISO `2026-01-01T00:00:00.000000Z`. Rows inside an include keep the stored form. Cursor values come from the raw row.
- Booleans, integers and decimals are cast by the declared column type. Declare `ColumnInfo{DBType: ...}` with `Detail` on SQLite or MySQL columns (such as `date`) that the driver cannot tell apart.
- Unique, foreign-key and check violations answer `422` / `10004` under `errors.record` with a generic message.
- An upsert needs a unique index on `match_on`. Without one the database error is a `500` with a generic body.
- `aggregate=` returns raw database values: SQLite hands numbers, PostgreSQL hands `avg()` and `sum(numeric)` as text.

## If you use PostgreSQL

- **Typed binds.** Column types are read from `information_schema` once per table. Values bound to `uuid`, `json`, `jsonb`, `timestamptz`, `numeric` and `bigint` columns are cast (`CAST(? AS uuid)`), so PHP-created tables accept them. A value that cannot be cast (`id=eq.abc` on a uuid column) matches no row instead of raising a `500`.
- **Tenant context.** With `SP_ENABLE_TENANT_ID=true` the first statement of every transaction, reads included, runs `set_config('app.tenant_id', ..., true)`. The setting ends with the transaction. A blank tenant binds an empty string.
- **RLS policy.** `sp-api:enable-pgsql-rls` writes the policy with `NULLIF(current_setting('app.tenant_id', true), '')`; a policy of your own must use the same form, because casting the raw setting raises a cast error on a reused connection. The cast follows `SP_API_TENANT_COLUMN_TYPE` (`bigint` or `uuid` for such columns; the default `string` fails on a `bigint` column).
- **RLS is defence in depth.** The policy is enabled without `FORCE`, the owner and superusers bypass it, and a missing tenant setting sees every row. The application keeps its own tenant predicate. Connect as a non-owner role.
- **Timestamps.** A `timestamptz` column is read as UTC. The session is treated as UTC.

## Date and time

- **SQLite** compares dates as text. Store datetimes as fixed-precision UTC text so cursor order matches instant order.
- **MySQL and MariaDB**: keep the session time zone at UTC for `TIMESTAMP` columns. A Go-created database uses `datetime(6)` where PHP uses `timestamp`; PHP reads both.
- Keep timestamps in UTC when sharing tables with the PHP package.

## Cursor pagination

- Cursor columns should be `NOT NULL`. A cursor value the column cannot hold (a non-timestamp on a temporal column, a non-number on a number column) is treated as no cursor and returns the first page.
- Composite `c1.` tokens are emitted only when both the cursor value and the key are non-null.
- Run your list endpoints against the database you deploy to. The package's own keyset tests run on SQLite and PostgreSQL.

## Queue, cache and storage

- **Queue.** Audit, webhooks, async bulk and queued broadcasts are jobs. They need `queue:work` (`QUEUE_CONNECTION` is `database` with a `DATABASE_URL`, else `sync`). Jobs dispatched inside a write wait for its commit and are dropped on rollback.
- **Cache.** The query cache, rate limits, the cleanup schedule's overlap protection and the first-use token claims use the application's cache store. With more than one instance use a shared store (`database` or `redis`).
- **Files.** Attachments use the host's `storage` disks.

## Live tests

`SP_API_TEST_PG_URL` points the suite at a throwaway PostgreSQL database. Run the packages one at a time, because they share one database:

```bash
SP_API_TEST_PG_URL=postgres://... go test -p 1 ./...
```

## Related Docs

- [Modules](./modules)
- [Console commands](./console-commands)
- [Differences from PHP](./differences-from-php)
