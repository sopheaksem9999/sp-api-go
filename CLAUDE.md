# Claude Code Instructions — sp-api-go

Entrypoint. Project context lives in `.claude/rules/`; read what your task needs:

- `.claude/rules/project-context.md` — what this package is, contract owners, repo map, spec location
- `.claude/rules/architecture.md` — layers, write pipeline, query engine, tenancy and migration rules
- `.claude/rules/commands.md` — build / test / vet / contract-gate commands
- `.claude/rules/coding-standards.md` — conventions, testing, git and security rules

## Working Rules
- **PHP wins.** `../sp-laravel-api` (and the JS client `../sp-nodejs/sp-laravel-api-js`) are the contract. If the Go spec in `../../docs/go/api-go/` disagrees, follow PHP/JS and fix the doc.
- Any change to an envelope field, `error_code`, status, header, pagination `meta` or payload shape is a contract change: update `../../docs/go/api-go/non-breaking-client-contract.md` and keep the JS and Dart contract gate green. Record deliberate deviations in `../../docs/go/api-go/laravel-go-compat.md`.
- Use Laravel for Go facilities (`db` builder and transactions, schema-builder migrations, queue jobs, events, `broadcast`, `storage`, console, schedule) before hand-rolling. Docs: https://laravel.com/go/docs/installation
- Small diffs, follow existing patterns, TDD (failing test first). Run the commands in `commands.md` before committing.
- Never `git pull` here; merge locally, never push without being asked.
- Never read, print or commit `.env*`, tokens or keys.
- No internal client or brand names anywhere (this package is public).
- Track work in the CRM SPAPI space per `../../.agents/rules/task-tracking.md`; plans live in `../../docs/superpowers/plans/`.
