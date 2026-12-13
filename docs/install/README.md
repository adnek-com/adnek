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
| [GitOps (Argo CD, Flux)](gitops.md) | The Helm chart from a Git repository | High: sync order, sealed secrets | As Helm | As Helm |

After installing: [Configuration](../configuration.md), [Upgrading and backup](../upgrading-and-backup.md),
[Operations](../operations.md) (monitoring, security checklist), then put the snippet on your website
([Tracking](../tracking/README.md)).

## Sizing

The one sizing table for every guide. An event is one pageview, custom event, outlink or download. Numbers are
starting points from benchmarks on a developer laptop ([Performance](../performance.md)); validate them with your
traffic.

| Tier | Events / month | Topology | Server or nodes |
|---|---|---|---|
| S | up to ~1M | One process with every role on one server: [Docker Compose](docker-compose-vps.md), [Coolify](coolify.md), [Dokploy](dokploy.md), [k3s](k3s.md), or Helm `mode: all` ([`ci/small-values.yaml`](../../deploy/helm/adnek/ci/small-values.yaml)) | 2 vCPU, 4 GB RAM, 40 GB SSD |
| S | 1M–5M | Same | 2 vCPU, 8 GB RAM, 80–120 GB SSD |
| S | 5M–50M | Same, still one server | 4 vCPU, 16 GB RAM; disk 1.5 GB per 1M events kept, plus backups |
| Small HA | up to ~50M, where every workload needs 2 replicas | Helm `mode: all` × 2 with external NATS and Valkey ([`ci/ha-small-values.yaml`](../../deploy/helm/adnek/ci/ha-small-values.yaml)) | [Topologies and real cost](kubernetes-helm.md#topologies-and-real-cost) |
| M | ~50M–500M | Helm `mode: split` ([`ci/medium-values.yaml`](../../deploy/helm/adnek/ci/medium-values.yaml)): collector, worker, api 2–4 each, NATS × 3 (R3), Valkey, CloudNativePG, ClickHouse 1 shard × 2 replicas + Keeper × 3 | Several nodes, e.g. 16 vCPU / 64 GB in total |
| L | beyond | As M plus MCP pods, HPAs on every tier ([`ci/large-values.yaml`](../../deploy/helm/adnek/ci/large-values.yaml)), ClickHouse with several shards, dedicated collector nodes | e.g. 32 vCPU / 128 GB in total, growing with shards |

Why one server covers up to ~50M: 50M events a month average about 20 events/s, and one process sustained
12,500 events/s (p99 47 ms) in the benchmark, so throughput is not the limit; RAM for ClickHouse and disk are.
Reports over a month of a 5M website take 0.1–0.7 s. adnek's memory grows with live visits (157 MB idle, 1.5 GB at
12,500 events/s). ClickHouse stores about 580 bytes per event (5M events/month kept for 25 months ≈ 75 GB). Move to
Kubernetes for high availability or beyond ~50M, not for speed; the worker's ceiling is ~13–15k events/s per process.
The tier hardware itself has not been benchmarked yet ([Performance › Not yet measured](../performance.md#not-yet-measured)).

## Requirements

- PostgreSQL 17 (metadata, users, settings) and ClickHouse 25.8 (events).
- With split roles: an external NATS JetStream cluster and, with more than one worker, Valkey (or another
  Redis-compatible store).
- `linux/amd64` or `linux/arm64`.
- Single-process installs (Docker Compose, Helm `mode: all`) keep the event queue on local disk. It takes half the
  free space of that volume at start, up to 10 GiB, and needs at least 1 GiB free; `ADNEK_QUEUE_MAX_BYTES` sets the
  size explicitly ([Configuration](../configuration.md#environment-reference)).
