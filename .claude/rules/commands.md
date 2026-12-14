# Commands (run in `projects/sp-api-go`)

```bash
go build ./...
go test ./...                       # full suite (SQLite in memory)
go test ./query/...                 # one package
go test -run TestName ./...         # one test
go vet ./...                        # must be clean
gofmt -l .                          # must print nothing
```

PostgreSQL: set `SP_API_TEST_PG_URL` to a throwaway database and run `go test -p 1 ./...` (packages share one database, so run them one at a time). The live tests skip without it. MySQL/MariaDB is not exercised by the suite.

Contract server for the JS and Dart client suites:

```bash
go run ./internal/testapp/contractserver --port 8080
# in ../sp-nodejs/sp-laravel-api-js:
SP_CONTRACT_URL=http://127.0.0.1:8080/api SP_CONTRACT_TOKEN=any pnpm test:contract
```

MCP vectors: `go test ./modules/mcp/... -run TestMcpAttachmentVectors`.

Console (all prefixed `sp-api:`): `setup`, `validate`, `list-tables`, `make-table`, `generate-tables`, `cache:status`, `enable-pgsql-rls`, `export-openapi`, `export-bruno`, `export-postman`, `mcp`, `clean-audit-logs`, `clean-temp-attachments`, `clean-webhook-deliveries`.
