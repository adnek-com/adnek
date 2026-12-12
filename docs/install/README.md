# Installing adnek

adnek ships as one container image (`ghcr.io/adnek-com/adnek`) and one Helm chart
(`oci://ghcr.io/adnek-com/charts/adnek`). The same binary runs every role (collector, worker, api, mcp, web); small
installs run all of them in one process, larger ones split them across pods. Every path needs PostgreSQL and
ClickHouse; the guides bring both.

Just trying it out? [Getting started](../getting-started.md) runs adnek on your machine in a few minutes.

## Choose a path

| Path | Best for | Effort | High availability | TLS |
|---|---|---|---|---|
| [Docker Compose on a VPS](docker-compose-vps.md) | One server (Ubuntu/Debian), up to ~50M events/month | Low: one compose file, one `.env` | No (one VM; restore from backup) | Automatic (Caddy, Let's Encrypt) |
| [Coolify](coolify.md) | You already run Coolify | Low: deploy from the UI | No (one server) | Automatic (Coolify's proxy); each tracking host is added as a domain and redeployed |
| [Dokploy](dokploy.md) | You already run Dokploy | Low: deploy from the UI | No (one server) | Automatic (Dokploy's Traefik); each tracking host is added as a domain and redeployed |
| [k3s](k3s.md) | A single-node Kubernetes server, room to grow into a cluster | Medium | No on one node; yes once you add nodes | Automatic (Traefik + cert-manager) |
| [Kubernetes (Helm)](kubernetes-helm.md) | Teams with a cluster; HA; more than ~50M events/month | High: datastores on operators, external NATS and Valkey | Yes (role split, HPAs, PDBs, spread across zones) | Your ingress controller (e.g. cert-manager) |

After installing: [Configuration](../configuration.md), [Upgrading and backup](../upgrading-and-backup.md),
[Operations](../operations.md) (monitoring, security checklist), then put the snippet on your website
([Tracking](../tracking/README.md)).

## Sizing

From benchmarks on a developer laptop (one `--roles=all` process, 16 vCPU shared with ClickHouse; details in
[Performance](../performance.md)):

| Load | What was measured | Recommendation |
|---|---|---|
| Up to ~5M events/month (Tier S) | Ingest averages ~2 events/s with peaks in the hundreds; reports over a month of data take 0.1–0.7 s, session-mode reports ~1 s | 2 vCPU, 4–8 GB RAM, SSD. Disk: ~580 bytes per event in ClickHouse, so 5M events/month × 25 months ≈ 75 GB, plus Postgres (small) and backups. |
| Up to ~50M events/month | One process sustained 12,500 events/s (p99 47 ms) | 4 vCPU, 16 GB RAM still fits one VM. Memory grows with live visits (157 MB idle, 1.5 GB at 12.5k events/s). |
| Above that, or HA | Worker is the ceiling at ~13–15k events/s per process | [Kubernetes](kubernetes-helm.md). |

## Requirements

- PostgreSQL 17 (metadata, users, settings) and ClickHouse 25.8 (events).
- With split roles: an external NATS JetStream cluster and, with more than one worker, Valkey (or another
  Redis-compatible store).
- `linux/amd64` or `linux/arm64`.
- Single-process installs (Docker Compose, Helm `mode: all`) keep the event queue on local disk. It takes half the
  free space of that volume at start, up to 10 GiB, and needs at least 1 GiB free; `ADNEK_QUEUE_MAX_BYTES` sets the
  size explicitly ([Configuration](../configuration.md#environment-reference)).
