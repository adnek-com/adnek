# Install on Kubernetes with Helm

For more than one VM, high availability or > ~50M events/month use the Helm chart
(`oci://ghcr.io/adnek-com/charts/adnek`, source `deploy/helm/adnek`): collector, worker and api Deployments (or one
all-in-one Deployment), optional mcp pods, HPAs, PodDisruptionBudgets, a migration hook Job, Ingress, NetworkPolicies,
ServiceMonitor, non-root read-only pods. Datastores run on operators (CloudNativePG, Altinity
ClickHouse, NATS, Valkey). Step by step (datastores, connection Secret, install, bootstrap):
[deploy/README.md › Tier M/L](../../deploy/README.md#tier-ml-kubernetes); all values:
[`values.yaml`](../../deploy/helm/adnek/values.yaml). A single-node k3s server with HTTPS: [k3s guide](k3s.md).

```sh
helm install adnek oci://ghcr.io/adnek-com/charts/adnek --version 0.0.1 \
  --set secrets.existingSecret=adnek-connections \
  --set ingress.enabled=true --set ingress.host=analytics.example.com \
  --set config.ADNEK_BASE_URL=https://analytics.example.com \
  --set config.ADNEK_TRUSTED_PROXIES=10.244.0.0/16   # your ingress controller's pod CIDR
```
## Topology: role split or all-in-one

`mode` picks the layout. Sizing examples that also run in CI (`make helm-lint`): [`ci/small-values.yaml`](../../deploy/helm/adnek/ci/small-values.yaml),
[`ci/medium-values.yaml`](../../deploy/helm/adnek/ci/medium-values.yaml), [`ci/large-values.yaml`](../../deploy/helm/adnek/ci/large-values.yaml).

| Tier | `mode` | Pods | Needs | Example |
|---|---|---|---|---|
| S, up to ~5M events/month | `all` | 1 pod with every role and the embedded NATS queue (Recreate rollouts) | Postgres, ClickHouse | `small-values.yaml`: 0.5–2 GB, the queue on a PVC |
| M, up to ~50M, HA | `split` | collector, worker, api (2+ each), HPA on collector and api | + NATS JetStream (R3), Valkey | `medium-values.yaml` |
| L, beyond, multi-zone | `split` | + `mcp` in its own pods, HPA on every tier, hard spread across nodes, NetworkPolicies, `existingSecret` | same | `large-values.yaml` |

- **Components.** `components.<name>` is one Deployment + Service (+ HPA, PDB) with its own `roles`, `replicas`,
  `resources`, `autoscaling`, `pdb`, `env`, `volumes`. `components.mcp.enabled=true` moves MCP (AI clients) to its
  own pods: the Ingress then sends `/mcp` there; set `components.api.roles=api,web`.
- **Checks at render time.** In-memory sessions only work with one worker process: the chart refuses more than one
  worker pod (or an HPA on it) without `secrets.valkeyURL`, the split mode without `secrets.natsURL`, and
  `mode: all` with the embedded queue and more than one replica. With `secrets.existingSecret` it reads that Secret at
  install time (`lookup`); `helm template` and a client-side `--dry-run` cannot see it and skip those checks
  (`--dry-run=server` runs them). `values.schema.json`
  rejects unknown keys and malformed URLs.
- **Embedded queue (`mode: all`).** With the default emptyDir (`sizeLimit` 2Gi) the chart sets
  `ADNEK_QUEUE_MAX_BYTES` to 1 GiB; with `all.natsVolume` the queue sizes itself from that volume (half its free
  space, up to 10 GiB); `all.env.ADNEK_QUEUE_MAX_BYTES` overrides both.
- **Autoscaling and disruptions.** HPAs scale on CPU (metrics-server required); the worker can scale too, as all
  workers share one durable JetStream consumer. Every component has a PodDisruptionBudget (`maxUnavailable: 1`), and
  pods spread across nodes and zones (`topologySpread.hostname` / `.zone`: `ScheduleAnyway` by default,
  `DoNotSchedule` for a hard rule; tainted nodes such as the control plane are not counted). Spread is applied at
  scheduling only: after a drain and uncordon the pods stay where they were rescheduled until the next rollout.
- **Probes.** `startupProbe` (`/healthz`, up to 60 s), `livenessProbe` (`/healthz`, no dependencies, so a database
  outage never restarts pods) and `readinessProbe` (`/readyz`: Postgres, ClickHouse, NATS, Valkey as the role needs).
- **Migrations** run once per install/upgrade in the `pre-install,pre-upgrade` hook Job, never on pod start
  (`ADNEK_MIGRATE_ON_START=false`), so many replicas never race on the schema.
- **NetworkPolicy** (on by default; `networkPolicy.enabled=false` turns it off): HTTP only from
  `networkPolicy.ingressFrom` (empty = from anywhere; e.g. the ingress controller's namespace), the metrics port
  (`/metrics`, unauthenticated) only from `networkPolicy.metricsFrom` (empty = from nowhere); the worker accepts no HTTP
  traffic. Egress is left open; lock down NATS and Valkey on their side (below). Policies only take effect with a CNI
  that enforces them (Calico, Cilium, k3s, most managed clusters).
- **Monitoring:** `serviceMonitor.enabled=true` (Prometheus Operator) scrapes port 9090 of every component; set
  `networkPolicy.metricsFrom` to Prometheus' namespace with it (the chart refuses to render a ServiceMonitor the
  NetworkPolicy would block).
- **Read-only ClickHouse user** (optional, recommended): `secrets.clickhouseReadURL` (or the key
  `ADNEK_CLICKHOUSE_READ_URL` of `existingSecret`) runs the analytics queries as a user that can only read, within
  fixed limits; how to create it: [Read-only ClickHouse user](../configuration.md#read-only-clickhouse-user).
- **Pods** run as user 65532, non-root, read-only root filesystem, no capabilities, RuntimeDefault seccomp, no service
  account token.

**External NATS JetStream cluster.** The chart does not bundle NATS; install the official chart next to it (a
subchart would tie NATS upgrades to adnek releases):

```sh
helm repo add nats https://nats-io.github.io/k8s/helm/charts/
kubectl create secret generic nats-auth --from-literal=password="$(openssl rand -hex 24)"
helm install nats nats/nats -f deploy/k8s/examples/nats-values.yaml     # 3 nodes, JetStream on PVCs, auth
# then: secrets.natsURL=nats://adnek:<password>@nats:4222 and config.ADNEK_NATS_REPLICAS=3 (chart default)
```

adnek creates its stream with `ADNEK_NATS_REPLICAS` replicas (match the NATS node count: 3 survives one node).
Size the JetStream storage so it buffers a ClickHouse outage (24–72 h of events at ~1 KB each), and give every NATS
node **at least 11 GiB** of file store (`config.jetstream.fileStore.pvc.size`, or `.maxSize`): adnek reserves
`ADNEK_QUEUE_MAX_BYTES` (default 10 GiB) for events plus a tenth for dead letters; lower it for a smaller store.
With less NATS refuses it (`no suitable peers for placement, insufficient storage`) and
the collector and worker pods crash-loop. On first start the pods may also restart once while the NATS cluster
elects its leader (`ensure stream … context deadline exceeded`); that clears on its own.

**Valkey** holds the live visit sessions once more than one worker runs. A managed Redis-compatible service or a
Valkey chart with a replica and Sentinel both work; losing it only splits the visits that were open at that moment.

## Ingress and datastore security

**Trusted proxies.** `ADNEK_TRUSTED_PROXIES` defaults to empty in the chart: `X-Forwarded-For` is ignored and every
visitor gets the ingress pod's address (wrong visitor counts, geo, IP exclusions and per-IP limits, but nothing can be
spoofed; `helm install` prints a warning). Set it to the pod CIDR of your ingress controller only
(`kubectl get pods -n ingress-nginx -o wide`, or the cluster pod CIDR). Never trust a broad range such as `10.0.0.0/8`:
a `LoadBalancer` Service with `externalTrafficPolicy: Cluster` SNATs clients to node addresses, which then fall inside
the trusted range, and every client can forge `X-Forwarded-For` (bypassing login and token rate limits, forging audit
log IPs and visitor ids).

**Slow clients.** adnek cuts header and body reads after `ADNEK_HTTP_READ_TIMEOUT` (15 s). Bound them at the ingress
too, but keep its upstream read timeout above the 10-minute SSE stream (`/api/v1/sites/{id}/live`). ingress-nginx:
`client-header-timeout: "10"` and `client-body-timeout: "15"` in the controller ConfigMap, and the annotation
`nginx.ingress.kubernetes.io/proxy-read-timeout: "660"` under `ingress.annotations`. The compose Caddyfile sets
`read_header 10s` / `read_body 15s` and no write timeout.

**NATS and Valkey need authentication.** Without it any pod in the cluster can publish events into any tenant
(`adnek.events.*`) or read and rewrite visitor sessions. [`nats-values.yaml`](../../deploy/k8s/examples/nats-values.yaml)
enables user/password auth from a Secret (`ADNEK_NATS_URL=nats://adnek:<password>@nats:4222`, `tls://…` with TLS);
for Valkey set `requirepass`/ACLs and use `ADNEK_VALKEY_URL=redis://:<password>@valkey:6379` (`rediss://` with TLS).
The worker also drops events whose organization does not match the site's. Restrict both ports to the adnek pods with
a NetworkPolicy (the chart's `networkPolicy` covers only the adnek pods, as label selectors of your NATS/Valkey
installs differ), e.g.:

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: { name: nats-clients-adnek-only }
spec:
  podSelector: { matchLabels: { app.kubernetes.io/name: nats } }   # and one like it for Valkey (port 6379)
  policyTypes: [Ingress]
  ingress:
    - from: [{ podSelector: { matchLabels: { app.kubernetes.io/name: adnek } } }]
      ports: [{ port: 4222 }]
    - from: [{ podSelector: { matchLabels: { app.kubernetes.io/name: nats } } }]   # cluster routes, monitoring
      ports: [{ port: 6222 }, { port: 8222 }]
```

## Backups and restore on Kubernetes

The same stores as with compose ([Upgrading and backup](../upgrading-and-backup.md#backups-and-restore)). The NATS backlog needs no backup; the Secret with `ADNEK_SECRET_KEY` does
(keep it in your secret manager, e.g. External Secrets or Sealed Secrets).

**Postgres (CloudNativePG).** [`postgres-cnpg.yaml`](../../deploy/k8s/examples/postgres-cnpg.yaml) archives WAL
continuously and takes a daily base backup to S3 with the Barman Cloud plugin, so any point in time within the
retention (30 days) can be restored. On-demand backup before an upgrade:

```sh
kubectl cnpg backup adnek-pg --method plugin --plugin-name barman-cloud.cloudnative-pg.io
kubectl get backups.postgresql.cnpg.io        # PHASE completed
```

CNPG restores into a **new** cluster bootstrapped from the object store:

```yaml
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: adnek-pg-restore
spec:
  instances: 3
  imageName: ghcr.io/cloudnative-pg/postgresql:17
  storage: { size: 20Gi }
  bootstrap:
    recovery:
      source: origin
      database: adnek
      owner: adnek
      # recoveryTarget: { targetTime: "2026-12-10 03:00:00+00" }   # point in time; omit for the latest state
  externalClusters:
    - name: origin
      plugin:
        name: barman-cloud.cloudnative-pg.io
        parameters:
          barmanObjectName: adnek-pg-backup
          serverName: adnek-pg
```

```sh
kubectl scale deploy -l app.kubernetes.io/instance=adnek --replicas=0   # HPAs pause while a Deployment is at 0
kubectl apply -f adnek-pg-restore.yaml && kubectl wait cluster/adnek-pg-restore --for=condition=Ready --timeout=30m
# put adnek-pg-restore-rw into ADNEK_POSTGRES_URL of your Secret (password: Secret adnek-pg-restore-app), then
kubectl scale deploy -l app.kubernetes.io/instance=adnek --replicas=2   # HPAs take over again from here
```

With the URL in the chart values (`secrets.postgresURL`) instead, `helm upgrade` with the new URL does the switch: the
migration Job runs against the restored database (a no-op) and Deployments without an HPA return to their
`replicas`; those with an HPA stay at 0 until the `kubectl scale` above.

Give the restored cluster its own `plugins` section (and a new `serverName`) before it archives WAL itself, so it
never writes into the origin's backup path.

**ClickHouse (Altinity operator).** Native `BACKUP … ON CLUSTER` to S3 needs no extra tooling; run it daily from a
CronJob with a ClickHouse user that holds the `BACKUP` grant (the credentials Secret `adnek-ch-backup` has
`CLICKHOUSE_PASSWORD`, `S3_URL` like `https://s3.eu-central-1.amazonaws.com/my-bucket/adnek-ch`, `S3_KEY_ID`,
`S3_SECRET`):

```yaml
apiVersion: batch/v1
kind: CronJob
metadata:
  name: adnek-clickhouse-backup
spec:
  schedule: "30 3 * * *"
  concurrencyPolicy: Forbid
  jobTemplate:
    spec:
      backoffLimit: 2
      template:
        spec:
          restartPolicy: Never
          containers:
            - name: backup
              image: clickhouse/clickhouse-server:25.8
              envFrom: [{ secretRef: { name: adnek-ch-backup } }]
              command: [sh, -c]
              args:
                - >-
                  clickhouse-client --host clickhouse-adnek --user backup --password "$CLICKHOUSE_PASSWORD"
                  --query "BACKUP DATABASE adnek ON CLUSTER adnek TO S3('$S3_URL/$(date +%F)', '$S3_KEY_ID', '$S3_SECRET')"
```

Restore with adnek scaled to 0 (as above), on any ClickHouse pod:

```sql
DROP DATABASE IF EXISTS adnek ON CLUSTER adnek SYNC;
RESTORE DATABASE adnek ON CLUSTER adnek FROM S3('https://s3.eu-central-1.amazonaws.com/my-bucket/adnek-ch/2026-12-10', '<key id>', '<secret>');
```

For large datasets make the daily backups incremental (`SETTINGS base_backup = S3('…/2026-12-07', …)`, a full one
weekly) and expire old prefixes with an S3 lifecycle rule. If you already run
[clickhouse-backup](https://github.com/Altinity/clickhouse-backup) as a sidecar, `clickhouse-backup create_remote`
(daily) and `clickhouse-backup restore_remote --rm <name>` on one replica per shard do the same.

**Test restores** monthly into a scratch namespace (restore both stores there, install the chart against them,
compare `SELECT count() FROM adnek.events` and the site list with production).

## What has been verified on a cluster

Installed on kind (Kubernetes 1.37, 1 control plane + 2 workers in two zones, image built from f9e5162) on
2026-12-11. The CI job `helm-install` repeats the `mode: all` part on every push (`deploy/k8s/ci-deps.yaml`,
`ci/kind-values.yaml`, `deploy/k8s/ci-smoke.sh`).

- **`mode: split`** (`ci/medium-values.yaml` adapted: no TLS, local image, ServiceMonitor off) against CloudNativePG
  1.31 (2 instances, `sslmode=require`, Barman Cloud plugin to MinIO), single-node ClickHouse 25.8, the official NATS
  chart with `nats-values.yaml` (3 nodes, JetStream R3, auth) and Valkey with a password; ingress-nginx 1.12 with a
  tracking host. The migration Job ran once per install/upgrade (about 5 s, re-runs are no-ops); all pods became
  ready; HPAs read CPU from metrics-server; PDBs, Ingress routing (collector paths, `/mcp`, UI; only collector paths
  on the tracking host) worked.
- **Smoke test** through the ingress: bootstrap, password set via the setup link, login with the session cookie
  served by both api pods, pageviews to `/api/event` read back with `POST /api/v1/query`, MCP `initialize` on `/mcp`.
- **HA:** deleting a collector and a worker pod during 600 events, a `helm upgrade` with a changed value (rolling, all
  pods replaced) during 900 events and `kubectl drain` of a worker node during 900 events lost and duplicated
  nothing (every 202 was counted exactly once). Draining the second worker too stopped at one pod per component
  (`Cannot evict pod as it would violate the pod's disruption budget`). CloudNativePG moved the primary off the
  cordoned node by itself.
- **`mode: all`** (`ci/small-values.yaml` adapted) with `existingSecret` and the queue on a PVC: install, smoke test,
  pod deletion, `helm upgrade` (Recreate, migration re-run); the `lookup` guard refused `all.embeddedNATS=false`
  without `ADNEK_NATS_URL` on `helm upgrade --dry-run=server`.
- **Backups:** a CloudNativePG on-demand backup (`Backup`, `method: plugin`) to MinIO and the restore manifest above
  (latest state, so WAL replay included a site created after the base backup), then the chart switched to the
  restored cluster; ClickHouse `BACKUP DATABASE adnek TO S3(…)` and `RESTORE` on a single node (2,500 events back).

**NetworkPolicy enforcement** and **TLS at the ingress with cert-manager** (admin host and a tracking host) were
verified on k3s, see [k3s › What has been verified](k3s.md#what-has-been-verified). Policies need a CNI that
enforces them (k3s' embedded controller, Calico, Cilium).

Not verified yet: real Let's Encrypt issuance on a public cluster, `BACKUP … ON CLUSTER` and the Altinity operator
(replicated ClickHouse), the ServiceMonitor (no Prometheus Operator), HPA scale-out under real load, and
`components.mcp.enabled`.

Upgrades: [Upgrading and backup › Upgrades](../upgrading-and-backup.md#upgrades). Every `ADNEK_*` variable:
[Configuration](../configuration.md#environment-reference) (non-secret ones go under `config`, secrets under `secrets`).
