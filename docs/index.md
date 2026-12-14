---
title: "SP API for Go"
description: "Overview of sp-api-go, the Laravel for Go edition of sp-laravel-api: same envelope, filters, tenancy and client SDKs, with a Go-first setup."
keywords:
  - sp-api-go
  - laravel for go
  - go api
  - dynamic crud
  - wire compatible
---

# SP API for Go

`sp-api-go` is the [Laravel for Go](https://laravel.com/go/docs/installation) edition of `sopheak/sp-laravel-api`. You declare table schemas in Go and the package serves the same config-driven REST API as the PHP package: the response envelope, PostgREST-style filters, cursor pagination, tenant isolation, audit, webhooks, attachments, realtime, OpenAPI and MCP.

The same JavaScript, Dart and Flutter clients work against the PHP and the Go backend. The PHP package and the JS client own the contract. Where the Go package differs, the difference is listed in [Differences from PHP](./differences-from-php).

::: warning Preview
This guide documents the development checkout. It targets Go 1.27+ and `go.laravel.com v0.3.0`, which is in beta (`0.x`). Pin the exact framework version and use a local checkout of the module when following the examples. Releases are tagged by `.github/workflows/release.yml` from `CHANGELOG.md`; until the first tag exists, use a local checkout.
:::

## PHP and Go at a glance

| Topic | PHP (`sp-laravel-api`) | Go (`sp-api-go`) |
| --- | --- | --- |
| Tables | Config arrays, attributes or the `record` command |  `schema.NewTable` builder registered through `spapi.New` |
| Envelope | `{ success, error_code, data, meta }` | Same |
| Filters and includes | PostgREST-style operators | Same |
| Pagination | Offset and cursor | Cursor only (`page` is `422`) |
| Tenancy | `X-Tenant-ID` | Same |
| Console prefix | `sp-laravel-api:` | `sp-api:` (the `sp-laravel-api:` names still work as aliases) |
| Environment keys | `SP_LARAVEL_API_*` | Mix of `SP_API_*`, `SP_*` and the PHP names, kept where PHP has them |
| Module switches | Config flags | Environment variables, no build tags |
| Database | Eloquent / database | The application's `db` connection (SQLite, PostgreSQL, MySQL/MariaDB) |

## The shared contract

These pages are not repeated here. They describe both backends:

- Request filters and operators: [Apply request filters](/guide/api/api-apply-request-filters), [Filter operators](/guide/api/api-filter-operators)
- Pagination and cursors: [Pagination module](/guide/modules/module-pagination)
- Errors and the error-code taxonomy: [Error responses](/guide/api/api-errors-rate-security)
- Tenancy and the `X-Tenant-ID` header: [Record tenancy](/guide/records/record-tenancy)
- CRUD, bulk and nested writes: [CRUD operations](/guide/api/api-crud-operations)
- Client SDKs for JavaScript, Dart and Flutter: [Client SDKs](/sp-laravel-api-front)

## Where to go next

1. [Getting started](./getting-started): requirements, install and the first table.
2. [Tables and schema](./tables-and-schema): columns, relations and per-table switches.
3. [Configuration](./configuration): every environment key.
4. [Console commands](./console-commands): the `sp-api:*` commands.
5. [Modules](./modules): permissions, audit, webhooks, attachments, realtime, OpenAPI and MCP.
6. [Store requirements](./store-requirements) and [Differences from PHP](./differences-from-php).

Your app owns authentication, the user model and the choice of database driver.

## Related Docs

- [PHP package architecture](/getting-started/architecture)
- [Differences from PHP](./differences-from-php)
