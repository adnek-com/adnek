# Conventions

Binding rules for code in this repository. Reviews check them; several are enforced by tests and CI.

## Architecture

- **One semantic layer.** Every metric and dimension is defined in `internal/semantic`. The UI, REST, MCP, the CLI and
  exports query through it and never build SQL of their own.
- **Tenancy.** Every table and query is scoped by `org_id`; authorization goes through `internal/authz`
  (`Decide`, `Covers`), never by comparing role or scope strings. Unknown and invisible resources answer the same
  `404`.
- **Configuration** comes only from `ADNEK_*` environment variables; nothing is written to config files at runtime.
  The only runtime disk state is the embedded NATS store in single-process mode.
- **Import boundaries.** Domain packages (`collector`, `ingest`, `enrich`, `session`, `queue`, `semantic`, `auth`,
  `api`, `mcpserver`) must not import `internal/storage/...` or `internal/app`; they declare a small interface and
  `internal/app` wires the implementation. Details: [Project structure](project-structure.md#2-dependency-rules).
- **No code from other analytics products.** Re-implement concepts; never copy code whose licence is incompatible
  with AGPL-3.0-only.

## Privacy and security

- The raw client IP never leaves `internal/collector` and is never stored.
- Never log IPs, tokens, passwords or full user agents.
- Outbound requests to user-entered URLs go through `internal/egress` (SSRF guard).
- Secrets at rest are sealed with `ADNEK_SECRET_KEY`; never store them in plain text or in a ConfigMap.

## Dependencies and style

- Standard library first: no new dependency for what a few lines do. After dependency changes run `go mod tidy` and
  `make licenses`.
- Go code is `gofmt`ed and passes `golangci-lint`; TypeScript passes `biome` and `tsc`.
- Mark a deliberate shortcut with a comment that names its limit and the upgrade path.

## Tests

- New behaviour comes with a test; a bug fix with a test that fails without the fix.
- Tests that need a database use real PostgreSQL and ClickHouse through testcontainers (`//go:build integration`);
  no database mocks.
- `go test ./docs/` checks every relative link and `#anchor` in the repository's Markdown; MCP tools must be listed
  in [docs/api-and-mcp.md](../api-and-mcp.md) (`TestToolsDocumented`), and the permission matrix in
  [docs/sso-and-users.md](../sso-and-users.md#permission-matrix) must match `internal/authz`.

## Generated files

Run `make generate` after API or SQL changes and commit the results: `internal/storage/postgres/pgdb`,
`api/openapi.json`, `web/src/lib/api/schema.gen.ts`, `web/src/routeTree.gen.ts`; after dependency changes also
`web/public/third-party-licenses.txt`. CI fails if any of them, or `go.mod`/`go.sum`, drifts from the code.

## Migrations

PostgreSQL and ClickHouse migrations are forward-only and must stay compatible with the previous release, because
old pods keep running during a rollout ([Project structure › Add a migration](project-structure.md#add-a-migration)).
