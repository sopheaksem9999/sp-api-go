---
title: "Getting Started"
description: "Requirements, install, package registration and the first table for sp-api-go."
keywords:
  - install
  - go get
  - package registration
  - table schema
  - setup
---

# Getting Started

## Requirements

- Go 1.27 or newer
- `go.laravel.com v0.3.0` (beta)
- A database driver registered in your Laravel for Go application: SQLite, PostgreSQL or MySQL/MariaDB

## Install

Add the module to your application:

```bash
go get github.com/sopheaksem9999/sp-api-go
```

`go get` installs a tagged version. To try an unreleased commit from a checkout, use a `replace` directive:

```go
// go.mod of the host application
require github.com/sopheaksem9999/sp-api-go v0.0.0

replace github.com/sopheaksem9999/sp-api-go => ../sp-api-go
```

There are no build tags or feature flags. Every module is compiled in and switched by an environment variable (see [Modules](./modules)). The package uses the application's database connection.

## Register the package

Define a table in code and list the package in your application's options. This is `examples/quickstart/quickstart.go`, which the test suite compiles:

```go
import (
	laravel "go.laravel.com"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Options lists the package and registers one table.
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

`Register` reads configuration only. A duplicate table, an invalid setting or a weak MCP token stops startup with an error that names the setting, never its value.

## Folder layout

Keep one file per table and one generated file that registers them all:

```text
tables/
  customers_table.go   func RegisterCustomers(r *spapi.Registry)
  register_all.go      func RegisterAll(r *spapi.Registry)  // generated, do not edit
main.go                spapi.New(tables.RegisterAll)
```

Create the files with the console instead of by hand:

```bash
go run . sp-api:make-table customers --tenant --soft-deletes   # a stub for a new table
go run . sp-api:generate-tables --dir tables                    # one file per existing database table
```

Both refresh `tables/register_all.go`. See [Console commands](./console-commands#scaffolding-tables).

## First run

```bash
go run . sp-api:setup                          # explains the environment keys, the layout and the next steps
go run . sp-api:generate-tables --dir tables   # optional: one file per table already in the database
go run . migrate                               # applies the package migrations
go run . sp-api:validate                       # checks configuration, database and tables
```

Replace `go run .` with however you start your application's console. `sp-api:setup` publishes nothing: configuration comes from the environment and migrations come from the package. For a new table without a database yet, use `sp-api:make-table` and write the migration yourself. On a database the PHP package already migrated, `migrate` changes nothing. Pass `tables.RegisterAll` to `spapi.New` once the `tables/` files exist (see [Folder layout](#folder-layout)).

Audit, webhooks, async bulk and queued broadcasts are queue jobs. Run `queue:work`, or set `QUEUE_CONNECTION=sync` in development.

## Make a first request

For a registered table the package serves the same routes as the PHP package, under your API prefix (`SP_API_PREFIX`, default `api/v1`). Authentication is yours: supply the caller with `Registry.Principals` or mark a table `Public()`.

```bash
curl "https://api.example.com/api/v1/customers?order=desc&per_page=15" \
  -H "Authorization: Bearer <token>" \
  -H "X-Tenant-ID: tenant-123"
```

```json
{
  "success": true,
  "error_code": 0,
  "data": [{ "id": 101, "name": "Acme Corp" }],
  "meta": { "cursor": null, "next_cursor": null, "total": 1, "direction": "desc" }
}
```

Pagination is cursor only. Sending `page` is rejected with `422` and `error_code` `10004`.

## Related Docs

- [Tables and schema](./tables-and-schema)
- [Configuration](./configuration)
- [Error responses](/guide/api/api-errors-rate-security)
- [Pagination module](/guide/modules/module-pagination)
