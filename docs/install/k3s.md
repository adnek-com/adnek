# Install on k3s

From an empty server to adnek with HTTPS on [k3s](https://k3s.io), the lightweight Kubernetes distribution. This
guide targets one node (a small VPS) and uses what k3s ships with: Traefik as ingress controller, the
local-path StorageClass and the built-in NetworkPolicy controller. cert-manager adds Let's Encrypt certificates.

What runs in the end, all in the namespace `adnek`:

| Pod | What | Storage |
|---|---|---|
| `adnek-all` | adnek with every role in one process (`mode: all`), event queue inside the pod | PVC `adnek-nats` (queue backlog, usually empty) |
| `postgres-0` | PostgreSQL 17: users, websites and apps, settings | PVC `data-postgres-0` |
| `clickhouse-0` | ClickHouse 25.8: events | PVC `data-clickhouse-0` |
| `adnek-backup` (nightly Job) | `pg_dump` + ClickHouse `BACKUP` | PVC `adnek-backups` |

No NATS or Valkey: with one adnek pod the queue and the visitor sessions live in that process. When you outgrow one
node, see [Growing beyond one node](#growing-beyond-one-node). Deploying from Git with Argo CD or Flux instead of
`helm install`: [GitOps](gitops.md).

> **Names used in this guide:** admin host `analytics.example.com` (UI, API, MCP; you sign in here), website
> `www.example.org`, its first-party tracking host `analytics.example.org`. Replace them with your own.

## Requirements

- **Server:** 2 vCPU and 4 GB RAM is the minimum (k3s itself takes about 0.5–1 GB); 4 vCPU and 8 GB give ClickHouse
  room for larger reports. `linux/amd64` or `linux/arm64` (every image is multi-arch; ClickHouse on arm64 needs
  ARMv8.2 or newer, e.g. Ampere, Graviton, Raspberry Pi 5). A current distribution with cgroup v2 (Ubuntu 22.04+,
  Debian 12+): Kubernetes 1.35 and later refuse to run on cgroup v1.
- **Disk:** SSD. About 580 bytes per event in ClickHouse (5M events/month for 25 months ≈ 75 GB), plus Postgres
  (small), backups (another copy of both, compressed) and 5 GB for k3s and images. adnek's embedded queue takes
  half the free disk space at start, up to 10 GiB, and needs at least 1 GiB free (on local-path that is the
  node's disk; set `all.env.ADNEK_QUEUE_MAX_BYTES` in `values.yaml` to choose the size yourself).
- **k3s** 1.30 or newer (tested with v1.37.3+k3s1), with its default Traefik and local-path.
- **Network:** ports 80 and 443 open to the internet (Let's Encrypt validates over port 80). Keep the Kubernetes API
  (6443) closed to the public.
- **DNS:** an `A` (and `AAAA`, if you have IPv6) record for the admin host, e.g. `analytics.example.com`, pointing to
  the server. Optionally one first-party tracking host per website, e.g. `analytics.example.org` for
  `www.example.org` ([First-party tracking hosts](../tracking/multi-domain.md)), with the same records.
- On your workstation or the server: `kubectl` (k3s ships it), [`helm`](https://helm.sh) 3.8+ (installed in step 1)
  and `openssl`.

Commands below run on the server as root (k3s puts its kubeconfig in `/etc/rancher/k3s/k3s.yaml`). From a
workstation, copy that file to `~/.kube/config` and replace `127.0.0.1` with the server address.

## 1. Install k3s

```sh
curl -sfL https://get.k3s.io | sh -
export KUBECONFIG=/etc/rancher/k3s/k3s.yaml
kubectl get nodes          # STATUS Ready after about 30 s
```

Pin a version for reproducible installs with `INSTALL_K3S_VERSION=v1.37.3+k3s1` in front of `sh -`.

k3s brings `kubectl` but not Helm. Install it with Helm's script (or your distribution's package,
[helm.sh/docs/intro/install](https://helm.sh/docs/intro/install/)):

```sh
curl -fsSL https://raw.githubusercontent.com/helm/helm/main/scripts/get-helm-3 | bash
helm version               # v3.8 or newer
```

Download the manifests and the example values of the adnek release you install:

```sh
base=https://raw.githubusercontent.com/adnek-com/adnek/v0.0.2/deploy
for f in deps.yaml backup.yaml traefik.yaml cluster-issuer.yaml; do curl -fsSLO "$base/k8s/k3s/$f"; done
curl -fsSL -o values.yaml "$base/helm/adnek/examples/k3s-single-node-values.yaml"
curl -fsSLO "$base/compose/clickhouse-reader.xml"
```

## 2. Namespace and Traefik

```sh
kubectl create namespace adnek
kubectl apply -f traefik.yaml
```

[`traefik.yaml`](../../deploy/k8s/k3s/traefik.yaml) does two things:

- It sets `externalTrafficPolicy: Local` on k3s' Traefik Service, so Traefik sees the visitor's real IP address.
  Without it every visitor arrives with an internal address: visitor counts, geo, IP exclusions and per-IP rate
  limits are wrong. k3s re-applies its Traefik chart with it within seconds
  (`kubectl -n kube-system get svc traefik -o jsonpath='{.spec.externalTrafficPolicy}'` prints `Local`).
- It adds the Middleware `redirect-https` in the namespace `adnek`, which the chart's Ingress uses to redirect
  `http://` to `https://`. It applies to adnek's routes only, so certificate challenges on port 80 still work. (The
  values file refers to it as `adnek-redirect-https@kubernetescrd`: namespace, name, provider. Use the namespace
  `adnek`, or change both.)

Traefik replaces any `X-Forwarded-For` header a client sends with the address it sees, so adnek can trust Traefik's
pods (`ADNEK_TRUSTED_PROXIES: 10.42.0.0/16`, k3s' default pod network) without letting visitors forge their
address. If you installed k3s with another `--cluster-cidr`, use that range. That range holds every pod of the
cluster, not only Traefik: limit who reaches adnek to Traefik's namespace with `networkPolicy.ingressFrom`
([Network policies](#network-policies)), or any other pod could forge addresses too.

k3s' bundled Traefik runs in `kube-system`. If you installed k3s with `--disable traefik` and run Traefik yourself,
use its namespace wherever this guide says `kube-system` for Traefik (the NetworkPolicy below) and configure that
install with its own Helm values instead of `traefik.yaml`.

### Behind a cloud load balancer

With a provider's load balancer in front of the node (instead of DNS pointing at the node itself), the load balancer
forwards TCP and Traefik sees its address for every visitor; `externalTrafficPolicy: Local` does not change that.
Turn on the PROXY protocol on the load balancer (e.g. the Service annotation
`load-balancer.hetzner.cloud/uses-proxyprotocol: "true"`, or the switch in your provider's console) and in Traefik,
trusting only the load balancer's source address. For k3s' Traefik, put this into `traefik.yaml` instead of the
`externalTrafficPolicy` lines:

```yaml
    ports:
      web:
        proxyProtocol: { trustedIPs: ["10.0.0.2/32"] }        # the load balancer's (private) source address
      websecure:
        proxyProtocol: { trustedIPs: ["10.0.0.2/32"] }
```

Traefik then takes the visitor's address from the PROXY header and writes `X-Forwarded-For` itself; leave
`forwardedHeaders` untrusted. Enable both ends together: Traefik with the PROXY protocol rejects connections that do
not send the header. Details: [Helm guide › Behind a cloud load balancer](kubernetes-helm.md#ingress-and-datastore-security).

## 3. cert-manager and Let's Encrypt

```sh
helm install cert-manager oci://quay.io/jetstack/charts/cert-manager --version v1.21.3 \
  --namespace cert-manager --create-namespace --set crds.enabled=true --wait
```

Put your e-mail address into [`cluster-issuer.yaml`](../../deploy/k8s/k3s/cluster-issuer.yaml) (Let's Encrypt sends
expiry warnings there), then:

```sh
sed -i 's/you@example.com/admin@your-domain.example/' cluster-issuer.yaml
kubectl apply -f cluster-issuer.yaml
```

It creates two ClusterIssuers that answer HTTP-01 challenges through Traefik: `letsencrypt-staging` (untrusted
certificates, generous rate limits) and `letsencrypt`. If you are unsure whether DNS and port 80 are right yet,
install with `letsencrypt-staging` first (change the annotation in `values.yaml`) and switch once the certificate
shows `READY True`.

## 4. Secrets

Generate the database passwords and adnek's secret key once, and keep a copy in your password manager:
`ADNEK_SECRET_KEY` encrypts two-factor, passkey, SSO and notification channel secrets; without the original key they
cannot be read again, even from a backup ([what it is needed for](../configuration.md#without-a-secret-key)).

```sh
PG_PASS=$(openssl rand -hex 24)
CH_PASS=$(openssl rand -hex 24)
CH_READ_PASS=$(openssl rand -hex 24)
kubectl -n adnek create secret generic adnek-db \
  --from-literal=postgres-password="$PG_PASS" --from-literal=clickhouse-password="$CH_PASS" \
  --from-literal=clickhouse-reader-password="$CH_READ_PASS"
kubectl -n adnek create configmap clickhouse-reader --from-file=adnek-reader.xml=clickhouse-reader.xml
kubectl -n adnek create secret generic adnek-env \
  --from-literal=ADNEK_POSTGRES_URL="postgres://adnek:$PG_PASS@postgres:5432/adnek?sslmode=disable" \
  --from-literal=ADNEK_CLICKHOUSE_URL="clickhouse://adnek:$CH_PASS@clickhouse:9000/adnek" \
  --from-literal=ADNEK_CLICKHOUSE_READ_URL="clickhouse://adnek_reader:$CH_READ_PASS@clickhouse:9000/adnek" \
  --from-literal=ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES=true \
  --from-literal=ADNEK_SECRET_KEY="$(openssl rand -base64 32)"
kubectl -n adnek get secret adnek-env -o yaml > adnek-env.secret.yaml   # store this file safely, then delete it
```

`adnek-db` is read by the datastores and the backup job, `adnek-env` by adnek (every key becomes an environment
variable; add `ADNEK_SMTP_PASSWORD` here if you use SMTP, see [Configuration](../configuration.md)). Hex passwords
need no escaping in URLs. Traffic between the pods stays on the node, so the database connections run without TLS.

## 5. Datastores

```sh
kubectl -n adnek apply -f deps.yaml
kubectl -n adnek rollout status statefulset/postgres statefulset/clickhouse
```

[`deps.yaml`](../../deploy/k8s/k3s/deps.yaml) creates Postgres and ClickHouse as single-instance StatefulSets, the
PVC for adnek's queue and the backup PVC. ClickHouse is tuned for a small host: 2 GB memory limit (it caps itself at
90% of that), smaller caches and none of the profiling log tables that otherwise write constantly. On an 8 GB server
raise its `limits.memory` to 4Gi. The PVC sizes are requests only: local-path does not enforce them, every volume
can grow until the disk is full.

## 6. Install adnek

Edit `values.yaml` ([example](../../deploy/helm/adnek/examples/k3s-single-node-values.yaml)): replace
`analytics.example.com` with your admin host (three places), set `ADNEK_PUBLIC_IPS` to the server's public
address, and list tracking hosts under `ingress.trackingHosts` if you use them. Then:

```sh
helm install adnek oci://ghcr.io/adnek-com/charts/adnek --version 0.0.2 -n adnek -f values.yaml --wait
kubectl -n adnek get pods,ingress,certificate
```

The chart runs the database migrations in a Job before adnek starts. After a minute or two the certificates show
`READY True` and `https://analytics.example.com/healthz` answers `ok`. If a certificate stays `False`:
`kubectl -n adnek describe certificate adnek-tls`, then the `Challenge` it lists (usually DNS not yet pointing to the
server, or port 80 blocked).

## 7. First administrator and website

Without `kubectl exec` (e.g. under GitOps), set `config.ADNEK_ADMIN_EMAIL` in `values.yaml` and add
`--from-literal=ADNEK_ADMIN_PASSWORD=...` to the Secret `adnek-env` in step 4: adnek creates that administrator at
start while no user exists; `config.ADNEK_BOOTSTRAP_SITE_DOMAIN` (with `_TRACKING_HOST`, `_ALLOWED_HOSTS`, ...) adds the first
website the same way ([GitOps › First administrator and website](gitops.md#first-administrator-and-website-without-kubectl-exec)).
Otherwise:

```sh
kubectl -n adnek exec deploy/adnek-all -- /adnek bootstrap \
  --admin-email you@example.com --org "My Org" --site "My Site" --domain example.org
```

It prints a one-time link (valid 24 h) to set the password, the website's id (`site_id`) and the tracking snippet. Open the link,
sign in, and put the snippet on your website. With a tracking host, set it for the website in Settings › Tracking &
snippets first; the snippet then loads from that host.

Check that tracking works without a browser (replace the host and the website's id):

```sh
curl -sI https://analytics.example.com/adnek.js | head -1          # HTTP/2 200
curl -s -o /dev/null -w '%{http_code}\n' -A 'Mozilla/5.0 (X11; Linux x86_64) Chrome/131.0' \
  -H 'Content-Type: application/json' \
  -d '{"site":1,"type":"pageview","url":"https://example.org/install-check"}' \
  https://analytics.example.com/api/event                            # 202
```

The pageview shows up in the website's dashboard within a few seconds (Realtime). A tracking host answers only the
tracking paths; `https://analytics.example.org/` itself returns 404 on purpose.

## 8. Backups

Postgres holds accounts and settings, ClickHouse all events, the Secret `adnek-env` the secret key. The queue PVC
needs no backup.

```sh
kubectl -n adnek apply -f backup.yaml
kubectl -n adnek create job --from=cronjob/adnek-backup adnek-backup-first
kubectl -n adnek logs -f job/adnek-backup-first                   # lists the files
```

[`backup.yaml`](../../deploy/k8s/k3s/backup.yaml) runs nightly at 03:30 UTC: a `pg_dump` and a ClickHouse
`BACKUP DATABASE` onto the PVC `adnek-backups`, keeping 7 days (`KEEP_DAYS`).

**Copy the backups off the server.** local-path volumes are plain directories on the node's disk, under
`/var/lib/rancher/k3s/storage/<volume>_adnek_<claim>/`. The backup volume sits on the same disk as the data, so a
lost disk or server loses both. Ship that directory elsewhere every night, for example with
[restic](https://restic.net) or [rclone](https://rclone.org) from the host's cron:

```sh
dir=$(ls -d /var/lib/rancher/k3s/storage/*_adnek_adnek-backups)
rclone sync "$dir" remote:adnek-backups      # any rclone remote: S3, B2, SFTP, ...
```

Also keep `adnek-env.secret.yaml` from step 4 (or the key itself) outside the server. Provider snapshots of the whole
disk are a good extra layer but not a replacement: a snapshot taken while ClickHouse writes may not be consistent.

ClickHouse can also write its backup straight to S3-compatible storage, without the local copy:
`BACKUP DATABASE adnek TO S3('https://s3.example.com/bucket/adnek/2026-12-10', '<key id>', '<secret>')`
([Upgrading and backup](../upgrading-and-backup.md#clickhouse) has incremental backups).

**Restore** (here from the files of 2026-12-12 03:30; the Postgres dump copied back to where you run `kubectl`, the
ClickHouse archive still in, or copied back into, `.../clickhouse/` of the backup volume):

```sh
kubectl -n adnek scale deploy/adnek-all --replicas=0
kubectl -n adnek exec postgres-0 -- dropdb -U adnek --force adnek
kubectl -n adnek exec postgres-0 -- createdb -U adnek adnek
kubectl -n adnek exec -i postgres-0 -- pg_restore -U adnek -d adnek --no-owner < adnek-pg-2026-12-12-0330.dump
kubectl -n adnek exec clickhouse-0 -- clickhouse-client --multiquery -q "DROP DATABASE IF EXISTS adnek SYNC;
  RESTORE DATABASE adnek FROM Disk('backups', 'adnek-ch-2026-12-12-0330.zip')"
kubectl -n adnek scale deploy/adnek-all --replicas=1
```

(`clickhouse-client` in the pod signs in with the pod's `CLICKHOUSE_USER` and `CLICKHOUSE_PASSWORD`.)

On a new server: install steps 1–5 with the **same** `adnek-env` Secret (restore it from your copy instead of
creating it), restore as above, then step 6. Test a restore every few months.

## Upgrades

Read the release notes in the [CHANGELOG](../../CHANGELOG.md), run a backup job (`kubectl -n adnek create job
--from=cronjob/adnek-backup adnek-backup-pre-upgrade`), then:

```sh
helm upgrade adnek oci://ghcr.io/adnek-com/charts/adnek --version <new version> -n adnek -f values.yaml --wait
```

The migration Job runs first; if it fails, the upgrade stops and the old pod keeps running. The single pod is then
replaced (stop, then start: the queue volume must never be used by two pods), so tracking requests fail for about
10–20 seconds. Changes to `values.yaml` are applied the same way. More in
[Upgrading and backup](../upgrading-and-backup.md#upgrades).

`deps.yaml` requires the key `clickhouse-reader-password` in the Secret `adnek-db`: without it ClickHouse would
create the read-only user without a password. An install created before the read user existed adds the key before
applying a newer `deps.yaml` (ClickHouse stays pending until it exists):

```sh
kubectl -n adnek patch secret adnek-db --type merge -p "{\"stringData\":{\"clickhouse-reader-password\":\"$(openssl rand -hex 24)\"}}"
```

A test instance can follow the `develop` or `main` branch instead of releases: see
[Rolling builds](../../deploy/README.md#rolling-builds-latest-and-develop).

k3s itself: rerun the install script with a newer `INSTALL_K3S_VERSION` (one minor version at a time).

## Monitoring

- `kubectl -n adnek get pods` and `kubectl top pods -n adnek` (k3s ships metrics-server).
- Logs: `kubectl -n adnek logs deploy/adnek-all` (JSON, one object per line; set `config.ADNEK_LOG_FORMAT: text`
  for reading by eye).
- `https://analytics.example.com/readyz` reports Postgres, ClickHouse and the queue; point an external uptime check
  at it.
- Disk: `df -h /var/lib/rancher` on the node. A full disk stops ClickHouse and then the queue.
- Prometheus metrics on port 9090 of the Service `adnek-all` (never exposed through the Ingress). With the
  Prometheus Operator, set `serviceMonitor.enabled` and `prometheusRule.enabled` in `values.yaml`, and admit
  Prometheus' namespace in `networkPolicy.metricsFrom` (see below). The metrics and alerts worth having are in [Operations](../operations.md#monitoring).

After a reboot of the node, `adnek-all` may restart once while ClickHouse is still starting; that is expected.

## Network policies

k3s enforces NetworkPolicies out of the box (its embedded controller), and the chart installs one per component by
default: HTTP from anywhere, port 9090 (`/metrics`) from nowhere. To allow HTTP to adnek only from Traefik and
metrics only from your monitoring namespace, add to `values.yaml`:

```yaml
networkPolicy:
  ingressFrom:
    - namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: kube-system } }   # Traefik's namespace
  metricsFrom:
    - namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: monitoring } }    # Prometheus
```

## Growing beyond one node

Everything here is node-bound: local-path volumes live on one node's disk, and pods using them are pinned to that
node. That is fine for one server and the reason backups are essential. To grow:

| Today | Next step | Guide |
|---|---|---|
| `mode: all`, queue in the pod | `mode: split` (collector, worker, api scaled separately) with an external NATS JetStream cluster and Valkey | [Kubernetes (Helm)](kubernetes-helm.md) |
| Postgres StatefulSet | [CloudNativePG](https://cloudnative-pg.io) (a single instance at first, replicas and continuous backups to S3 later); move the data with `pg_dump`/`pg_restore` as in the restore above | [Backups on Kubernetes](kubernetes-helm.md#backups-and-restore-on-kubernetes) |
| ClickHouse StatefulSet | The ClickHouse operator with replicas and Keeper; move the data with `BACKUP`/`RESTORE` | [Kubernetes (Helm)](kubernetes-helm.md) |
| local-path | Replicated storage such as [Longhorn](https://longhorn.io), or managed databases | |

A second node alone changes nothing for adnek: the pods stay where their volumes are. Database traffic between nodes
crosses the network unencrypted unless you enable TLS on the databases or install k3s with
`--flannel-backend=wireguard-native`.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `helm install` refuses to render and names `example.com` | `values.yaml` still contains the example host names. Replace all of them. |
| A certificate stays `READY False` | DNS does not point at the server yet, or port 80 is blocked. `kubectl -n adnek describe certificate adnek-tls`, then the `Challenge` it lists. |
| All visitors have the same address or location | `traefik.yaml` was not applied (`externalTrafficPolicy` is not `Local`), `ADNEK_TRUSTED_PROXIES` does not match the pod network, or a cloud load balancer sits in front ([Behind a cloud load balancer](#behind-a-cloud-load-balancer)). |
| `adnek-all` restarts once after a reboot | ClickHouse was still starting. Expected; it settles on its own. |
| adnek refuses to start: not enough free disk for the queue | Less than 1 GiB free on the node. Free space, or set `all.env.ADNEK_QUEUE_MAX_BYTES`. |
| Lost the setup link, or forgot the password without SMTP | `kubectl -n adnek exec deploy/adnek-all -- /adnek user reset-password --email you@example.com` prints a new one-time link. |

## Uninstall

```sh
helm uninstall adnek -n adnek
kubectl delete namespace adnek     # deletes Postgres, ClickHouse, the backups and every PVC: all data is gone
```

Remove cert-manager with `helm uninstall cert-manager -n cert-manager`, k3s with `/usr/local/bin/k3s-uninstall.sh`.

## What has been verified

This guide was followed on k3s v1.37.3+k3s1 (one server node in Docker, via k3d) with Traefik 3.7 and cert-manager
v1.21.3, on 2026-12-12, with a locally built image in place of the published one and a self-signed ClusterIssuer
in place of Let's Encrypt (which needs a public server):

- Install from empty, the migration Job, certificates issued for the admin host and a tracking host and served by
  Traefik; `http://` redirected to `https://`.
- Bootstrap, a pageview on the admin host and one on the tracking host (after setting it for the website), both read
  back with the query API; the UI on the tracking host answers 404.
- A forged `X-Forwarded-For` was ignored: adnek recorded the address Traefik saw.
- `helm upgrade` with changed values (migration re-run, pod replaced); deleting all pods at once (data and queue
  volumes kept, reports unchanged).
- NetworkPolicy as above: a pod in the namespace could no longer reach adnek's HTTP port, Traefik still could.
- The backup job, and a restore of both databases from its files (an event sent after the backup was gone again).

Not verified here: a real Let's Encrypt issuance (the issuers above are the standard HTTP-01 setup), the visitor
address on a real server with `externalTrafficPolicy: Local` (in the test the load balancer in front of k3s was the
"visitor"), the PROXY protocol behind a cloud load balancer, the headless administrator, arm64 and multi-node
clusters.
