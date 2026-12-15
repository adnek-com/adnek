# Architecture overview

A short overview for operators and contributors. The code layout, import rules and recipes for common changes are
in [Project structure](project-structure.md).

```
  Browser (adnek.js) · server-side HTTP
                     │  POST /api/event
          ┌──────────▼──────────┐
          │ collector           │  validates, drops bots/DNT/excluded, anonymises the IP, answers 202 at once
          └──────────┬──────────┘
          ┌──────────▼──────────┐
          │ NATS JetStream      │  buffer (embedded in single-process installs)
          └──────────┬──────────┘
          ┌──────────▼──────────┐
          │ worker              │  geo, device, channel, sessions (in memory or Valkey), batch insert
          └──────────┬──────────┘
          ┌──────────▼──────────┐       ┌──────────────────────────┐
          │ ClickHouse (events) │◄──────│ api / mcp / web          │──► PostgreSQL (orgs, sites,
          └─────────────────────┘  SQL  │ semantic layer, auth     │    users, settings)
                                        └──────────▲───────────────┘
                                   Web UI (React) · REST /api/v1 · MCP /mcp · adnek CLI
```

## One binary, several roles

`adnek serve --roles=…` (or `ADNEK_ROLES`) selects what a process does:

| Role | Does | Scales with |
|---|---|---|
| `collector` | Tracking endpoints (`/api/event`, `/adnek.js`); no database lookups in the hot path | Request rate |
| `worker` | Consumes the queue, enriches events, builds visits, writes to ClickHouse | Queue lag |
| `api` | REST API, OAuth, notifications and scheduled jobs | Users and queries |
| `mcp` | The MCP server for AI clients (can run in its own pods) | AI client load |
| `web` | The embedded web UI | – |

`--roles=all` (the default) runs everything in one process with an embedded NATS queue: that is the Docker Compose
setup. On Kubernetes the Helm chart runs collector, worker and api as separate Deployments with an external NATS
cluster and Valkey for visit sessions ([Helm guide](../install/kubernetes-helm.md)). There, api and mcp processes also
connect to NATS, to pass settings changes to the MCP resource subscriptions of every replica.

App SDKs (Flutter, Android, iOS, React Native) live in their own repositories and send to the same collector
([Mobile and desktop apps](../tracking/mobile-apps.md)).

## Principles

- **One semantic layer.** Every metric and dimension is defined once in Go. The UI, the REST API, the MCP server, the
  CLI and exports all query through it, so numbers agree everywhere.
- **Live queries, no archiving.** Reports query ClickHouse directly; closed days are additionally served from
  validated daily rollups. Segments and goals apply retroactively.
- **Stateless processes.** Configuration comes only from environment variables; the only disk state is the embedded
  queue in single-process mode.
- **Tenant isolation.** Every table and query is scoped by organization. PostgreSQL row-level security and
  ClickHouse row policies on the read-only user enforce the same scope in the databases.
- **Privacy in the collector.** The raw client IP never leaves the collector and is never stored.

## Stack

Go (single binary with the UI and tracker embedded), PostgreSQL (metadata), ClickHouse (events), NATS JetStream
(queue), Valkey (optional, shared visit sessions), React + TypeScript (UI), a dependency-free tracker of about 3.6 KB
gzip.
