# Performance

What has been measured so far, and what has not. All numbers come from a developer laptop (Intel i7-1360P,
16 threads, 32 GB RAM, Docker Desktop on Windows), not from production hardware; read them as a lower bound for the
code and a guide to the bottlenecks, not as capacity planning.

## Ingest

| Setup | Result |
|---|---|
| One `--roles=all` process, no resource limits | ~12,500 events/s sustained (p99 47 ms, visible in reports < 1 s after the `202`); the worker tops out at ~13–15k events/s |
| One process limited to 4 CPUs (M-tier limits) | 10,000 events/s (p99 69 ms, lag 0.8 s) |
| Role split, collector limited to 2 CPUs | ~5,000 events/s per collector; the worker needs less than one core |

Memory grows with live visits: about 157 MB idle and 1.5 GB at 12,500 events/s in one process. ClickHouse stores
about 580 bytes per event.

## Queries

100M events over 30 days, cold caches, ClickHouse limited to 8 CPUs:

| Report | Time |
|---|---|
| Overview KPIs (one website) | 0.68 s |
| Session KPIs (bounce rate, visit duration) | 0.24 s |
| Overview of a group of three websites | 1.65 s |

Closed days are served from validated daily rollups; the open day and breakdowns the rollups do not cover (pages,
event names, custom properties, filtered views) run live and take longer (1.4–3.5 s at this size). A small website (up to
~5M events/month) answers month reports in 0.1–0.7 s.

## Not yet measured

- Real tier hardware (S: 2 vCPU / 8 GB, M: 16 vCPU / 64 GB, L: 32 vCPU / 128 GB). Results from such machines are
  pending.
- Replicated or sharded ClickHouse, and HPA scale-out under real load.

Sizing recommendations derived from these numbers: [Installing › Sizing](install/README.md#sizing).
