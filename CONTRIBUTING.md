# Contributing to adnek

Thanks for your interest. Bug reports, documentation fixes, translations and code are all welcome. For anything
larger than a small fix, please open an issue first so we can agree on the approach before you spend time on it.

- Questions and help: [SUPPORT.md](SUPPORT.md).
- Security problems: do **not** open an issue; follow [SECURITY.md](SECURITY.md).
- Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md).

## Before you start

Read the contributor docs in [docs/development/](docs/development/README.md): the
[architecture overview](docs/development/architecture.md), the [project structure](docs/development/project-structure.md)
with recipes for common changes, the binding [conventions](docs/development/conventions.md) and, for UI work, the
[UI guidelines](docs/development/ui-guidelines.md). AI coding agents start at [AGENTS.md](AGENTS.md). The short
version:

- Every metric and dimension goes through the semantic layer; UI, REST and MCP have no query logic of their own.
- Every table and query is scoped by `org_id`.
- Configuration comes from `ADNEK_*` environment variables only.
- Never log IPs, tokens or full user agents; the raw client IP never leaves `internal/collector`.
- Standard library first: no new dependency for what a few lines do.
- Never copy code from other analytics products; re-implement concepts.

## Development setup

You need **Go 1.26**, **Node 24** with **pnpm 10** (`corepack enable` picks the version from `package.json`),
**Docker** (for the databases and the integration tests) and **make**.

- **Linux:** install Docker Engine with the compose plugin, Go and Node from your distribution or the upstream
  packages; `make` is usually present (`build-essential` on Debian/Ubuntu).
- **macOS:** Docker Desktop (or another Docker engine such as OrbStack or Colima), then `brew install go node`;
  `make` comes with the Xcode command line tools.
- **Windows:** Docker Desktop with the WSL 2 backend, Go and Node from their installers, and Git for Windows. Run the
  `make` targets from **Git Bash** (`make` itself, e.g. via `winget install ezwinports.make` or Chocolatey).
  Developing inside WSL 2 with the Linux steps works too.

```sh
pnpm install                # JS dependencies (web, tracker)
cp .env.example .env        # optional; make loads it
make deps-up                # Postgres, ClickHouse, Valkey on localhost
make bootstrap ORG=Acme SITE=Web DOMAIN=localhost
make dev-api                # terminal 1: Go server on :8080 (all roles, migrations on start)
make dev-web                # terminal 2: Vite on :5173, proxies /api, /mcp, /adnek.js to :8080
```

`make bootstrap` creates the organization and site. To sign in, open the setup URL that `make dev-api` logs while no
user exists (`no user exists yet`), or run `go run ./cmd/adnek bootstrap --admin-email you@example.com`. `make` lists
all targets; every `ADNEK_*` variable is described in [.env.example](.env.example) and in
[Configuration](docs/configuration.md#environment-reference). Geo data for local development: `make geoip`.

## Tests and checks

Run these before you open a pull request; CI runs the same.

```sh
go vet ./... && go test ./...                  # Go unit tests (no Docker needed), incl. the docs checks
go vet -tags=integration ./...                 # integration tests must compile
go test -tags=integration ./...                # real Postgres/ClickHouse via testcontainers (needs Docker;
                                               # Windows: `make test-integration`, which sets DOCKER_HOST)
pnpm -r typecheck && pnpm -r test              # web + tracker
pnpm exec biome ci .                           # JS/TS lint + format
make lint                                      # golangci-lint (+ biome)
gofmt -l cmd internal web tracker              # must print nothing
make helm-lint                                 # when you touch deploy/helm
```

The end-to-end acceptance suite (Playwright against a fresh compose stack) is described in
[e2e/README.md](e2e/README.md).

- Tests that need a database use real PostgreSQL and ClickHouse through testcontainers (`//go:build integration`);
  no database mocks.
- New behaviour comes with a test; a bug fix comes with a test that fails without the fix.
- After API or SQL changes run `make generate` and commit the generated files (`internal/storage/postgres/pgdb`,
  `api/openapi.json`, `web/src/lib/api/schema.gen.ts`, `web/src/routeTree.gen.ts`). After dependency changes run
  `go mod tidy` and `make licenses`. CI fails if any generated file drifts.
- New `ADNEK_*` variables go into `internal/config/config.go`, `.env.example`, the environment reference in
  [docs/configuration.md](docs/configuration.md) and, if they are runtime settings, `deploy/helm/adnek/values.yaml`.
- User-visible changes get a line under `## [Unreleased]` in [CHANGELOG.md](CHANGELOG.md) and, where it applies, an
  update of the matching page in [docs/](docs/README.md).

## Commits and pull requests

- Branch from `develop` and open pull requests against it; `develop` is merged into `main` for a release. Every push
  to either branch publishes a rolling build ([deploy/README.md](deploy/README.md#rolling-builds-latest-and-develop)).
- One logical change per pull request; keep unrelated refactoring out.
- Commit messages: a short imperative subject (at most 72 characters), optionally prefixed with the area, e.g.
  `oauth: rate-limit client metadata fetches`, then a blank line and a body that explains **why**. Reference issues
  with `Fixes #123`.
- Pull requests describe what changed, why, and how it was tested; add screenshots for UI changes. The pull request
  template lists the checks.
- Do not commit secrets, `.env` files, test results or build output.

## Licensing of contributions

adnek is licensed under the [GNU Affero General Public License v3.0](LICENSE) (AGPL-3.0-only). Contributions are
accepted under a **Contributor License Agreement (CLA)**, which lets the maintainers keep offering adnek as open
source and as a hosted service. The agreement is [CLA.md](CLA.md); a CLA check on each pull request links it, and it
must be signed once before a first contribution can be merged.

> **Status: the CLA is a draft pending legal review.** Until it is final and the CLA check is enabled, outside
> contributions cannot be merged. Issues and discussions are welcome in the meantime.
