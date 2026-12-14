# Project context

`sp-api-go` is a Laravel for Go package (`laravel.Package`) that ports the PHP package `sopheak/sp-laravel-api`: config-driven CRUD API, `{ success, error_code, data, meta }` envelope, tenancy, bulk/RPC, permissions, audit, webhooks, attachments, OpenAPI, realtime, MCP. Existing JS/Dart/Flutter clients must work unchanged.

- Stack: Go 1.27+ (`go 1.27.5` in `go.mod`), `go.laravel.com v0.3.0`, module `github.com/sopheaksem9999/sp-api-go`, package name `spapi`. DBs (SQLite, PostgreSQL, MySQL/MariaDB) through the framework's `db` and `schema` packages.
- Contract owners: `../sp-laravel-api` (PHP) and `../sp-nodejs/sp-laravel-api-js` (plus the Dart client). They beat the Go docs on any conflict.
- Spec: `../../docs/go/api-go/` (`README`, `non-breaking-client-contract`, `laravel-go-compat`). `laravel-go-compat.md` holds the verified framework answers, per-task findings and the deviations from PHP. Plans: `../../docs/superpowers/plans/`. CRM space: SPAPI.
- Sibling port: `../sp-api-rust` (same contract, same layout of docs). Auth pairs with `../sp-jwt-go`; the two packages do not import each other.
- Modules: no build tags. Each module is switched by an `SP_*` variable (see `docs/configuration.md`).
- Repo map: root `*.go` (`package.go`, `config.go`, `bulkjob.go`, `events.go`, `sinks.go`, `errors.go`), `schema/`, `query/`, `crud/`, `triggers/`, `access/`, `querycache/`, `envelope/`, `events/`, `handlers/`, `modules/{bulk,rpc,attachments,audit,webhooks,realtime,openapi,exporters,mcp}`, `migrations/`, `commands/`, `internal/testapp` (test app and contract server).
- Host wiring: list `spapi.New(func(r *spapi.Registry){...})` in `laravel.Options.Packages`; register tables, triggers, RPC functions, `Authorizer` and `Principals` on the `Registry`.
