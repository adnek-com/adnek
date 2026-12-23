# Project structure

How the code is laid out, which package may import which, how a request moves through the
packages, and the recipes for the most common changes.

## 1. Directory tree

```
adnek/
├── cmd/adnek/                 CLI entry point: serve, mcp --stdio, migrate, bootstrap, token create, user create|reset-password|verify-email|instance-admin, openapi, healthcheck, version;
│                              operator commands secrets rotate, audit verify, dead-letters, repair-sessions, geoip download (maint.go, secrets.go, audit.go, geoip.go); REST client login|logout|sites|query|export|goals|annotate|realtime (client.go), import-logs (importlogs.go)
├── internal/
│   ├── app/                   Composition root: opens what the enabled roles need, wires packages, shutdown order
│   ├── config/                ADNEK_* env config and role constants (no config files)
│   ├── event/                 Shared event model: event.Raw (queue) and event.Event (ClickHouse row)
│   ├── sites/                 Site model (kind website, app or group; features) + in-memory registry refreshed from Postgres
│   ├── httpserver/            The HTTP port (/healthz, /readyz, panic recovery, graceful shutdown, host separation hosts.go) + internal port (/metrics, /internal/tls-allowed)
│   ├── observability/         slog logger factory, HTTP metrics/logging middleware
│   ├── safe/                  Panic recovery for background work: safe.Call (a panic becomes an error), safe.Every (job loops)
│   ├── clip/                  UTF-8-safe truncation (clip.Bytes, clip.Runes)
│   ├── collector/             POST /api/event and a compatible legacy tracking endpoint: validation, opt-out/bot drop (bot hits kept), visitor id, IP anonymisation, publish;
│   │                          server-side ingestion of access logs and Cloudflare logs (serverside.go, serverlogs.go; token with ingest:write)
│   ├── bots/                  Bot user-agent classifier: embedded crawler-user-agents list (data/, MIT, `make bots`) + heuristics, one trigram matcher
│   ├── queue/                 NATS JetStream: embedded server, stream, publisher, durable batch consumer
│   ├── enrich/                Raw -> Event: URL/UTM parsing, channel, user agent, geo (MMDB)
│   ├── session/               Session ids: in-memory store (one worker) or Valkey (many workers)
│   ├── ingest/                Worker batch handler: sort, enrich, sessionise, write to ClickHouse
│   ├── retention/             Worker job: daily per-site event deletion (Postgres advisory lock, one pod)
│   ├── export/                Worker job: daily raw data export to each org's S3-compatible bucket (stdlib SigV4 PUT, egress guard); settings service
│   ├── fx/                    Currency conversion with the ECB euro reference rates (daily download, rates built into the binary)
│   ├── recordings/            Session recordings: chunk storage in S3 or ClickHouse, caps, retention, playback
│   ├── storenotify/           App Store and Google Play server notifications → subscription events
│   ├── semantic/              Metric/dimension catalog, query validation, SQL compiler, query engine
│   ├── querylimit/            Per-org cap of concurrent analytics queries around the engine (REST, MCP, realtime → 429)
│   ├── auth/                  Authentication: session cookie or bearer token by prefix -> authz.Principal (via iam), client IP, session cookie helpers
│   ├── authz/                 Authorization policy: Principal, permissions, role matrix, scope hierarchy, Decide
│   ├── iam/                   IAM logic: users, passwords, TOTP, passkeys, sessions, login attempts, invitations, service accounts, tokens, setup, one-time links
│   ├── audit/                 Audit log writer and the daily job: partitions ahead, IP truncation after 30 days
│   ├── mail/                  Optional SMTP sender (net/smtp, STARTTLS/TLS, HTML + attachments), no-SMTP fallback, email templates
│   ├── egress/                SSRF guard for outbound HTTP to user-entered URLs (public addresses only, no redirects)
│   ├── notify/                Alerts, scheduled reports, notification channels, delivery outbox; job (advisory lock, api role)
│   ├── oauth/                 OAuth 2.1 authorization server for MCP: metadata, authorize + consent API, token, revoke, DCR, CIMD, VerifyToken
│   ├── sso/                   Single sign-on per org: OIDC and SAML connections, verified domains, JIT, group → role mapping
│   ├── privacy/               Pseudonymisation helpers (user-id HMACs per site, per org for cross-site visitors, legacy site groups) shared by ingest and the GDPR tools
│   ├── i18n/                  Server text catalog (English, German): emails, PDFs, Slack/Teams texts, API error texts
│   ├── csvsafe/               Spreadsheet-formula guard for every CSV/TSV the server writes
│   ├── xlsx/, pdf/            Stdlib XLSX writer and small PDF writer for exports and reports
│   ├── benchdata/             Deterministic synthetic visits for the session and rollup integration tests
│   ├── api/                   REST API /api/v1 (huma, OpenAPI 3.1 generated from code)
│   ├── mcpserver/             MCP server /mcp (official Go SDK), tools backed by the semantic layer
│   ├── approval/              MCP approvals and agent proposals (changes that wait for a person)
│   ├── chart/                 Server-side chart rendering (SVG, PNG) in the web UI's style, for MCP render_chart
│   └── storage/
│       ├── postgres/          Metadata: orgs, sites, goals, API tokens, daily salts, IAM (iam.Store); goose migrations, sqlc code in pgdb/
│       └── clickhouse/        Events table: goose migrations, batch writer
├── web/                       React SPA (Vite, TanStack Router/Query, Tailwind, ECharts); embed.go serves web/dist
│   └── src/
│       ├── routes/            TanStack Router file routes (thin: params, loaders, render a feature page); routeTree.gen.ts is generated
│       ├── features/<x>/      One folder per product area: page components, <x>-api.ts (queries, mutations), model files, tests
│       ├── features/report/   The report shell shared by every site page: site context, toolbar, filter builder, comparison, breakdowns
│       ├── components/ui/     Design-system primitives (button, dialog, data table, chart, ...)
│       ├── components/layout/ App shell, ledger (sidebar), page container, toolbar
│       ├── components/settings/ Settings pane templates (page, save bar, list editor)
│       └── lib/               Cross-cutting: API client + schema.gen.ts, i18n (en, de), format, dates, filters, search params, theme
├── tracker/                   adnek.js browser tracker (TypeScript, esbuild, gzip budgets in scripts/size.mjs); embed.go serves dist; src/index.ts is the npm package @adnek/tracker (lib/)
├── api/openapi.json           Generated OpenAPI spec (CI fails on drift); input for web/src/lib/api/schema.gen.ts
├── packages/                  @adnek/node (Node.js backends), @adnek/errors (browser errors), snippets/ (backend error reporting for Go, PHP, Python)
├── skills/                    Agent Skills (integrate-adnek, weekly-review, investigate-drop), also served over MCP
├── deploy/
│   ├── compose/               docker-compose.yml (tier S, full stack), prod override with Caddy, clickhouse-reader.xml, docker-compose.dev.yml (dev dependencies)
│   ├── coolify/, dokploy/     Compose files for Coolify and Dokploy
│   ├── helm/adnek/            Helm chart: collector / worker / api Deployments, migration Job, Ingress
│   └── k8s/                   examples/ (CloudNativePG, ClickHouse operator, NATS values), k3s/ (single-node manifests), hardened/ (ClickHouse under Pod Security restricted)
├── docs/                      User, operator and contributor documentation (contributors: docs/development/)
├── e2e/                       Playwright acceptance suite on a fresh compose stack
├── examples/website/          Demo website using every tracker feature, with its own Playwright test
├── examples/react/            Typecheck-only React example of the npm package (pnpm -r typecheck)
├── Dockerfile                 node (web + tracker) -> go (static binary) -> distroless
├── Makefile                   Developer tasks (`make` lists them)
└── sqlc.yaml                  sqlc config for internal/storage/postgres
```

Web tests live next to the file they test (`x.test.ts(x)`); there are no barrel files except `lib/i18n/index.ts`.

## 2. Dependency rules

```
cmd/adnek ──► app ──► everything below (the only place that knows concrete implementations)

collector                                       ──► auth, authz, bots, event, fx, iam, privacy, session, sites
ingest                                          ──► event, fx, session, sites
enrich, session, queue                          ──► event (+ leaf helpers)
semantic                                        ──► bots, event, privacy, sites
querylimit                                      ──► semantic
auth                                            ──► authz, iam (credential verification)
httpserver                                      ──► auth, observability
api                                             ──► approval, audit, auth, authz, export, iam, mail, notify, oauth, querylimit,
                                                    semantic, sites, sso, storenotify
mcpserver                                       ──► api (the write tools dispatch into the REST handlers: api.Dispatch and
                                                    the request types; shared helpers such as ExpandGroups, SegmentOwner),
                                                    approval, audit, auth, authz, chart, fx, iam, notify, querylimit, semantic, sites
export                                          ──► semantic, sites (+ export.Store, export.Source; app passes the sealer and the egress client)
notify                                          ──► authz, iam, mail, pdf, semantic, sites (+ notify.Store; app passes the egress client)

iam                                             ──► authz, sites (+ iam.Store, implemented by storage/postgres)
oauth                                           ──► audit, authz, iam, sites, sso (+ oauth.Store, implemented by storage/postgres)
sso                                             ──► audit, authz, iam
authz                                           ──► nothing (pure; auth imports authz, never the reverse)
leaf helpers, importable by any package         clip, csvsafe, egress, event, i18n, pdf, safe, xlsx

storage/postgres, storage/clickhouse            ──► event, sites (+ iam, authz, oauth, audit, notify, sso, export, approval for the IAM/OAuth/audit/notification/SSO/export/approval row and grant types)
```

`go test ./docs/` (`TestImportBoundaries`) enforces the hard rules below: no package but `internal/app` imports
`internal/storage/...` or `internal/app`, storage packages import only the listed packages, and `authz` imports nothing.
The other edges above describe the code as it is; keep them current when you add one.

- Domain packages (collector, ingest, enrich, session, queue, semantic, auth, api, mcpserver)
  **must not** import `internal/storage/...` or `internal/app`. They declare the small
  interface they consume (`collector.SaltSource`, `ingest.Writer`, `api.SiteStore`, ...),
  and `internal/app` passes the concrete type.
- Storage packages import only `internal/event` and `internal/sites`; `storage/postgres` also imports `internal/iam`,
  `internal/authz`, `internal/oauth`, `internal/audit`, `internal/notify`, `internal/sso`, `internal/export` and `internal/approval` for the types of `iam.Store`, `oauth.Store`, `audit.Store`, `notify.Store`, `sso.Store`, `export.Store` and the approval stores (as it uses
  `sites.Goal`), never their logic.
- `cmd/adnek` may use storage directly for admin commands (bootstrap, token create, user); IAM changes go through `iam`
  with a `KindSystem` principal and are audited as `actor_type = 'cli'`.
- Every metric and dimension lives in `internal/semantic`. REST, MCP and the UI never build SQL.
- Every table and query is scoped by `org_id`.
- The raw client IP never leaves `internal/collector`. Never log IPs, tokens or full user agents.

## 3. Request and data flow

**Tracking (write path)**

```
browser: adnek.js ──POST /api/event──► collector
  validate payload, drop DNT/GPC/bots (202), look up site (sites.Registry, in memory)
  visitor id = HMAC(daily salt from Postgres, site|IP|UA), anonymise IP
  ──► queue.Publisher ──► JetStream stream ADNEK_EVENTS (subject adnek.events.<site>)
                                  │
  queue.Consume (durable "adnek-ingest", batches of ADNEK_INGEST_BATCH_SIZE)
  ──► ingest.Worker.Handle: sort by time, enrich.Enrich, session.Store.Session
      (visit id + the visit's stored attribution, copied onto every event)
  ──► clickhouse.DB.WriteEvents (one batch insert; a retried batch is dropped by its deduplication token,
      rare redeliveries collapse on ReplacingMergeTree merges; reports read without FINAL)
  ──► ack: the work-queue stream deletes the message (it keeps only the backlog)
```

**Reading (query path)**

```
UI / script ──POST /api/v1/query (session cookie, or Bearer adkp_…/adks_…)──► api ──► auth (postgres token lookup via app adapter)
AI client   ──/mcp tool "query"────────────────────► mcpserver ─┘
  check site ownership (postgres sites of the principal's org)
  ──► semantic.Engine.Run: Catalog.Compile -> parameterised SQL ──► ClickHouse ──► {columns, rows, totals?}
```

**Roles.** `adnek serve --roles=...` (or `ADNEK_ROLES`) decides which routes `internal/app`
mounts and which dependencies it opens: collector (Postgres, NATS), worker (ClickHouse,
NATS, Valkey if set), api/mcp (Postgres, ClickHouse), web (nothing). `all` runs everything
in one process with embedded NATS. Shutdown: HTTP drains first, then the consumer finishes
its batch, then stores and NATS close.

## 4. Recipes

### Add a metric or dimension

1. Add an entry to `DefaultCatalog()` in `internal/semantic/catalog.go`. Give it a short `description`
   (max 120 characters, plain language) and the full definition in `details`; metrics also need a `unit`
   and a `good_direction`. If the column is new, add a ClickHouse migration and the field to `event.Event`,
   `enrich` and `clickhouse.columns` first.
   - **Metrics** carry trusted expressions per mode: an event-mode aggregate over event rows, optionally a
     page-scoped variant (counted only on pageview rows, used under page-scoped dimensions), and a
     session-mode aggregate over the per-visit rows of the inner query (`s_actions`, `s_pv`, `s_dur`, ...).
     A metric with only a session-mode expression is visit-level (like `bounce_rate`): requesting it
     switches the whole query to session mode. Any query that session mode can answer (no event-level
     dimension, per-action metric or negative event-level filter) uses it too (`perVisit`), so a metric
     reads the same number alone, next to `bounce_rate` and as a totals row.
   - **Dimensions** carry a trusted column and a level. Visit-level (`sess`, or `attr` for fields the
     ingest worker copies from the visit's first event via `session.Attribution`) works in both modes;
     event-level (`ev`) only in event mode, and as a filter it becomes `HAVING countIf(...)` in session mode
     (positive filters also restrict the `s_pv`/`s_ev`/`s_ol`/`s_dl` counters to matching actions). Mark an event-level dimension
     page-scoped if per-value visitors must not exceed pageviews (`page`, `url`, `title`).
   - **Both** carry a data `Class` (`aggregate`, `visitor`, `commerce`, `error_text`; `TestCatalogClasses` fails
     without one): an MCP credential or org that denies the class cannot query them (`semantic.Scope.DeniedClasses`).
2. Add a compile case to `internal/semantic/query_test.go` (event mode, and session mode if it applies) and
   extend `TestCatalogMetadata` if the dimension is visit-level or page-scoped.
3. REST (`getCatalog`, `runQuery`) and MCP (`get_catalog`, `query`) pick it up automatically; to show it in
   the UI, add it to `OVERVIEW_KPIS` / `AREAS[].kpis` in `web/src/lib/areas.ts` (index tops: `web/src/lib/index-figures.ts`).
4. Metrics that depend on per-org configuration (goals) are not catalog expressions: `internal/semantic/goals.go`
   resolves them per query from a consumer-side source (`GoalSource`, cached in the engine) into bound-parameter
   conditions, then compiles them like visit counts in both modes. Follow that pattern for funnels or segments.
   A per-org dimension works the same way: `custom_channel` (`channels.go`) loads the org's channel rules only when a
   query uses it and inlines user text as `unhex('<hex>')` literals (session mode inlines dimension columns).

### Add a REST endpoint

1. Register the operation with `huma.Register` in `internal/api/api.go` (unique `OperationID`,
   input/output structs with `doc` tags), wrapped in `op(huma.Operation{...}, permission, sessionOnly)`, which sets
   `x-adnek-permission` and the security requirements (a test fails without them). Authentication runs for every
   operation; authorize with `h.require(ctx, perm, authz.Org(id) | authz.Site(...))` or `h.site(ctx, perm, siteID)`
   (unknown and invisible resources are the same 404), never by comparing roles or scopes. Audit IAM and security
   changes with `h.audit`. If it needs new data, extend the consumer interface in `api` and implement it in storage;
   `internal/app` already passes the store.
2. Test with `humatest` in `internal/api/api_test.go`.
3. `make generate` (or `go run ./cmd/adnek openapi --out api/openapi.json` and
   `pnpm --filter @adnek/web gen:api`) and commit `api/openapi.json` and `schema.gen.ts`.

### Add an MCP tool

1. A `ToolSpec` entry in `registry` (`internal/mcpserver/registry.go`): name, a precise description (it is the
   model's only documentation), permission, data class, toolset, annotations (`readOnly` for read tools; whether a
   tool is listed and callable follows from its permission, the role and the org's MCP scope ceiling), the result fields with visitor or member text
   (`Untrusted`, the rest `Trusted`), `Offered` if it needs an optional dependency, and `bind(tools.handler)`. The
   handler gets the principal via `principal(req)` and checks site access through `t.sites`. A scope it builds for the
   semantic layer goes through `restrict(p, ...)` (denied classes, longest period). Registration, the
   `tools/list` filter, the OAuth step-up, the untrusted-data block, the credential's restrictions (toolsets, data class,
   write mode, period, limits: `restrictions.go`) and the `mcp.tool_called` audit come from the
   entry; `registry_test.go` checks it.
   A tool that changes something uses `bindWrite(planX)` instead (`writes.go`, `writetools.go`): its input struct is
   the field allowlist and embeds `WriteOptions`; `planX` checks access and returns a plan (tier, the `/api/v1`
   requests, adnek's diff). The write machinery then handles `dry_run`, `client_ref`, the tier (confirmation,
   approval) and runs the requests through `api.Dispatch`, so the REST handler's checks and audit apply. No write
   tool writes to a store itself; `propose` takes every `bindWrite` tool as a change.
2. Prefer exposing semantic-layer features; do not add query logic in the tool.
3. Test it with the real MCP client against an `httptest` server, as in `mcpserver_test.go`, and list it in
   `docs/mcp.md`.

### Add a migration

- Postgres: `internal/storage/postgres/migrations/0000N_name.sql` (goose `-- +goose Up/Down`).
  Queries go into `queries.sql` (or a feature file such as `goals.sql`, listed under `queries` in `sqlc.yaml`);
  regenerate with `go generate ./internal/storage/postgres`.
- ClickHouse: `internal/storage/clickhouse/migrations/0000N_name.sql` (`-- +goose NO TRANSACTION`).
- Migrations are embedded and run by `adnek migrate`, on start (`ADNEK_MIGRATE_ON_START=true`)
  or by the Helm pre-upgrade Job. They must be backward compatible with the previous release
  (old pods keep running during a rollout). A rename keeps the old name working for one release and drops it in
  the next: Postgres with a sync trigger or an auto-updatable view (00062: `sites.kind`/`features`, `group_sites`),
  ClickHouse with a `Merge` table under the old name (00012: `sessions` → `visits`, dropped in 00046). A replaced table stays one release
  read-only, its old writes failing loudly (00070: `site_groups`, `site_group_members`, `group_funnels`).

### Add a web page

1. Create a route file in `web/src/routes/`, e.g. `_app.settings.tsx` for `/settings` behind the
   login guard (`_app` layout). The router plugin regenerates `src/routeTree.gen.ts` on
   `pnpm --filter @adnek/web dev` or `build`.
2. Put the page component in `web/src/features/<feature>/`, data access through `useStats`
   (semantic query) or a typed `api.GET/POST` call from `src/lib/api/client.ts`, resolved with `unwrap`
   (or `unwrapEmpty` for 204): both hand 401, `sso_required` and `reauth_required` to the app-wide handler,
   so imperative calls behave like queries. Shared cache keys come from `src/lib/api/keys.ts` (`keys.me()`,
   `keys.sites()`, `keys.org(id, …)`, `keys.site(id)`, `keys.query(body)`, `keys.goals(id)`, `keys.funnels(id)`,
   `keys.funnelRun(id, …)`, `keys.visits(scope)`; `invalidateSite` refreshes list and detail). Writes are `useMutation`
   hooks next to the feature's API calls (`<x>-api.ts`, `iam/mutations.ts`) that invalidate what they changed, so
   components never do. A route
   that needs shared data first warms it in a `loader` with `context.queryClient` (see `_app.sites.$siteId.tsx`),
   so hover preloading fetches data too. A site report starts its first query there with `warmSitePage` from
   `features/report/first-queries.ts`: the builder derives the query from the cached site and the URL
   (`siteState` in `lib/search-params.ts`, what `SiteProvider` derives), and the page calls the same builder,
   so both use one cache key (`first-queries.test.tsx` checks this per route). Warmers use `ensureQueryData`
   (they fill an empty cache, never refetch what the page has) and the route's `loaderDeps` is `warmDeps(search)`,
   so profile or dialog params (`?visitor=`, `?action=new`) do not run the loader again.
3. Reuse `src/components/ui`; add shadcn components with `pnpm dlx shadcn add <name>`.
4. `pnpm --filter @adnek/web typecheck && pnpm --filter @adnek/web test && pnpm exec biome check web`.
