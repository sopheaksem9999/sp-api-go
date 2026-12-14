---
title: "Tables and Schema"
description: "Declare tables, columns, relations and per-table switches with the TableSchema builder, and the routes each table gets."
keywords:
  - TableSchema
  - schema.NewTable
  - relations
  - soft deletes
  - routes
  - tenant column
---

# Tables and Schema

Every API table is a `schema.TableSchema` registered through `spapi.New`. The package owns routing, filtering and the envelope; you own the schema. Builder methods mutate and return the schema, so build it once at startup.

## Columns and options

```go
import "github.com/sopheaksem9999/sp-api-go/schema"

schema.NewTable("customers").
    Column("name", schema.TypeText).
    Column("total", schema.TypeNumber).
    Searchable("name").
    Required("name").
    SoftDeletes(true)
```

`NewTable` defaults the primary key to `id` (`schema.IDInt`; use `IDType(schema.IDUUID)` for UUID keys). Column types are families: `TypeText`, `TypeNumber`, `TypeTemporal`, `TypeBoolean`, `TypeJSON`, `TypeUUID`, `TypeArray`, `TypeRange` and `TypeOther`. Writes use the declared columns: an undeclared payload key is `422`, and reads select only declared, non-hidden columns.

Other builder methods cover `Hidden`, `TenantColumn`, `VersionColumn` (optimistic concurrency), `Userstamps`, `Filterable`, `Sortable`, `ReadOnly`, `OverrideTimestamps`, `OwnerColumn` (own-records scoping), `PmsName` and `Permissions`. Without `Filterable` or `Sortable`, every declared non-hidden column is allowed.

Per-table switches that other pages refer to:

| Switch | Effect |
| --- | --- |
| `MCP(true)` / `MCP(false)` | Opt a table in or out of the MCP tools |
| `MCPActions` | Narrow the actions MCP agents are told about |
| `DisableBroadcast(true)` | Never publish realtime events for the table |
| `Cache(true, ttlSeconds)` | Opt in to the query cache (it is off by default) |
| `BulkOperations(false)` | Turn the bulk routes off for the table (`404`) |
| `AuthRead(false)` / `AuthWrite(false)` / `Public()` | Make reads, writes or both public (both require authentication by default) |
| `Disable("create", "update", "delete", "restore")` | Turn write actions off for everyone (`403`) |

## Relations

```go
schema.NewTable("customers").
    Relation(schema.HasMany("comments", "comments", "customer_id"))
```

The constructors are `BelongsTo(name, table, foreignKey)`, `HasOne`, `HasMany` and `BelongsToMany(name, table, pivot, foreignPivotKey, relatedPivotKey)`. Includes (`with=comments`) and relation filters (`comments.body=eq.x`) work on these kinds. `hasManyThrough` and morph relations are not ported.

## Routes per table

| Method | Endpoint | Description |
| --- | --- | --- |
| `GET` | `/{table}` | List with filters, sorting, cursor pagination, aggregates and includes |
| `GET` | `/{table}/{id}` | Retrieve one record |
| `POST` | `/{table}` | Create |
| `PUT` / `PATCH` | `/{table}/{id}` | Update; honours `If-Match` and answers `409` on a version mismatch |
| `DELETE` | `/{table}/{id}` | Delete, soft when enabled |
| `POST` | `/{table}/upsert` | Insert or update atomically (`match_on`) |
| `POST` | `/{table}/bulk` | Mixed batch operations (limit `SP_API_BULK_MAX`) |

Soft-deleted tables also get `POST /{table}/{id}/restore` and `DELETE /{table}/{id}/force`. Typed bulk routes live under `/{table}/bulk/{create|update|delete|upsert}`. The names `docs`, `mcp` and the RPC prefix are reserved and never read as a table.

## Cursor columns

Cursor pagination is keyset based and byte-compatible with PHP `c1.` tokens. The default order and cursor column is `created_at` when the table has it as sortable, otherwise the primary key. Declare `created_at` and `updated_at` yourself: they are not added automatically. A `cursor_column` must be a known, non-hidden, sortable column, otherwise `422`.

## Record triggers

Register host lifecycle hooks on any table through the `Registry`:

```go
r.RecordTrigger("plans", &PlanTrigger{})
```

Triggers implement `triggers.RecordTrigger` (embed `triggers.Base` to skip hooks) and run inside the write transaction in registration order. Each hook receives a `TriggerContext` (`Table`, `ActorID`, `TenantID`, `Current` row before update, delete or restore) and the context that carries the transaction, so host `db` calls made with it commit or roll back with the write. Returning an `*envelope.Error` sends it to the client; any other error rolls back with a generic `500`. Triggers do not run for upsert or for nested child writes.

## Publishing events outside CRUD routes

When an RPC handler or application service writes directly with SQL, call `spapi.From(ctx).PublishEvent(...)` (or `PublishEventWithoutAudit`, or `PublishEvents`) with the transaction context. The cache bump, audit job, webhook job, broadcast and `RecordMutated` event are then held until the outermost commit and dropped on rollback.

## Related Docs

- [Apply request filters](/guide/api/api-apply-request-filters)
- [Filter operators](/guide/api/api-filter-operators)
- [CRUD operations](/guide/api/api-crud-operations)
- [Record tenancy](/guide/records/record-tenancy)
