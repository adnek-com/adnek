# AGENTS.md

Guidance for AI coding agents working on adnek. Humans follow the same rules ([CONTRIBUTING.md](CONTRIBUTING.md)).

## Read first

- [docs/development/architecture.md](docs/development/architecture.md): roles, data flow, principles.
- [docs/development/project-structure.md](docs/development/project-structure.md): code layout, import rules,
  recipes for a new metric, REST endpoint, MCP tool, migration or web page.
- [docs/development/conventions.md](docs/development/conventions.md): the binding rules, summarised below.
- [docs/development/ui-guidelines.md](docs/development/ui-guidelines.md) before touching `web/`.
- User-facing behaviour is documented in [docs/](docs/README.md); update the matching page with your change.

## Rules

- Stack: Go backend (single binary, roles), PostgreSQL (metadata), ClickHouse (events), NATS JetStream, React +
  TypeScript frontend.
- Every metric and dimension goes through the semantic layer (`internal/semantic`); UI, REST and MCP have no query
  logic of their own.
- Every table and query is scoped by `org_id`. Configuration comes from `ADNEK_*` environment variables only; nothing
  is written to config files at runtime. The only runtime disk state is the embedded NATS store in single-process
  mode.
- Never copy code from other analytics products; re-implement concepts.
- Tests use real PostgreSQL and ClickHouse via testcontainers (`//go:build integration`), no database mocks.
- Stdlib first; no new dependency for what a few lines do.

## Commands

```sh
pnpm install                                   # JS deps (web, tracker)
go vet ./... && go test ./...                  # Go unit tests (no Docker needed), includes go test ./docs/
go vet -tags=integration ./...                 # integration tests must compile
go test -tags=integration ./...                # needs Docker; on Windows use `make test-integration` (sets DOCKER_HOST)
pnpm -r typecheck && pnpm -r test              # web + tracker
pnpm exec biome ci .                           # JS/TS lint + format
make lint                                      # golangci-lint (+ biome)
gofmt -l cmd internal web tracker              # must print nothing
make build                                     # web + tracker, then bin/adnek (embeds both)
make generate                                  # after API or SQL changes: sqlc, api/openapi.json, web types
make licenses                                  # after dependency changes: web/public/third-party-licenses.txt
make helm-lint                                 # after chart changes
```

Commit generated files (`internal/storage/postgres/pgdb`, `api/openapi.json`, `web/src/lib/api/schema.gen.ts`,
`web/src/routeTree.gen.ts`, `web/public/third-party-licenses.txt`). CI fails if any of them, or `go.mod`/`go.sum`
(`go mod tidy`), drifts from the code.

## Boundaries

- Domain packages (`collector`, `ingest`, `enrich`, `session`, `queue`, `semantic`, `auth`, `api`, `mcpserver`)
  must not import `internal/storage/...` or `internal/app`. Declare a small interface at the consumer; only
  `internal/app` (and admin commands in `cmd/adnek`) wire concrete implementations.
- Storage packages import only `internal/event` and `internal/sites` (`storage/postgres` also `internal/iam`,
  `internal/authz`, `internal/oauth`, `internal/audit`, `internal/notify`, `internal/sso`, `internal/export` and
  `internal/approval`, for their store types only).
- The raw client IP never leaves `internal/collector`. Never log IPs, tokens or full user agents.
- Public docs (`docs/`, root Markdown files) describe adnek on its own terms; `go test ./docs/` enforces their scope
  and checks every link.
- Mark a deliberate shortcut with a comment that names its limit and the upgrade path.
