# Coding standards

- Go 1.27+, `gofmt` clean, `go vet ./...` clean. Return errors, wrap with context; no `panic` on request paths. Error text names config keys, never values.
- TDD: failing test first. Tests sit next to the code (`*_test.go`); app-level tests use `laraveltest` through `internal/testapp`. Assert on envelope shape and `error_code`, not just status.
- Behavior parity beats elegance: check the PHP implementation and JS client before choosing semantics. Record deliberate deviations in `../../docs/go/api-go/laravel-go-compat.md` and mark client-visible ones.
- Security: never leak hidden or forbidden columns in errors (409 bodies, 422 messages); never trust client-supplied identity headers; no SQL or path in a 500 body; harness-only code stays under `internal/testapp`.
- Pure packages (`schema`, `envelope`, `query` logic, `mcp/protocol`) do not import `go.laravel.com` beyond what they need, so they test without an app.
- The package is public-facing: no internal client or brand names in code, tests or docs.
- Pin the `go.laravel.com` version exactly; do not change the `go.mod` module path (it matches the GitHub remote). Never create, move or delete tags by hand; `.github/workflows/release.yml` does it.
- Git: work on `develop`, commit messages end with the co-author trailer; merge locally; do not push or `git pull` unless asked.
- Update the matching spec doc in `../../docs/go/api-go/` and the CRM task when behavior or scope changes.
