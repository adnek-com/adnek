# Install on Kubernetes with Helm

Use the Helm chart (`oci://ghcr.io/adnek-com/charts/adnek`, source `deploy/helm/adnek`) for more than one server, for
high availability or for more than ~50M events a month. It runs collector, worker and api Deployments (or one
Deployment with every role), optional mcp pods, HPAs, PodDisruptionBudgets, a migration Job, an Ingress,
NetworkPolicies and a ServiceMonitor, with non-root, read-only pods. All values: [`values.yaml`](../../deploy/helm/adnek/values.yaml).

The datastores are not part of the chart: Postgres on the CloudNativePG operator, ClickHouse as a StatefulSet, on the
Altinity operator or as a managed service, NATS from its official chart, and Valkey from any chart or a managed
service. One server with HTTPS: [k3s](k3s.md). From Git with Argo CD or Flux: [GitOps](gitops.md).

> **Names used in this guide:** admin host `analytics.example.com` (UI, API, MCP; you sign in here), website
> `www.example.org`, its first-party tracking host `analytics.example.org`. Replace them with your own.

**Contents:** [Install](#install) · [Topologies and real cost](#topologies-and-real-cost) ·
[What the chart does](#what-the-chart-does) · [Ingress and datastore security](#ingress-and-datastore-security) ·
[Network traffic](#network-traffic) · [ClickHouse on a hardened cluster](#clickhouse-on-a-hardened-cluster) ·
[Backups](#backups-and-restore-on-kubernetes) · [Troubleshooting](#troubleshooting) ·
[What has been verified](#what-has-been-verified-on-a-cluster)

## Install

Before you start: a cluster with an ingress controller and cert-manager (or another way to get certificates),
metrics-server for the HPAs, Helm 3.8 or newer, and a DNS record for the admin host.

1. **Datastores.** Examples are in [`deploy/k8s/examples`](../../deploy/k8s/examples):
   - Postgres: [`postgres-cnpg.yaml`](../../deploy/k8s/examples/postgres-cnpg.yaml) (CloudNativePG, 3 instances,
     backups to S3, the [row-level security roles](#cloudnativepg-and-the-row-level-security-roles)).
   - ClickHouse: [`clickhouse.yaml`](../../deploy/k8s/examples/clickhouse.yaml) (Altinity operator, Keeper × 3,
     1 shard × 2 replicas; create the `adnek` database with the `Replicated` engine before the first migration, as the
     file says), the single-node [hardened manifest](#clickhouse-on-a-hardened-cluster), or a managed service. Add the
     [read-only user and its row policies](../configuration.md#read-only-clickhouse-user).
   - NATS JetStream with authentication ([below](#external-nats-jetstream-cluster)) and Valkey with a password, for
     `mode: split` or more than one pod.
2. **Connection Secret.** Every key becomes an environment variable of every adnek pod and of the migration Job:

   ```sh
   kubectl create namespace adnek
   kubectl -n adnek create secret generic adnek-connections \
     --from-literal=ADNEK_POSTGRES_URL='postgres://adnek:...@adnek-pg-rw:5432/adnek?sslmode=require' \
     --from-literal=ADNEK_CLICKHOUSE_URL='clickhouse://adnek:...@clickhouse-adnek:9000/adnek' \
     --from-literal=ADNEK_CLICKHOUSE_READ_URL='clickhouse://adnek_reader:...@clickhouse-adnek:9000/adnek' \
     --from-literal=ADNEK_NATS_URL='nats://adnek:...@nats:4222' \
     --from-literal=ADNEK_VALKEY_URL='redis://:...@valkey:6379' \
     --from-literal=ADNEK_SECRET_KEY="$(openssl rand -base64 32)"
   ```

   Keep a copy of `ADNEK_SECRET_KEY` outside the cluster ([what it is for](../configuration.md#without-a-secret-key)).
   The keys the chart reads are listed in [GitOps › The Secret](gitops.md#the-secret).
3. **Values.** Take `mode` and the component settings from the `ci/*-values.yaml` file of your
   [topology](#topologies-and-real-cost), without its `secrets` and `allowExampleHosts`, and set at least:

   ```yaml
   secrets: { existingSecret: adnek-connections }
   config:
     ADNEK_BASE_URL: https://analytics.example.com
     ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES: "true"
     ADNEK_TRUSTED_PROXIES: 10.244.0.0/16        # your ingress controller's pod CIDR
   ingress:
     enabled: true
     className: nginx
     host: analytics.example.com
     annotations: { cert-manager.io/cluster-issuer: letsencrypt }
     tls: [{ secretName: adnek-tls, hosts: [analytics.example.com] }]
   networkPolicy:
     ingressFrom:
       - namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: ingress-nginx } }
   ```

   `ADNEK_TRUSTED_PROXIES` and `networkPolicy.ingressFrom` go together: trust `X-Forwarded-For` from the pod network
   only while the NetworkPolicy lets nothing but the ingress controller reach adnek
   ([Trusted proxies](#ingress-and-datastore-security)). The chart refuses to render while a host still contains
   `example.com`.
4. **Install:**

   ```sh
   helm install adnek oci://ghcr.io/adnek-com/charts/adnek --version 0.0.1 -n adnek -f values.yaml --wait
   ```
5. **First administrator.** Run `adnek bootstrap` in an api pod (`adnek-all` in `mode: all`; the chart's install
   notes print the command):

   ```sh
   kubectl -n adnek exec deploy/adnek-api -- /adnek bootstrap --admin-email you@example.com \
     --org "My Org" --site "My Site" --domain example.org
   ```

   It prints a one-time setup link, the website id and the snippet. Without `kubectl exec`: set
   `config.ADNEK_ADMIN_EMAIL` with the Secret key `ADNEK_ADMIN_PASSWORD`, and `config.ADNEK_BOOTSTRAP_SITE_DOMAIN` for
   the first website ([GitOps](gitops.md#first-administrator-and-website-without-kubectl-exec)).

**Verify:**

```sh
kubectl -n adnek get pods,ingress,hpa                       # all pods Running and Ready
curl -fsS https://analytics.example.com/readyz              # {"status":"ok",…}
kubectl -n adnek logs deploy/adnek-api | grep 'row policies'   # active for the read user
```

The migration Job runs before the Deployments on every install and upgrade. Upgrades:
[Upgrading and backup › Upgrades](../upgrading-and-backup.md#upgrades).

## Topologies and real cost

`mode` picks the layout. Which tier fits which traffic: [Sizing](README.md#sizing). Every example also runs in CI
(`make helm-lint`).

| Topology | `mode` | adnek pods | Datastores | Memory requests (from the repository's files) |
|---|---|---|---|---|
| Single pod ([`ci/small-values.yaml`](../../deploy/helm/adnek/ci/small-values.yaml)) | `all` | 1 with every role and the embedded queue, Recreate rollouts | Postgres, ClickHouse | adnek 0.5–1 GiB + ClickHouse 1 GiB + Postgres 0.25–0.5 GiB ≈ **1.75–2.5 GiB** |
| Small HA ([`ci/ha-small-values.yaml`](../../deploy/helm/adnek/ci/ha-small-values.yaml)) | `all`, `all.embeddedNATS: false` | 2 with every role, PDB, one per node | + NATS × 3 (R3), Valkey | adnek 2 × 256 MiB + ClickHouse 1 GiB + CloudNativePG 2 × 512 MiB + NATS 3 × 128 MiB + Valkey 64 MiB ≈ **3 GiB** |
| Split ([`ci/medium-values.yaml`](../../deploy/helm/adnek/ci/medium-values.yaml), [`ci/large-values.yaml`](../../deploy/helm/adnek/ci/large-values.yaml)) | `split` | collector, worker, api (2+ each, HPAs), optional `mcp` | same, ClickHouse replicated | adnek 1.75 GiB (6 pods) + ClickHouse 2 × 4 GiB + Keeper 3 × 256 MiB + CloudNativePG 3 × 512 MiB + NATS + Valkey ≈ **12.5 GiB** |

Measured at idle (Docker, 2026-12-13, one container each): adnek with every role 143 MiB, ClickHouse 25.8 with the
small-node tuning of the [hardened manifest](../../deploy/k8s/hardened/clickhouse.yaml) 317 MiB, Postgres 17 47 MiB,
a NATS 2.15 JetStream node 7 MiB, Valkey 8 12 MiB. Under load adnek grows with live visits (1.5 GB at 12,500
events/s in one process, [Performance](../performance.md)); NATS grows with the backlog it holds in memory caches,
ClickHouse with report size. The requests above are the floor the scheduler reserves, not a capacity figure; measured
numbers per pod under load on cluster hardware are pending.

**Small HA** keeps one Deployment (every role in each pod) but moves the queue and the visit sessions out of the pod,
because two pods cannot share the embedded queue or in-memory sessions. That adds two stateful systems: a NATS
JetStream cluster (3 nodes for R3, so one node may fail) and Valkey. Going from one pod to HA therefore adds about
1 GiB of requests and two more systems to run and back up, on top of the second replica.

**NATS on emptyDir instead of PVCs.** In clusters without PVCs, the NATS file store can live in the pod's ephemeral
storage (in the NATS chart, `config.jetstream.fileStore.pvc.enabled: false`; not tested with adnek yet). With R3 one
NATS pod may restart and catches up from the other two. If all three restart at once (a full cluster restart, a node
pool replacement), the backlog is lost: events the collector already answered with `202` but the worker had not yet
written to ClickHouse, normally a few seconds' worth, during a ClickHouse outage everything since it began. adnek
recreates its stream at start. Ephemeral storage is usually small: lower `ADNEK_QUEUE_MAX_BYTES` (e.g. `1073741824`
for 1 GiB, set under `all.env` or `components.<name>.env`) and give each NATS node at least 1.1 times that as
`config.jetstream.fileStore.maxSize` plus an `ephemeral-storage` request; a full queue makes the collector answer
`503` until the worker catches up.

### What the chart does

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
- **Migrations** run once per install/upgrade in a Job, never on pod start (`ADNEK_MIGRATE_ON_START=false`), so many
  replicas never race on the schema. `migrations.hook` picks how the Job is ordered: `helm` (default) is a
  `pre-install,pre-upgrade` hook; `argocd` an Argo CD Sync hook in sync wave `-1`, after your Secret in wave `-2` and
  before the Deployments; `none` a plain Job named after a hash of its spec (a new image renders a new Job), which
  nothing orders: pods that start before it finished restart until the schema is there. Details:
  [GitOps](gitops.md).
- **NetworkPolicy** (on by default; `networkPolicy.enabled=false` turns it off): HTTP only from
  `networkPolicy.ingressFrom` (empty = from anywhere; e.g. the ingress controller's namespace), the metrics port
  (`/metrics`, unauthenticated) only from `networkPolicy.metricsFrom` (empty = from nowhere); the worker accepts no HTTP
  traffic. Egress stays open unless `networkPolicy.egress.enabled=true` ([Network traffic](#network-traffic)); lock
  down NATS and Valkey on their side as well (below). Policies only take effect with a CNI that enforces them (Calico,
  Cilium, k3s, most managed clusters).
- **Monitoring:** `serviceMonitor.enabled=true` (Prometheus Operator) scrapes port 9090 of every component; set
  `networkPolicy.metricsFrom` to Prometheus' namespace with it (the chart refuses to render a ServiceMonitor the
  NetworkPolicy would block). `prometheusRule.enabled=true` adds the queue backlog alerts; opt in to more under
  `prometheusRule`: `targetDown` (a scraped pod down for 5 min), `noEvents` (no accepted event in `minutes`; for
  websites and apps with steady traffic), `dropRatio` (events dropped for host, tracking host, rate limit, exclusions or
  unsupported input above `ratio`; bot, DNT and consent drops are expected and not counted), `queryRejections`
  (more than `threshold` analytics queries refused with `429` in 15 min) and `orgMismatch` (queued events whose
  organization does not match their website or app: forged queue messages, critical).
- **GeoIP without a volume:** `geoip.download.enabled=true` gives every pod with the worker role an emptyDir and sets
  `ADNEK_GEOIP_URL` and `ADNEK_GEOIP_PATH`: the worker starts at once without geo, downloads this month's DB-IP City
  Lite file (last month's early in the month) in the background and uses it as soon as it is there; a failed download
  is retried every hour and never holds up the pod. The next month's file replaces it on the 2nd or 3rd of the month
  without a restart. It needs HTTPS to `download.db-ip.com` (with `networkPolicy.egress` the chart opens 443 for those
  pods). DB-IP Lite is
  [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/): show "IP Geolocation by DB-IP (https://db-ip.com)" where
  geo data is displayed ([GeoIP](../configuration.md#geoip-db-ip-lite)).
- **Read-only ClickHouse user** (optional, recommended): `secrets.clickhouseReadURL` (or the key
  `ADNEK_CLICKHOUSE_READ_URL` of `existingSecret`) runs the analytics queries as a user that can only read, within
  fixed limits; how to create it: [Read-only ClickHouse user](../configuration.md#read-only-clickhouse-user). Give it the
  [row policies](../configuration.md#row-policies) too and set `config.ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES: "true"`,
  so ClickHouse itself keeps each query to its organization.
- **Pods** run as user 65532, non-root, read-only root filesystem, no capabilities, RuntimeDefault seccomp, no service
  account token.
- **Service account.** The chart creates none; pods use the namespace's default. `serviceAccount.name` points the
  Deployments and the migration Job at an existing ServiceAccount, for example one your policies require or one that
  carries `imagePullSecrets`. Its token is still not mounted.
- **Init containers.** `components.<name>.initContainers`, `all.initContainers` and `migrations.initContainers` run
  containers before adnek or the migration starts, for example to wait for a database or fetch a CA. An init container
  without a `securityContext` gets the chart's restricted one, and a partial one is completed from it, so the pods
  still pass Pod Security `restricted`.

### External NATS JetStream cluster

The chart does not bundle NATS; install the official chart next to it (a subchart would tie NATS upgrades to adnek
releases):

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

api and mcp pods connect to NATS too: they pass settings changes between replicas for MCP resource subscriptions
(core NATS subjects `adnek.state.<org>.<site>`, no stream). The chart gives every component `ADNEK_NATS_URL` outside
`mode: all` with the embedded queue.

### Valkey

Valkey holds the live visit sessions once more than one worker runs. Point `ADNEK_VALKEY_URL` at one Service that
always reaches the current primary: a managed Redis-compatible service, or a Valkey chart's primary Service. Sentinel
addressing (a master set across Sentinel nodes) is not verified with adnek; with a Sentinel-managed install, use a
Service that follows the primary. Losing Valkey only splits the visits that were open at that moment.

## Ingress and datastore security

**Trusted proxies.** `ADNEK_TRUSTED_PROXIES` defaults to empty in the chart: `X-Forwarded-For` is ignored and every
visitor gets the ingress pod's address (wrong visitor counts, geo, IP exclusions and per-IP limits, but nothing can be
spoofed; `helm install` prints a warning). Set it to the addresses your ingress controller's pods get. On most
clusters that is the whole pod network (`kubectl get pods -n ingress-nginx -o wide` shows addresses from the cluster
pod CIDR, e.g. `10.244.0.0/16`, `10.42.0.0/16` on k3s), so every pod in the cluster could then forge
`X-Forwarded-For`. Trusting the pod CIDR is safe only together with `networkPolicy.enabled` (the default) and
`networkPolicy.ingressFrom` limited to the ingress controller's namespace, so no other pod reaches adnek's HTTP port.
Never trust a broad range such as `10.0.0.0/8`: a `LoadBalancer` Service with `externalTrafficPolicy: Cluster` SNATs
clients to node addresses, which then fall inside the trusted range, and every client can forge `X-Forwarded-For`
(bypassing login and token rate limits, forging audit log IPs and visitor ids).

**Behind a cloud load balancer.** A load balancer that forwards TCP (most cloud load balancers in front of an ingress
controller) hides the visitor's address: the ingress controller sees the load balancer's, and every visitor shares it.
Enable the PROXY protocol on both ends: on the load balancer (usually an annotation on the ingress controller's
`LoadBalancer` Service, e.g. `load-balancer.hetzner.cloud/uses-proxyprotocol: "true"` or
`service.beta.kubernetes.io/aws-load-balancer-proxy-protocol: "*"`; see your provider) and on the ingress controller,
trusting only the load balancer's source addresses. Traefik:

```yaml
# Traefik Helm values (or k3s' HelmChartConfig, see the k3s guide)
ports:
  websecure:
    proxyProtocol: { trustedIPs: ["10.0.0.2/32"] }   # the load balancer's (private) source address(es)
  web:
    proxyProtocol: { trustedIPs: ["10.0.0.2/32"] }
```

ingress-nginx: `use-proxy-protocol: "true"` and `proxy-real-ip-cidr: "10.0.0.2/32"` in the controller ConfigMap.
Keep the controller's forwarded-headers trust off for clients (Traefik `forwardedHeaders.trustedIPs` empty): it then
writes `X-Forwarded-For` from the PROXY header and replaces whatever the client sent, and adnek trusts the controller's
pods as above. `externalTrafficPolicy: Local` is not needed with the PROXY protocol. Turn both ends on together:
an ingress controller that expects the PROXY header rejects plain connections, and one that does not expects HTTP.

**Slow clients.** adnek cuts header and body reads after `ADNEK_HTTP_READ_TIMEOUT` (15 s). Bound them at the ingress
too, but keep its upstream read timeout above the 10-minute SSE stream (`/api/v1/sites/{id}/live`). ingress-nginx:
`client-header-timeout: "10"` and `client-body-timeout: "15"` in the controller ConfigMap, and the annotation
`nginx.ingress.kubernetes.io/proxy-read-timeout: "660"` under `ingress.annotations`. The compose Caddyfile sets
`read_header 10s` / `read_body 15s` and no write timeout.

**NATS and Valkey need authentication.** Without it any pod in the cluster can publish events into any tenant
(`adnek.events.*`) or read and rewrite visitor sessions. [`nats-values.yaml`](../../deploy/k8s/examples/nats-values.yaml)
enables user/password auth from a Secret (`ADNEK_NATS_URL=nats://adnek:<password>@nats:4222`, `tls://…` with TLS);
for Valkey set `requirepass`/ACLs and use `ADNEK_VALKEY_URL=redis://:<password>@valkey:6379` (`rediss://` with TLS).
The worker also drops events whose organization does not match that of the website or app. Restrict both ports to the adnek pods with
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

### CloudNativePG and the row-level security roles

Row-level security works best with two `NOLOGIN` roles the app
user may switch to: `adnek_app` (requests run as it) and `adnek_system` (owns the lookups that run before a request
knows its organization). CloudNativePG's app user (the `<cluster>-app` Secret) is neither superuser nor allowed
`CREATEROLE`, so adnek cannot create them itself. Without them migrations still run, row-level security binds the app
user itself (it owns the tables, so tenant isolation still holds), and every pod logs at start
`postgres: row-level security binds the database user itself: …`.

Declare the roles in the `Cluster` instead, with the app user as their member (as in
[`postgres-cnpg.yaml`](../../deploy/k8s/examples/postgres-cnpg.yaml)):

```yaml
spec:
  managed:
    roles:
      - { name: adnek_app, ensure: present, login: false, inherit: false }
      - { name: adnek_system, ensure: present, login: false, inherit: false }
      - name: adnek                                  # the bootstrap owner (initdb.owner), now also a member of both
        ensure: present
        login: true
        inRoles: [adnek_app, adnek_system]
        passwordSecret: { name: adnek-pg-app }       # keeps the password of the <cluster>-app Secret
```

Every `adnek migrate` (the migration Job, on each `helm upgrade` or Argo CD sync) sets up whatever is missing: it
grants the roles their table rights and hands the lookup functions to `adnek_system`. That works at any time, also
for a database that was installed before the roles existed; the startup warning disappears after the next migration
Job and pod restart. Without managed roles, a one-off as the superuser does the same:
`kubectl cnpg psql adnek-pg -- -c 'CREATE ROLE adnek_app NOLOGIN NOINHERIT; CREATE ROLE adnek_system NOLOGIN NOINHERIT; GRANT adnek_app, adnek_system TO adnek'`.
Letting the app user create roles (`ALTER ROLE adnek CREATEROLE`) works too (adnek then creates both roles at its
next migration), but grants it more than it needs. The SQL behind this is covered by integration tests on
PostgreSQL 17 (roles created later, and `CREATEROLE`); the `managed.roles` block itself has not been run against a
live CloudNativePG cluster yet ([Security checklist](../operations.md#security-checklist)).

## Network traffic

Without `networkPolicy.egress.enabled` the chart leaves egress open. With it, each pod may reach only what its roles
use, and the migration Job gets a NetworkPolicy of its own (ordered like the Job, so it exists before the Job's pod
starts). Needed in namespaces with a default-deny egress policy:

| Pod (role) | Destination | Port | Why |
| --- | --- | --- | --- |
| every pod, migration Job | cluster DNS (`kube-system`, `k8s-app: kube-dns`) | 53 UDP/TCP | names of the datastores and public hosts |
| collector | Postgres | 5432 | websites, apps and daily salts (at start, then refreshed) |
| collector | NATS | 4222 | publishes accepted events |
| collector | Valkey | 6379 | collector rate limit shared across pods (with `ADNEK_VALKEY_URL`) |
| worker | NATS | 4222 | consumes events, replays dead letters, backlog gauges |
| worker | ClickHouse | 9000 / 9440 (TLS) | writes events and visits, retention deletes |
| worker | Postgres | 5432 | websites, apps, goals, retention, event webhooks into the delivery outbox |
| worker | Valkey | 6379 | live visit sessions (required with more than one worker pod) |
| worker with `geoip.download` | `download.db-ip.com` | 443 | GeoIP download at start and monthly |
| worker | your data export bucket | 443 | the daily [raw data export](../data-export.md) uploads to the organization's S3-compatible endpoint (only when one is set up); not opened by the chart, see below |
| worker, api | your session recording bucket | 443 or yours | [session recordings](../tracking/recordings.md) with `ADNEK_RECORDINGS_S3_ENDPOINT`: the worker writes and expires, api plays and erases; not opened by the chart, see below |
| api, mcp | Postgres | 5432 | users, tokens, websites and apps, settings, audit log |
| api, mcp | ClickHouse | 9000 / 9440 (TLS) | analytics queries, daily rollups |
| api, mcp | Valkey | 6379 | sign-in and abuse limits shared across pods |
| api, mcp | NATS | 4222 | settings changes for MCP resource subscriptions on other replicas; **not opened by the chart yet**, see below |
| api | public internet | 465, 587 | SMTP (invitations, password resets, alert and report emails) |
| api | public internet | 443 | notification channels and webhooks (the outbox is delivered from api pods), SSO identity providers |
| api, mcp | public internet | 443 | OAuth client metadata documents of MCP clients |
| migration Job | Postgres, ClickHouse | 5432, 9000 / 9440 | schema migrations |

`mode: all` gets the union (NATS only with `all.embeddedNATS: false`); the rules follow each component's `roles`, so
`components.api.roles: api,mcp,web` gets the api and mcp rows. Datastore rules allow their ports to any address until
you set `to` (e.g. `networkPolicy.egress.postgres.to: [{ podSelector: { matchLabels: { cnpg.io/cluster: adnek-pg } } }]`);
change `ports` for non-default ports. "Public internet" is `0.0.0.0/0` and `::/0` without the private (RFC 1918, ULA),
link-local and CGNAT ranges, on `networkPolicy.egress.internet.ports` (`internet.enabled=false` closes it). Anything
inside your network goes into `networkPolicy.egress.extra` (rules for every pod): a mail relay, an SSO identity
provider with `ADNEK_SSO_PRIVATE_ISSUERS`, a webhook on another port, or NodeLocal DNSCache (`169.254.20.10`, also
add it to `dns.to`). The worker has no internet rule: with a [data export](../data-export.md), add the bucket to
`networkPolicy.egress.extra` (`to` the endpoint's address range or, in the cluster, the MinIO pods' selector, port 443 or
yours; a private endpoint also needs `ADNEK_EXPORT_PRIVATE_ENDPOINTS`); likewise the session recording bucket
(`ADNEK_RECORDINGS_S3_ENDPOINT`) for worker and api.

The egress rules do not yet let api and mcp pods reach NATS, although they connect to it at start when
`ADNEK_NATS_URL` is set, and fail to start if they cannot. Until the chart opens it, add NATS to
`networkPolicy.egress.extra` (for example `to` the NATS pods' selector, port 4222). Run `adnek dead-letters` in a
worker pod.

Outbound HTTP ignores `HTTPS_PROXY`, so a cluster that forces egress through a proxy cannot deliver webhooks, upload
exports or fetch client metadata.

## ClickHouse on a hardened cluster

ClickHouse is required, and self-hosted ClickHouse keeps its tables on local disk: it needs persistent storage. Pick
one of these:

**(a) A PVC, under Pod Security `restricted`.** [`deploy/k8s/hardened/clickhouse.yaml`](../../deploy/k8s/hardened/clickhouse.yaml)
is a single-node StatefulSet that passes the `restricted` profile: the image's `clickhouse` user (uid/gid 101,
`fsGroup` 101), `CLICKHOUSE_DO_NOT_CHOWN=1`, no capabilities, `RuntimeDefault` seccomp, a read-only root filesystem
with emptyDirs for `/tmp`, the logs and `users.d` (the image's entrypoint writes the user there). It carries the
small-node tuning as a ConfigMap (128 MiB mark cache, no uncompressed cache, at most 85% of the memory limit, at most
2 threads and 768 MiB per query, no system log tables), keeps its PVC when the StatefulSet is deleted
(`persistentVolumeClaimRetentionPolicy: Retain`, plus the Argo CD annotation `Delete=false,Prune=false`), and backs
up nightly to S3-compatible storage with the credentials in the server's environment (`from_env`), so the backup query
holds none. The same security settings are in [`deploy/k8s/k3s/deps.yaml`](../../deploy/k8s/k3s/deps.yaml) and the
operator example [`deploy/k8s/examples/clickhouse.yaml`](../../deploy/k8s/examples/clickhouse.yaml), which can mount
the same tuning ConfigMap. The optional read user comes from
[`deploy/compose/clickhouse-reader.xml`](../../deploy/compose/clickhouse-reader.xml) as the ConfigMap `clickhouse-reader`,
with its [row policies](../configuration.md#row-policies); the manifest's header says how to update it. The CI job
`helm-install` applies the manifest on every push in a kind namespace that enforces and warns on `restricted`
([`deploy/k8s/ci-hardened.sh`](../../deploy/k8s/ci-hardened.sh)): admitted without a warning, ready, queryable.

```sh
kubectl label namespace adnek pod-security.kubernetes.io/enforce=restricted
kubectl -n adnek apply -f deploy/k8s/hardened/clickhouse.yaml     # after creating the Secret clickhouse-credentials
# ADNEK_CLICKHOUSE_URL=clickhouse://adnek:<password>@clickhouse:9000/adnek
```

**(b) A managed ClickHouse service, over TLS.** Use the native protocol's TLS port and `secure=true`:

```sh
ADNEK_CLICKHOUSE_URL='clickhouse://adnek:<password>@<host>:9440/adnek?secure=true'
```

The certificate is verified against the system's CA bundle; for a private CA mount its certificate into the pods and
set `SSL_CERT_FILE=/path/ca.crt` (e.g. under `all.env` or `components.<name>.env`, and the volume in the migration Job
too). `skip_verify=true` turns verification off; do not use it beyond a test. An integration test runs the migrations
against a ClickHouse with a self-signed CA on its TLS port (`secure=true`, the CA from `SSL_CERT_FILE`, and refused
without it). The `adnek` user runs the migrations
(tables, materialized views, column changes, backfills), inserts and deletions, so it needs on its database:

```sql
CREATE DATABASE adnek;
CREATE USER adnek IDENTIFIED BY '<password>';
GRANT SELECT, INSERT, ALTER, CREATE TABLE, CREATE VIEW, DROP TABLE, DROP VIEW, TRUNCATE, OPTIMIZE ON adnek.* TO adnek;
```

Add the [read-only user](../configuration.md#read-only-clickhouse-user) for the queries. adnek creates MergeTree-family tables
without replication settings; replication (a `Replicated` database, `ON CLUSTER`) is something you set up on self-managed
clusters only, a managed service handles it itself.

**(c) Object storage.** ClickHouse can keep table data on an S3 disk, but a plain `s3` disk still keeps its metadata on
local disk, so on an emptyDir the tables are gone after a restart. Whether adnek's `ReplacingMergeTree` and
`AggregatingMergeTree` tables work on an `s3_plain_rewritable` disk without local state has not been tested; until
it has, use (a) or (b).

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
# remember every Deployment's replica count, then stop adnek (HPAs pause while a Deployment is at 0)
kubectl get deploy -l app.kubernetes.io/instance=adnek \
  -o jsonpath='{range .items[*]}{.metadata.name}={.spec.replicas}{"\n"}{end}' > adnek-replicas.txt
kubectl scale deploy -l app.kubernetes.io/instance=adnek --replicas=0
kubectl apply -f adnek-pg-restore.yaml && kubectl wait cluster/adnek-pg-restore --for=condition=Ready --timeout=30m
# put adnek-pg-restore-rw into ADNEK_POSTGRES_URL of your Secret (password: Secret adnek-pg-restore-app), then
# bring back exactly the counts from before (mode: all with the embedded queue must stay at 1)
while IFS='=' read -r d n; do kubectl scale deploy/"$d" --replicas="$n"; done < adnek-replicas.txt
```

HPAs take over again once their Deployment runs. With the URL in the chart values (`secrets.postgresURL`) instead,
`helm upgrade` with the new URL does the switch: the migration Job runs against the restored database (a no-op) and
Deployments without an HPA return to their `replicas`; those with an HPA stay at 0 until the loop above. With Argo CD
self-heal, pause automated sync for the restore, or it scales adnek back up at once.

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
          automountServiceAccountToken: false
          securityContext:     # Pod Security "restricted"
            runAsNonRoot: true
            runAsUser: 101
            runAsGroup: 101
            seccompProfile: { type: RuntimeDefault }
          containers:
            - name: backup
              image: clickhouse/clickhouse-server:25.8
              envFrom: [{ secretRef: { name: adnek-ch-backup } }]
              command: [sh, -c]
              args:
                - >-
                  clickhouse-client --host clickhouse-adnek --user backup --password "$CLICKHOUSE_PASSWORD"
                  --query "BACKUP DATABASE adnek ON CLUSTER adnek TO S3('$S3_URL/$(date +%F)', '$S3_KEY_ID', '$S3_SECRET')"
              securityContext:
                allowPrivilegeEscalation: false
                readOnlyRootFilesystem: true
                capabilities: { drop: [ALL] }
```

The S3 credentials then appear in the query (and in ClickHouse's query log, if enabled). To keep them out, put them
into the server's configuration instead, as the [hardened manifest](../../deploy/k8s/hardened/clickhouse.yaml) does
(an `<s3>` endpoint block with `from_env` credentials), and send only `BACKUP DATABASE adnek TO S3('<url>/<date>')`.

**S3-compatible stores and AWS checksum headers.** Since early 2025 the AWS SDKs compute a CRC checksum for every
upload and send it in new headers (`x-amz-checksum-*`, `x-amz-sdk-checksum-algorithm`) by default. Some
S3-compatible stores reject those requests; Hetzner Object Storage and older MinIO and Ceph releases are known
cases. Backup tools built on a current AWS SDK then fail on upload: CloudNativePG's Barman Cloud plugin (boto3), the
AWS CLI, clickhouse-backup. Two environment variables of the AWS SDKs switch back to checksums only where an operation
requires them; set them on the container that uploads:

```yaml
env:
  - { name: AWS_REQUEST_CHECKSUM_CALCULATION, value: when_required }
  - { name: AWS_RESPONSE_CHECKSUM_VALIDATION, value: when_required }
```

For the Barman Cloud plugin they go into the `ObjectStore` under `spec.instanceSidecarConfiguration.env` (commented
in [`postgres-cnpg.yaml`](../../deploy/k8s/examples/postgres-cnpg.yaml)). ClickHouse's own `BACKUP … TO S3` uses
ClickHouse's built-in S3 client, which these variables do not configure. Whether it works against a given store
has not been verified here (Hetzner Object Storage included), so take one backup and restore it before you rely on it.
adnek's own uploads (the [raw data export](../data-export.md) and the session recording bucket) sign their requests
themselves and send no checksum headers.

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
compare `SELECT count() FROM adnek.events` and the list of websites and apps with production).

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `helm install` refuses to render and names `example.com`, a missing NATS or Valkey URL, or replicas | A render-time check ([What the chart does](#what-the-chart-does)). Fix the value it names. |
| `helm install` fails, the migration Job's pod is in `CreateContainerConfigError` | The Secret in `secrets.existingSecret` does not exist yet, or misses a key. Under GitOps: [sync order](gitops.md#what-changes-under-gitops). |
| Collector and worker crash-loop with `insufficient storage` | The NATS file store is smaller than `ADNEK_QUEUE_MAX_BYTES` plus a tenth. Give each NATS node at least 11 GiB, or lower `ADNEK_QUEUE_MAX_BYTES`. |
| Pods restart once on the first start with `ensure stream … context deadline exceeded` | The NATS cluster was still electing its leader. Clears on its own. |
| api or mcp pods fail to start with `connect nats` and `networkPolicy.egress.enabled=true` | The egress rules do not open NATS for them yet; add it to `networkPolicy.egress.extra` ([Network traffic](#network-traffic)). |
| api and mcp pods fail to start with `clickhouse row policies are not in place` | `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES=true`, but the read user lacks its policies. The log names the tables; create the [row policies](../configuration.md#row-policies). |
| All visitors have the same address or location | `ADNEK_TRUSTED_PROXIES` is empty or does not match the ingress controller's pods, or a cloud load balancer hides the address ([Ingress and datastore security](#ingress-and-datastore-security)). |
| `postgres: row-level security binds the database user itself` in every pod's start log | The `adnek_app` and `adnek_system` roles are missing ([CloudNativePG and the row-level security roles](#cloudnativepg-and-the-row-level-security-roles)). |
| Lost the setup link, or forgot the password without SMTP | `kubectl -n adnek exec deploy/adnek-api -- /adnek user reset-password --email you@example.com` prints a new one-time link. |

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
  (latest state, so WAL replay included a website created after the base backup), then the chart switched to the
  restored cluster; ClickHouse `BACKUP DATABASE adnek TO S3(…)` and `RESTORE` on a single node (2,500 events back).

**NetworkPolicy enforcement** and **TLS at the ingress with cert-manager** (admin host and a tracking host) were
verified on k3s, see [k3s › What has been verified](k3s.md#what-has-been-verified). Policies need a CNI that
enforces them (k3s' embedded controller, Calico, Cilium).

Not verified yet: real Let's Encrypt issuance on a public cluster, `BACKUP … ON CLUSTER` and the Altinity operator
(replicated ClickHouse), the ServiceMonitor (no Prometheus Operator), HPA scale-out under real load, and
`components.mcp.enabled`.

Upgrades: [Upgrading and backup › Upgrades](../upgrading-and-backup.md#upgrades). Every `ADNEK_*` variable:
[Configuration](../configuration.md#environment-reference) (non-secret ones go under `config`, secrets under `secrets`).
