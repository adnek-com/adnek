# Deploying adnek

One image (`ghcr.io/adnek-com/adnek`), one binary, split by role (`ADNEK_ROLES`). All configuration is environment
variables (see `internal/config/config.go` and `/.env.example`); nothing is written to disk except the embedded
NATS store in single-node mode.

| Path | What |
|---|---|
| `compose/docker-compose.yml` | Tier S: full stack on one VM |
| `compose/docker-compose.prod.yml`, `compose/Caddyfile` | Production override: Caddy with automatic HTTPS, GeoIP, backup disk ([install guides](../docs/install/README.md)) |
| `coolify/`, `dokploy/` | Compose files for Coolify and Dokploy ([Coolify](../docs/install/coolify.md), [Dokploy](../docs/install/dokploy.md)) |
| `compose/docker-compose.dev.yml` | Local dev dependencies (Postgres, ClickHouse, Valkey); `make deps-up` |
| `helm/adnek` | Kubernetes chart: collector / worker / api Deployments, migration hook Job, Ingress, ServiceMonitor |
| `helm/adnek/examples` | Example values (`k3s-single-node-values.yaml`) |
| `k8s/examples` | Operator manifests for the datastores (CloudNativePG, Altinity ClickHouse + Keeper, NATS values) |
| `k8s/k3s` | Single-node k3s: Postgres + ClickHouse StatefulSets, nightly backup CronJob, Traefik and Let's Encrypt manifests ([k3s guide](../docs/install/k3s.md)) |
| `k8s/hardened` | ClickHouse for Pod Security `restricted`: non-root, read-only root filesystem, small-node tuning, S3 backups ([ClickHouse on a hardened cluster](../docs/install/kubernetes-helm.md#clickhouse-on-a-hardened-cluster)) |

## Scaling tiers

Tiers, event ranges, topology and hardware: [Installing › Sizing](../docs/install/README.md#sizing) (the one table).
Tier M's replicated ClickHouse is not yet verified with the chart
([What has been verified](../docs/install/kubernetes-helm.md#what-has-been-verified-on-a-cluster)). Tier L adds
ClickHouse shards (`Distributed` tables, sharding key `cityHash64(org_id, site_id, visitor_id)`), dedicated collector
node pools, a CDN in front of the collector and regional collectors.

What scales on what: collector → request rate, worker → queue lag, api → users/queries, ClickHouse → data volume
(shards) and query load (replicas).

## Tier S: docker compose

```sh
cd deploy/compose
echo "ADNEK_DB_PASSWORD=$(openssl rand -hex 24)" > .env
echo "ADNEK_DB_READER_PASSWORD=$(openssl rand -hex 24)" >> .env
docker compose up -d --build
docker compose exec adnek /adnek bootstrap --admin-email you@example.com --org "My Org" --site "My Site" --domain example.org
```

`bootstrap` prints a one-time link to set the admin password, the site id and the tracking snippet. Put a TLS reverse proxy
(Caddy, Traefik, nginx) in front of port 8080 and set `ADNEK_BASE_URL` and `ADNEK_TRUSTED_PROXIES` (the proxy's
CIDR, otherwise every visitor shares the proxy IP) in `.env`. Migrations run on start. Back up the three volumes.

For production use the override with Caddy (TLS), GeoIP and backups: [Docker Compose on a VPS](../docs/install/docker-compose-vps.md).

## Tier M/L: Kubernetes

1. Datastores (operators, see `k8s/examples`):
   - **Postgres:** `postgres-cnpg.yaml` (3 instances, Barman Cloud plugin backups to S3, PITR).
   - **ClickHouse:** `clickhouse.yaml` (Keeper ×3, 1 shard × 2 replicas). Create the `adnek` database with the
     `Replicated` engine **before** the first migration (command in the file). Not yet verified with the chart
     ([what has been verified](../docs/install/kubernetes-helm.md#what-has-been-verified-on-a-cluster)).
   - **NATS:** `helm install nats nats/nats -f k8s/examples/nats-values.yaml` (user/password auth from the
     `nats-auth` Secret, see the file). Give Valkey a password too, and restrict both to the adnek pods with a
     NetworkPolicy ([Helm guide](../docs/install/kubernetes-helm.md#ingress-and-datastore-security)).
   - **Valkey:** required as soon as more than one worker runs (sessions are shared state). Use a managed
     Valkey/Redis-compatible service or a Valkey chart's primary Service (one address that always reaches the
     primary; Sentinel addressing is not verified). Losing it only splits sessions once.
2. Connection Secret with the keys `ADNEK_POSTGRES_URL`, `ADNEK_CLICKHOUSE_URL`, `ADNEK_NATS_URL`,
   `ADNEK_VALKEY_URL` and `ADNEK_SECRET_KEY` ([what is off without it](../docs/configuration.md#without-a-secret-key);
   optionally `ADNEK_SMTP_PASSWORD`), e.g. via
   External Secrets, assembled from the CNPG `adnek-pg-app` Secret:
   ```sh
   kubectl create secret generic adnek-connections \
     --from-literal=ADNEK_POSTGRES_URL='postgres://adnek:...@adnek-pg-rw:5432/adnek?sslmode=require' \
     --from-literal=ADNEK_CLICKHOUSE_URL='clickhouse://adnek:...@clickhouse-adnek:9000/adnek' \
     --from-literal=ADNEK_NATS_URL='nats://adnek:...@nats:4222' \
     --from-literal=ADNEK_VALKEY_URL='redis://:...@valkey:6379' \
     --from-literal=ADNEK_SECRET_KEY="$(openssl rand -base64 32)"
   ```
   Other settings (SMTP, OAuth, abuse limits, passkeys) go under `config` in the values; all variables are listed in
   [Configuration › Environment reference](../docs/configuration.md#environment-reference).
3. Install:
   ```sh
   helm install adnek deploy/helm/adnek \
     --set secrets.existingSecret=adnek-connections \
     --set ingress.enabled=true --set ingress.host=analytics.example.com \
     --set config.ADNEK_BASE_URL=https://analytics.example.com \
     --set config.ADNEK_TRUSTED_PROXIES=10.244.0.0/16 \
     --set-json 'networkPolicy.ingressFrom=[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"ingress-nginx"}}}]'
   ```
   Migrations run as a `pre-install,pre-upgrade` hook Job (`adnek migrate`); pods start with
   `ADNEK_MIGRATE_ON_START=false`. The Ingress sends `/api/event`, `/adnek.js` (on tracking hosts also their neutral paths) and the compatible tracking paths to the
   collector, `/mcp` to the mcp component when `components.mcp.enabled`, and everything else (UI, `/api/v1`, `/mcp`
   otherwise) to the api component; sites' tracking hosts
   (`ingress.trackingHosts`, [multi-domain tracking](../docs/tracking/multi-domain.md)) get the collector paths only. Set `config.ADNEK_TRUSTED_PROXIES` to your ingress
   controller's pod CIDR (default empty: `X-Forwarded-For` is ignored). That is usually the whole pod network, so it
   is safe only with `networkPolicy.ingressFrom` limited to the ingress controller's namespace, as above; never a
   broad range such as `10.0.0.0/8`, which SNAT from `externalTrafficPolicy: Cluster` makes spoofable. Behind a cloud
   load balancer, see [PROXY protocol](../docs/install/kubernetes-helm.md#ingress-and-datastore-security).
4. Bootstrap: see the chart's NOTES (`kubectl exec deploy/adnek-api -- /adnek bootstrap ...`), or without exec
   `config.ADNEK_ADMIN_EMAIL` plus the Secret key `ADNEK_ADMIN_PASSWORD`, and `config.ADNEK_BOOTSTRAP_SITE_DOMAIN` for the
   first website ([GitOps](../docs/install/gitops.md#first-administrator-and-website-without-kubectl-exec)).

Pods run as non-root (65532) with a read-only root filesystem, all capabilities dropped and the RuntimeDefault
seccomp profile. Every component exposes `/healthz` (liveness), `/readyz` (readiness) and, on the separate port 9090 that the
Ingress never routes to, `/metrics` (Prometheus; `serviceMonitor.enabled=true` with the Prometheus Operator).
Pods sleep 5s in `preStop` before draining (needs Kubernetes >= 1.30); keep `terminationGracePeriodSeconds`
>= 5s + max(`ADNEK_SHUTDOWN_TIMEOUT`, 10s) + 5s (the worker finishes its last ingest batch, at most 10s, during the HTTP drain).

Sizing: `mode: all` (one pod, embedded queue) for tier S, `mode: all` with 2 replicas plus NATS and Valkey for a
small HA install, `mode: split` with HPAs, PDBs, topology spread and an external NATS cluster for M/L; examples in
`helm/adnek/ci/{small,ha-small,medium,large}-values.yaml`, their cost in
[Topologies and real cost](../docs/install/kubernetes-helm.md#topologies-and-real-cost), details and the
Kubernetes backup/restore guide in the [Helm guide](../docs/install/kubernetes-helm.md#backups-and-restore-on-kubernetes).

Lint the chart locally: `make helm-lint` (every `ci/*-values.yaml` plus the configurations that must be refused).
Install it on a throwaway kind cluster the way CI (`helm-install` job) does:

```sh
docker build -t adnek:dev . && kind create cluster --name adnek && kind load docker-image adnek:dev --name adnek
kubectl apply -f deploy/k8s/ci-deps.yaml     # Postgres + ClickHouse without persistence
helm install adnek deploy/helm/adnek -f deploy/helm/adnek/ci/kind-values.yaml --wait
bash deploy/k8s/ci-smoke.sh                  # bootstrap, one pageview read back via the API, MCP initialize
kind delete cluster --name adnek
```

What was verified on a real cluster (role split with CNPG, NATS R3 and Valkey, pod kills, upgrades, node drains,
Postgres and ClickHouse restores) and what was not: [Helm guide › What has been verified](../docs/install/kubernetes-helm.md#what-has-been-verified-on-a-cluster).
NATS needs at least 11 GiB of JetStream file store per node: adnek reserves `ADNEK_QUEUE_MAX_BYTES` (default 10 GiB)
for events plus a tenth of it for dead letters. Lower `ADNEK_QUEUE_MAX_BYTES` for a smaller store.

## Versioning

adnek uses [Semantic Versioning](https://semver.org): tags `vMAJOR.MINOR.PATCH`, pre-releases `v1.3.0-rc.1`.

**Before 1.0 (now: 0.0.x)** adnek is in test-and-learn mode. Any 0.0.x release may change the REST API, the
configuration or the Helm values in incompatible ways; the [CHANGELOG](../CHANGELOG.md) says what changed and what to
do. Pin an exact version and read the changelog before every upgrade.

**From 1.0:**

- **PATCH**: bug and security fixes. No schema migrations, no config changes; safe to roll back to another patch of
  the same minor version.
- **MINOR**: features, new env vars with defaults, forward-only migrations that run automatically.
- **MAJOR**: breaking changes to the REST API (`/api/v1` → `/api/v2`), the tracking wire format, env vars or the chart
  values. Deprecations are announced at least one minor release ahead.

**Always:** database migrations run forward only and are applied automatically on start (compose) or by the Helm
hook Job. There are no down migrations: rolling back means restoring the backup taken before the upgrade.

**Datastore and proxy images** (Postgres, ClickHouse, Caddy) are pinned by tag and digest (`tag@sha256:…`) in the
compose files and the Kubernetes manifests, so a `pull` never brings an unreviewed image. Dependabot proposes new
digests and patch versions for the compose files; the manifests under `deploy/k8s` take the same digests by hand.

Pushing a tag `v*` runs `.github/workflows/release.yml`, after the full CI suite passed on the tagged commit. Only a
tag on a commit of `main` is released, and the publishing jobs wait for the GitHub environment `release`; give it
required reviewers and restrict it to `v*` tags (repository Settings › Environments) so that no single account or
leaked token can publish a signed release alone:

| Artifact | Where |
|---|---|
| Image, `linux/amd64` + `linux/arm64`, SBOM and SLSA provenance attestations, cosign keyless signature | `ghcr.io/adnek-com/adnek:0.0.2`. Before 1.0 only the exact version (no `0.0` alias); from 1.0 final releases also move `1.2` and `1`. `latest` is not a release: it follows `main` (below) |
| Helm chart, version = appVersion = tag without `v`, cosign signed | `oci://ghcr.io/adnek-com/charts/adnek --version 0.0.2` |
| Standalone binaries (Linux, macOS, Windows; amd64 + arm64) with `checksums.txt`, cosign signed, SLSA build provenance (`gh attestation verify <archive> --repo adnek-com/adnek`) | Releases page |
| GitHub release with the version's CHANGELOG section as notes, the chart `.tgz` and the binaries | Releases page |

Verify an image before deploying:

```sh
cosign verify ghcr.io/adnek-com/adnek:0.0.2 \
  --certificate-identity-regexp '^https://github.com/adnek-com/adnek/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
docker buildx imagetools inspect ghcr.io/adnek-com/adnek:0.0.2 --format '{{ json .SBOM }}' | head   # SBOM
```

The chart is verified the same way (`cosign verify ghcr.io/adnek-com/charts/adnek:0.0.2 ...`); the release notes
list the commands for the binaries.

### Rolling builds: `latest` and `develop`

Every push to `main` or `develop` publishes a build after the full CI suite passed (`.github/workflows/publish.yml`),
for test instances that want changes before the next release. These builds are untested beyond CI, carry no
CHANGELOG section and may contain migrations that a later release changes: use them only for instances whose data you
can lose or restore.

| Branch | Image | Channel chart (moves) | Per build (immutable): image tag, chart version |
|---|---|---|---|
| `main` | `ghcr.io/adnek-com/adnek:latest` | `oci://ghcr.io/adnek-com/charts/adnek --version 0.0.0-latest` | `main-<commit>`, `0.0.0-latest.<run>.g<commit>` |
| `develop` | `ghcr.io/adnek-com/adnek:develop` | `oci://ghcr.io/adnek-com/charts/adnek --version 0.0.0-develop` | `develop-<commit>`, `0.0.0-develop.<run>.g<commit>` |

`<commit>` is the first 7 characters of the commit hash, `<run>` the workflow run number (it grows with every build).
Both charts of a build pin its image by digest (`image.digest`, rendered as `ghcr.io/adnek-com/adnek@sha256:…`;
`appVersion` names the build tag), so the same command installs and updates to the newest build:

```sh
helm upgrade --install adnek oci://ghcr.io/adnek-com/charts/adnek --version 0.0.0-develop -n adnek -f values.yaml --wait
```

`helm install` without `--version` ignores these pre-release charts and installs the newest release.

**Pinning a build** (GitOps, reproducible rollouts). Either pin the per-build chart version, whose values already
carry the digest:

```sh
helm show chart oci://ghcr.io/adnek-com/charts/adnek --version 0.0.0-develop   # appVersion: develop-<commit>
helm upgrade --install adnek oci://ghcr.io/adnek-com/charts/adnek --version 0.0.0-develop.<run>.g<commit> -n adnek -f values.yaml --wait
```

or keep any chart and set the image yourself: `image.digest: sha256:…` (from
`docker buildx imagetools inspect ghcr.io/adnek-com/adnek:develop-<commit>`). The digest decides what runs: if you set
`image.tag` on a channel or per-build chart, set `image.digest` too (or `""`), otherwise the chart's digest stays.

**Retention.** Per-build image tags and chart versions stay at least 30 days, and of the older ones the 20 newest per
branch stay too. An image that a remaining per-build chart pins is never deleted, nor what `latest` and `develop`
point to. Older builds, and the replaced versions behind `0.0.0-develop` / `0.0.0-latest`, are deleted daily
(`.github/workflows/cleanup.yml`). Pin a build you run for longer than that by mirroring it into your own registry, or
move to a release: release versions are never deleted.

**Signatures.** Rolling images and charts are cosign signed by `publish.yml`; they have no SBOM or provenance
attestations. Verify by digest, with the branch in the identity (`refs/heads/main` for `main` builds):

```sh
cosign verify ghcr.io/adnek-com/adnek@sha256:<digest> \
  --certificate-identity https://github.com/adnek-com/adnek/.github/workflows/publish.yml@refs/heads/develop \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Charts verify the same way: `cosign verify ghcr.io/adnek-com/charts/adnek:0.0.0-develop.<run>.g<commit>` with the same
two flags.
