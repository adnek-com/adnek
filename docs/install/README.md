# Installing adnek

adnek ships as one container image (`ghcr.io/adnek-com/adnek`) and one Helm chart
(`oci://ghcr.io/adnek-com/charts/adnek`). The same binary runs every role (collector, worker, api, mcp, web). Small
installs run all roles in one process; larger ones split them across pods. Every install needs PostgreSQL and
ClickHouse, and every guide sets them up.

To try adnek on your own machine first, follow [Getting started](../getting-started.md).

## Choose a path

| If you… | Use | Effort | High availability |
|---|---|---|---|
| have one Linux server and no platform yet | [Docker Compose on a VPS](docker-compose-vps.md): Caddy with automatic HTTPS | Low | No |
| already run Coolify | [Coolify](coolify.md) | Low, from the UI | No |
| already run Dokploy | [Dokploy](dokploy.md) | Low, from the UI | No |
| want Kubernetes on one server, with room to add nodes | [k3s](k3s.md): Traefik and cert-manager | Medium | No on one node |
| have a cluster, need high availability, or expect more than ~50M events a month | [Kubernetes (Helm)](kubernetes-helm.md) | High: datastores on operators, external NATS and Valkey | Yes |
| deploy the Helm chart from Git with Argo CD or Flux | [GitOps](gitops.md), on top of the Helm guide | High | As Helm |

One server (any of the first four rows) handles up to about 50M events a month. Move to the Helm chart for high
availability or for more traffic, not for speed ([Sizing](#sizing)).

How the paths differ in practice:

- **TLS and tracking hosts.** Every path gets certificates automatically. With Docker Compose, Caddy also gets one for
  a new tracking host on its first request. Coolify and Dokploy serve only host names you add to the resource, so you
  add each tracking host there and redeploy. On k3s and Helm you list it under `ingress.trackingHosts` and run
  `helm upgrade`.
- **First administrator.** All paths can create it from environment variables (`ADNEK_ADMIN_EMAIL`), from a one-time
  setup link in the log, or with `adnek bootstrap`. Dokploy's compose file does not pass `ADNEK_ADMIN_EMAIL`.
- **Read-only ClickHouse user with row policies.** Docker Compose and Coolify set it up; with Helm you create it
  yourself; the Dokploy and k3s files do not have it yet ([Configuration](../configuration.md#read-only-clickhouse-user)).

## Versions

Pin a release version (`ADNEK_VERSION=0.0.1`, `helm install --version 0.0.1`) on production instances. The guides
describe the current state of the `develop` branch. Features listed under "Unreleased" in the
[CHANGELOG](../../CHANGELOG.md) need a `develop` build until the next release. The release channels are in
[Upgrading › Release channels](../upgrading-and-backup.md#release-channels).

## After installing

1. Put the snippet on your website, or add an app SDK: [Tracking](../tracking/README.md).
2. Set up backups and read how upgrades work: [Upgrading and backup](../upgrading-and-backup.md).
3. Set up monitoring and go through the security checklist: [Operations](../operations.md).
4. Look up any setting: [Configuration](../configuration.md).

## Sizing

The one sizing table for every guide. An event is one pageview, custom event, outlink or download. The numbers are
starting points from benchmarks on a developer laptop ([Performance](../performance.md)); check them against your
traffic.

| Tier | Events / month | Topology | Server or nodes |
|---|---|---|---|
| S | up to ~1M | One process with every role on one server: [Docker Compose](docker-compose-vps.md), [Coolify](coolify.md), [Dokploy](dokploy.md), [k3s](k3s.md), or Helm `mode: all` ([`ci/small-values.yaml`](../../deploy/helm/adnek/ci/small-values.yaml)) | 2 vCPU, 4 GB RAM, 40 GB SSD |
| S | 1M–5M | Same | 2 vCPU, 8 GB RAM, 80–120 GB SSD |
| S | 5M–50M | Same, still one server | 4 vCPU, 16 GB RAM; disk 1.5 GB per 1M events kept, plus backups |
| Small HA | up to ~50M, where every workload needs 2 replicas | Helm `mode: all` × 2 with external NATS and Valkey ([`ci/ha-small-values.yaml`](../../deploy/helm/adnek/ci/ha-small-values.yaml)) | [Topologies and real cost](kubernetes-helm.md#topologies-and-real-cost) |
| M | ~50M–500M | Helm `mode: split` ([`ci/medium-values.yaml`](../../deploy/helm/adnek/ci/medium-values.yaml)): collector, worker, api 2–4 each, NATS × 3 (R3), Valkey, CloudNativePG, ClickHouse 1 shard × 2 replicas + Keeper × 3 | Several nodes, for example 16 vCPU / 64 GB in total |
| L | beyond | As M plus MCP pods, HPAs on every tier ([`ci/large-values.yaml`](../../deploy/helm/adnek/ci/large-values.yaml)), ClickHouse with several shards, dedicated collector nodes | For example 32 vCPU / 128 GB in total, growing with shards |

Why one server covers up to ~50M: 50M events a month average about 20 events per second, and one process sustained
12,500 events per second (p99 47 ms) in the benchmark. Throughput is not the limit; RAM for ClickHouse and disk are.
Reports over a month of a 5M website take 0.1–0.7 s. adnek's memory grows with live visits (157 MB idle, 1.5 GB at
12,500 events per second). ClickHouse stores about 580 bytes per event (5M events a month kept for 25 months ≈ 75 GB).
The worker's ceiling is about 13–15k events per second per process. The tier hardware itself has not been benchmarked
yet ([Performance › Not yet measured](../performance.md#not-yet-measured)).

## Requirements

- PostgreSQL 17 (metadata, users, settings) and ClickHouse 25.8 (events).
- With split roles: an external NATS JetStream cluster, and Valkey (or another Redis-compatible store) with more than
  one worker.
- `linux/amd64` or `linux/arm64`.
- Single-process installs (Docker Compose, Coolify, Dokploy, Helm `mode: all`) keep the event queue on local disk. It
  takes half the free space of that volume at start, up to 10 GiB, and needs at least 1 GiB free;
  `ADNEK_QUEUE_MAX_BYTES` sets the size ([Configuration](../configuration.md#queue-and-visits)).
